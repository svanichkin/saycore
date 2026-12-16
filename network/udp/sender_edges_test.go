package udp

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/svanichkin/saycore/device"
)

// errConn's writes fail with err (a non-fatal one, or net.ErrClosed).
type errConn struct {
	net.PacketConn
	err    error
	writes atomic.Int32
	bytes  atomic.Uint64
}

func (c *errConn) WriteTo(p []byte, _ net.Addr) (int, error) {
	c.writes.Add(1)
	c.bytes.Add(uint64(len(p)))
	if c.err != nil {
		return 0, c.err
	}
	return len(p), nil
}

// failEncoder fails every frame.
type failEncoder struct{}

func (failEncoder) EncodeFrame([]int16, []byte) (int, error) { return 0, errors.New("broken") }

func TestMust(t *testing.T) {
	if must(3, nil) != 3 {
		t.Fatal("must lost its value")
	}
	defer func() {
		if recover() == nil {
			t.Fatal("must took an error")
		}
	}()
	must(0, errors.New("x"))
}

func TestVoiceTx(t *testing.T) {
	var stops atomic.Int32
	conn := &errConn{err: os.ErrDeadlineExceeded}
	stopCh := make(chan struct{})
	var dropped atomic.Uint64
	tx := &voiceTx{pc: conn, stop: func() { stops.Add(1) }, stopCh: stopCh, bundle: &voiceMux{}, dropped: &dropped}
	if !tx.send([]byte{1}) || conn.writes.Load() != 0 {
		t.Fatal("sent with no peer")
	}
	tx.addr = testPeer()
	if !tx.send(nil) || !tx.send([]byte{1}) {
		t.Fatal("a passing error stopped it")
	}
	conn.err = nil
	if !tx.send([]byte{1}) || tx.count != 1 || tx.bytes != 0 {
		t.Fatal("a datagram of no voice counted")
	}
	conn.err = net.ErrClosed
	if tx.send([]byte{1}) || stops.Load() != 1 {
		t.Fatal("a closed socket went on")
	}
	tx.stop = nil
	tx.send([]byte{1})

	head := encodeMediaHeader(mediaKindAudio, 5)
	pkt := audioDatagram{data: append(head[:], 1), addr: testPeer(), queuedAt: time.Now().Add(-time.Second)}
	if !tx.packet(pkt) || dropped.Load() != 1 {
		t.Fatal("a stale frame not dropped")
	}
	pkt.queuedAt = time.Now()
	close(stopCh)
	if tx.packet(pkt) {
		t.Fatal("a frame taken after the stop")
	}
}

// runSender runs startAudioSender on conn with an echo canceller of
// aecFrame samples (0: none), feeds it frames and waits for it to end.
func runSender(t *testing.T, conn net.PacketConn, enc audioEncoder, aecFrame int, frames ...device.AudioCaptureFrame) int32 {
	t.Helper()
	var aec *audioEcho
	if aecFrame > 0 {
		var err error
		if aec, err = newAudioEcho(aecFrame); err != nil {
			t.Fatal(err)
		}
	}
	var stops atomic.Int32
	mic := make(chan device.AudioCaptureFrame, len(frames))
	stopCh := make(chan struct{})
	var wg sync.WaitGroup
	startAudioSender(&wg, conn, func() { stops.Add(1) }, stopCh, testPeer, enc, aec, 160, time.Now(), mic, nil)
	for _, f := range frames {
		mic <- f
	}
	time.Sleep(100 * time.Millisecond) // a lone frame's wait over
	close(mic)
	wg.Wait()
	close(stopCh)
	return stops.Load()
}

