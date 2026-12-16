package udp

import (
	"net"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/svanichkin/saycore/codec"
	"github.com/svanichkin/saycore/device"
	"github.com/svanichkin/saycore/mediactrl"
)

// cameraFrame is a camera's frame of testFrame's picture.
func cameraFrame(w, h int) device.CameraFrame {
	f := testFrame(w, h, false)
	return device.CameraFrame{Data: f.Data, Width: w, Height: h, CapturedAt: time.Now()}
}

// testVideoTx is a video sender writing to conn, its pace never holding a
// frame, the peer's view as told by view.
func testVideoTx(conn net.PacketConn, stops *atomic.Int32, view func() (int, int, bool, bool)) *videoTx {
	paced := make(chan time.Time)
	close(paced)
	tx := newVideoTx(conn, func() { stops.Add(1) }, make(chan struct{}), testPeer, time.Now(),
		make(chan *codec.TextFrame, 1), &voiceMux{}, videoPeer{mono: true})
	tx.pace, tx.peerView = paced, view
	return tx
}

func TestVideoTxFrames(t *testing.T) {
	smoothVideo(t)
	onScreen(t, false)
	mediactrl.SetVideoEnabled(true)
	t.Cleanup(func() { mediactrl.SetVideoEnabled(true); SetGhostVoice(false) })
	var stops atomic.Int32
	conn := &errConn{}
	unknown := func() (int, int, bool, bool) { return 0, 0, false, false }
	tx := testVideoTx(conn, &stops, unknown)
	f := cameraFrame(80, 60)

	if !tx.frame(device.CameraFrame{}) {
		t.Fatal("an empty frame stopped it")
	}
	// the camera off as a frame comes, then on: keyframes
	mediactrl.SetVideoEnabled(false)
	tx.frame(f)
	if !tx.cameraOff {
		t.Fatal("the camera off unnoticed")
	}
	mediactrl.SetVideoEnabled(true)

	// the peer's size not told: none sent until the wait is over, then ours
	tx.frame(f)
	if conn.writes.Load() != 0 {
		t.Fatal("sent before the peer's size")
	}
	tx.sendingStarted = time.Now().Add(-peerSizeWait)
	tx.frame(f)
	if !tx.guessedSize || conn.writes.Load() == 0 {
		t.Fatal("not sent at our size")
	}
	tx.peerView = func() (int, int, bool, bool) { return 20, 10, true, false }
	tx.frame(f)
	if tx.guessedSize {
		t.Fatal("the peer's size not taken")
	}

	// our own view's frame in place of one waiting; one of no cells
	select {
	case <-tx.selfOut:
	default:
	}
	tx.selfOut <- nil
	tx.showSelf(codec.Frame{Data: f.Data, Width: 80, Height: 60}, 20, 10)
	if <-tx.selfOut == nil {
		t.Fatal("the waiting frame not replaced")
	}
	tx.showSelf(codec.Frame{Data: f.Data, Width: 80, Height: 60}, 500, 10)

	// ghost mode's frame of none
	SetGhostVoice(true)
	tx.frame(f)
	tx.frame(device.CameraFrame{Data: []byte{}, Width: 80})
	SetGhostVoice(false)
	if len(eyesNoise(4, 2)) != 8 {
		t.Fatal("the eyes' noise")
	}

	// sending fails: a passing error goes on, a closed socket stops it
	due := func() { // a band's heartbeat due: it goes whatever the budget
		for _, b := range tx.layers.hi {
			b.lastSent = -time.Hour
		}
	}
	conn.err = os.ErrDeadlineExceeded
	due()
	if !tx.frame(f) {
		t.Fatal("a passing error stopped it")
	}
	due() // a frame the layers cannot code
	if !tx.frame(device.CameraFrame{Data: []byte{}, Width: 80}) {
		t.Fatal("a frame of no rows stopped it")
	}
	conn.err = net.ErrClosed
	due()
	if tx.frame(f) || stops.Load() != 1 {
		t.Fatal("a closed socket went on")
	}

	// stopped while a frame waits for its turn
	tx = testVideoTx(conn, &stops, unknown)
	stopped := make(chan struct{})
	close(stopped)
	tx.pace, tx.stopCh = nil, stopped
	if tx.frame(f) {
		t.Fatal("a frame after the stop")
	}

	// the peer's control: a cut logged; the second's figures
	tx.layers.rc.why = "test"
	tx.control(nil)
	if tx.lastWhy != "test" {
		t.Fatal("the cut not noted")
	}
	tx.frames = 1
	tx.stats()
	if kbPerSecond(2048, 0) != 2 || kbPerSecond(2048, 2*time.Second) != 1 {
		t.Fatal("kB/s")
	}
}

