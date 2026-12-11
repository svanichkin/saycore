package udp

import (
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAudioCodecsEdges(t *testing.T) {
	enc, dec, n, err := initAudioCodec("opus")
	if err != nil {
		t.Fatal(err)
	}
	pcm := make([]int16, n)
	out := make([]byte, maxAudioPacket)
	k, err := enc.EncodeFrame(pcm, out)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dec.DecodeFrame(out[:k], make([]int16, n)); err != nil || dec.IsDTXFrame(out[:k]) {
		t.Fatal(err)
	}
	if _, err := dec.Conceal(make([]int16, n)); err != nil {
		t.Fatal(err)
	}
	if audioCodecLabel("opus") != "Opus" || audioCodecLabel("g722") != "G722" {
		t.Fatal("labels")
	}

	_, amr, _, _ := initAudioCodec("amrnb")
	if _, err := amr.DecodeFrame([]byte{0xff, 0xff, 0xff}, make([]int16, n)); err == nil {
		t.Fatal("a broken AMR frame decoded")
	}
	ae, _, _, _ := initAudioCodec("amrnb")
	k, _ = ae.EncodeFrame(make([]int16, n), out)
	if _, err := amr.DecodeFrame(out[:k], make([]int16, 10)); err == nil {
		t.Fatal("decoded into a buffer too small")
	}

	ge, gd, _, _ := initAudioCodec("g722")
	if _, err := ge.EncodeFrame(nil, out); err == nil {
		t.Fatal("encoded nothing")
	}
	if _, err := gd.DecodeFrame(nil, make([]int16, n)); err == nil || gd.IsDTXFrame(nil) {
		t.Fatal("decoded nothing")
	}
}

// The echo canceller's reference: none (no canceller), too long (cut),
// stalled, skipped.
func TestEchoEdges(t *testing.T) {
	var none *audioEcho
	none.playback([]int16{1})
	none.setSpeakerPeriod(4)
	none.setReferenceDelay(10)
	none.setCaptureEnabled(true)
	none.skipCapture(5)
	if none.capture(nil, nil) != nil {
		t.Fatal("no canceller")
	}
	a, err := newAudioEcho(160)
	if err != nil {
		t.Fatal(err)
	}
	a.setSpeakerPeriod(1)
	a.setReferenceDelay(0)
	a.playback(nil)
	a.playback(make([]int16, 160*5)) // past its most: cut
	mic, out := make([]int16, 160), make([]int16, 160)
	for range 6 { // primed, then stalled
		if err := a.capture(mic, out); err != nil {
			t.Fatal(err)
		}
	}
	a.trace, _ = newAudioTrace(t.TempDir())
	a.playback(make([]int16, 320))
	a.capture(mic, out)
	a.skipCapture(10_000)
	a.trace.close()
	if _, err := newAudioEcho(0); err == nil {
		t.Fatal("a canceller of no frames")
	}
}

func TestAudioTraceEdges(t *testing.T) {
	if tr, err := newAudioTrace(""); tr != nil || err != nil {
		t.Fatal("a trace of nowhere")
	}
	file := filepath.Join(t.TempDir(), "f")
	os.WriteFile(file, nil, 0o600)
	if _, err := newAudioTrace(filepath.Join(file, "sub")); err == nil {
		t.Fatal("a trace in a file")
	}
	ro := filepath.Join(t.TempDir(), "ro")
	os.Mkdir(ro, 0o500)
	t.Cleanup(func() { os.Chmod(ro, 0o700) })
	if _, err := newAudioTrace(ro); err == nil {
		t.Skip("written in a read-only folder")
	}
	var tr *audioTrace
	tr.record(nil, nil, nil)
	tr, _ = newAudioTrace(t.TempDir())
	for range 200 { // more than its queue: some dropped
		tr.record(make([]int16, 160), make([]int16, 160), make([]int16, 160))
	}
	tr.close()
}

func TestPCMAndConnEdges(t *testing.T) {
	src := []int16{1, 2, 3}
	if &resizePCM(src, 3)[0] != &src[0] {
		t.Fatal("resized to its own size")
	}
	if got := resizePCM([]int16{7}, 3); got[0] != 7 || len(got) != 3 {
		t.Fatal(got)
	}
	pc := listenUDP(t)
	stop := make(chan struct{})
	c := newMediaPacketConn(pc, stop)
	pc.Close()
	if _, err := c.WriteTo([]byte{1}, pc.LocalAddr()); err == nil {
		t.Fatal("written to a closed line")
	}
	close(stop)
	if _, err := c.WriteTo([]byte{1}, pc.LocalAddr()); err != net.ErrClosed {
		t.Fatal("written after the stop")
	}
	if !isFatalSendError(net.ErrClosed) || isFatalSendError(os.ErrDeadlineExceeded) {
		t.Fatal("fatal errors")
	}
	var l sendErrorLog
	l.report("x", os.ErrDeadlineExceeded)
	l.report("x", os.ErrDeadlineExceeded) // within a second: counted
	_ = time.Second
}