func TestAudioSenderEdges(t *testing.T) {
	at := time.Now()
	frame := func(first uint64, n int) device.AudioCaptureFrame {
		return device.AudioCaptureFrame{Samples: make([]int16, n), FirstSample: first, CapturedAt: at}
	}
	closed := &errConn{err: net.ErrClosed}

	// a lone frame due after its wait, two at once: the closed socket stops it
	if runSender(t, closed, senderTestEncoder{}, 0, frame(0, 160)) != 1 {
		t.Fatal("a lone frame's closed socket went on")
	}
	if runSender(t, &errConn{err: net.ErrClosed}, senderTestEncoder{}, 0, frame(0, 320)) != 1 {
		t.Fatal("a full bundle's closed socket went on")
	}

	// a frame the coder fails: stopped
	if runSender(t, &errConn{}, failEncoder{}, 0, frame(0, 160)) != 1 {
		t.Fatal("a coder's failure went on")
	}

	// the canceller's: an empty capture, a gap ahead, frames of another size
	// (its own fails: the microphone's goes); a trace it cannot write
	t.Setenv("SAY_AUDIO_TRACE", filepath.Join(t.TempDir(), "f", "sub"))
	os.WriteFile(filepath.Dir(os.Getenv("SAY_AUDIO_TRACE")), nil, 0o600)
	conn := &errConn{}
	runSender(t, conn, senderTestEncoder{}, 80, frame(0, 0), frame(0, 100), frame(500, 160))
	if conn.writes.Load() == 0 {
		t.Fatal("nothing sent past the canceller's failure")
	}
}

// traceFake is a trace's file whose writes fail as told.
type traceFake struct {
	failWrite, failAt bool
	writes            int
}

func (f *traceFake) Write(p []byte) (int, error) {
	f.writes++
	if f.failWrite && f.writes > 1 {
		return 0, errors.New("disk full")
	}
	return len(p), nil
}

func (f *traceFake) WriteAt(p []byte, _ int64) (int, error) {
	if f.failAt {
		return 0, errors.New("disk full")
	}
	return len(p), nil
}

func (f *traceFake) Close() error { return nil }
func (f *traceFake) Name() string { return "fake.wav" }

func TestAudioTraceFails(t *testing.T) {
	was, wasMax := createTrace, traceMax
	t.Cleanup(func() { createTrace, traceMax = was, wasMax })
	var file *traceFake
	createTrace = func(string) (traceFile, error) { return file, nil }

	file = &traceFake{failWrite: true}
	file.writes = 1 // the header's write fails too
	if _, err := newAudioTrace(t.TempDir()); err == nil {
		t.Fatal("a header not written")
	}
	pcm := make([]int16, 160)
	for _, f := range []*traceFake{{failWrite: true}, {failAt: true}} {
		file = f
		tr, err := newAudioTrace(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		tr.record(pcm, pcm, pcm)
		tr.record(pcm, pcm, pcm)
		tr.close()
	}
	file, traceMax = &traceFake{}, 100
	tr, _ := newAudioTrace(t.TempDir())
	tr.record(pcm, pcm, pcm)
	tr.record(pcm, pcm, pcm)
	tr.close()
	if file.writes != 1 {
		t.Fatalf("written past the WAV's most: %d", file.writes)
	}
}

func TestMediaConnStops(t *testing.T) {
	pc := listenUDP(t)
	stop := make(chan struct{})
	c := newMediaPacketConn(pc, stop)
	c.writer <- struct{}{} // another write's turn
	close(stop)
	if _, err := c.WriteTo([]byte{1}, pc.LocalAddr()); err != net.ErrClosed {
		t.Fatal("waited for a turn after the stop")
	}
	<-c.writer
	for range 64 { // the turn or the stop: either way stopped
		if _, err := c.WriteTo([]byte{1}, pc.LocalAddr()); err != net.ErrClosed {
			t.Fatal("written after the stop")
		}
	}
}

func TestAccelerateSilentHistory(t *testing.T) {
	frame := make([]int16, 160)
	for i := len(frame) - accelMinPeriod; i < len(frame); i++ {
		frame[i] = 1000
	}
	accelerate(make([]int16, 400), frame, 400)
	var m *voiceMux
	if _, _, ok := m.takeFrames(); ok {
		t.Fatal("frames of no bundler")
	}
}