func TestVideoSenderNoCamera(t *testing.T) {
	was := useVideo
	useVideo = true
	t.Cleanup(func() { useVideo = was })
	var wg sync.WaitGroup
	startVideoSender(&wg, nil, nil, nil, nil, time.Now(), nil, nil, nil, nil, videoPeer{})
	wg.Wait()
}

// bandDatagram is a video datagram as the receiver's queue holds it: the
// media index, the counter, the band of the grid gen.
func bandDatagram(index uint16, seq byte, frame []byte) []byte {
	pkt := []byte{byte(index >> 8), byte(index), seq}
	pkt = appendLayerHead(pkt, layerHead{gen: 1, rows: 6, bands: 1, seq: seq})
	return append(pkt, frame...)
}

func TestVideoRxEdges(t *testing.T) {
	smoothVideo(t)
	oneBand(t)
	out := make(chan *codec.TextFrame, 1)
	r := newVideoRx(out, nil)
	r.display(nil)
	(&videoRx{}).display(&codec.TextFrame{})

	// no sound's clock: the newest shown at once
	r.queue = append(r.queue, timedFrame{index: 1, frame: &codec.TextFrame{}}, timedFrame{index: 2, frame: &codec.TextFrame{Cols: 2}})
	r.presentDue()
	if f := <-out; f.Cols != 2 || len(r.queue) != 0 {
		t.Fatal("not the newest at once")
	}

	// datagrams: too short, a broken band; after a long gap the queue starts anew
	r.packet([]byte{0, 1, 2})
	r.packet([]byte{0, 1, 2, 3})
	r.queue = append(r.queue, timedFrame{index: 9})
	r.lastFrameAt = time.Now().Add(-time.Hour)
	r.packet([]byte{0, 1, 2, 3})
	if len(r.queue) != 0 {
		t.Fatal("the queue kept across a long gap")
	}

	// more frames than the queue holds: the oldest go as late
	b := newSmoothBand(func() float64 { return 600 }, func() float64 { return 40 }, 1)
	p, err := b.Encode(testFrame(40, 48, false), 10, 6)
	if err != nil {
		t.Fatal(err)
	}
	for i := range videoMaxQueuedFrames {
		r.queue = append(r.queue, timedFrame{index: uint16(i)})
	}
	r.packet(bandDatagram(500, 0, p))
	if len(r.queue) != videoMaxQueuedFrames || r.queue[len(r.queue)-1].index != 500 {
		t.Fatalf("queue of %d", len(r.queue))
	}
}

func TestShowFrames(t *testing.T) {
	onScreen(t, false)
	stop := make(chan struct{})
	self, peer := make(chan *codec.TextFrame), make(chan *codec.TextFrame)
	done := make(chan struct{})
	go func() { showFrames(stop, self, peer); close(done) }()
	mediactrl.SetVideoEnabled(false)
	self <- &codec.TextFrame{} // the camera off: not shown
	mediactrl.SetVideoEnabled(true)
	self <- &codec.TextFrame{}
	peer <- &codec.TextFrame{}
	close(stop)
	<-done
}

func TestSessionEdgesOfStart(t *testing.T) {
	fakeDevices(t)
	was := audioCodec
	audioCodec = "nonesuch"
	defer func() { audioCodec = was }()
	pc := listenUDP(t)
	defer pc.Close()
	if _, err := StartSession(pc, nil, "", 30, false); err == nil {
		t.Fatal("a call with a codec of none")
	}
	if audioPacketsExpected(-5, false) != 1 {
		t.Fatal("a gap backwards")
	}
	if baseVideoHold(4, videoHoldBaseLarge) != 8 || baseVideoHold(4, (videoHoldBaseCells+videoHoldBaseLarge)/2) != 6 {
		t.Fatal("the hold of a large frame")
	}
}

// Voice riding in our video datagrams counts in the voice's rate, not the
// video's: each byte once.
func TestVideoTxRidingVoiceRates(t *testing.T) {
	smoothVideo(t)
	onScreen(t, false)
	mediactrl.SetVideoEnabled(true)
	var stops atomic.Int32
	conn := &errConn{}
	tx := testVideoTx(conn, &stops, func() (int, int, bool, bool) { return 20, 10, true, false })
	frame := make([]byte, 33)
	tx.voice.add(100, frame, time.Now())
	if !tx.frame(cameraFrame(80, 60)) || conn.writes.Load() == 0 {
		t.Fatal("nothing sent")
	}
	whole := appendVideoHead(nil, 0, 100, [][]byte{frame})
	rode := uint64(len(whole) - videoSeqBytes - videoFlagsBytes)
	if got := tx.voice.ridden.Load(); got != rode {
		t.Fatalf("voice counted %d bytes, want %d", got, rode)
	}
	if past := conn.bytes.Load() - uint64(conn.writes.Load())*mediaHeaderBytes; past != tx.sentBytes+rode {
		t.Fatalf("sent %d bytes past the headers; counted video %d + voice %d", past, tx.sentBytes, rode)
	}
}
