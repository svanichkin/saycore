package udp

import (
	"testing"
	"time"

	"github.com/svanichkin/saycore/codec"
	"github.com/svanichkin/saycore/core/screen"
)

// testFrame is a w x h camera frame (packed Y Cb Cr): a gradient, grey
// (Cb = Cr = 128) or in colour.
func testFrame(w, h int, grey bool) codec.Frame {
	d := make([]byte, 3*w*h)
	for i := range w * h {
		d[3*i], d[3*i+1], d[3*i+2] = byte(i*7), 128, 128
		if !grey {
			d[3*i+1], d[3*i+2] = byte(i*3), byte(i*5)
		}
	}
	return codec.Frame{Data: d, Width: w, Height: h}
}

// smoothVideo keeps the smooth coder's settings as they were after the test.
func smoothVideo(t *testing.T) {
	t.Helper()
	on, q, qmax := videoSmooth, videoSmoothQ, videoSmoothQMax
	videoSmooth = true
	t.Cleanup(func() { videoSmooth, videoSmoothQ, videoSmoothQMax = on, q, qmax })
}

// onScreen sets a screen for the test (pixels: a window's), none after it.
func onScreen(t *testing.T, pixels bool) {
	t.Helper()
	screen.Set(&testScreen{pixels: pixels, cols: 20, rows: 10})
	t.Cleanup(func() { screen.Set(nil) })
}

func TestSetVideoCodec(t *testing.T) {
	smoothVideo(t)
	if SetVideoCodec("h264", 0, 0) == nil {
		t.Fatal("an unknown coder taken")
	}
	if err := SetVideoCodec("say", 150, 30); err != nil || videoSmooth || videoSmoothQ != 99 || videoSmoothQMax != 99 {
		t.Fatalf("say: %v %v q%d..%d", err, videoSmooth, videoSmoothQ, videoSmoothQMax)
	}
	if err := SetVideoCodec("smooth", 0, 0); err != nil || !videoSmooth || videoSmoothQ != 99 {
		t.Fatalf("smooth: %v %v q%d", err, videoSmooth, videoSmoothQ)
	}
}

func TestSayBandRefs(t *testing.T) {
	b := sayBand{codec.NewEncoder(false, 0, maxVideoFPS, false)}
	b.RecoverFrom()
	b.RecoverFrom(3, 4)
	b.CodeAgainst()
	b.CodeAgainst(3, 4)
}

func TestSmoothBandEdges(t *testing.T) {
	smoothVideo(t)
	b := newSmoothBand(func() float64 { return 600 }, func() float64 { return 40 }, 1)
	if _, err := b.Encode(codec.Frame{}, 10, 6); err == nil {
		t.Fatal("an empty frame coded")
	}
	f := testFrame(64, 48, false)
	b.RecoverFrom(1, 2)
	b.CodeAgainst(1)
	b.ForceKeyframe()
	b.setNow(time.Millisecond)
	if p, err := b.Encode(f, 10, 6); err != nil || !isKeyframe(p) {
		t.Fatalf("first frame: %v key %v", err, isKeyframe(p))
	}
	b.setNow(40 * time.Millisecond)
	if p, err := b.Encode(f, 10, 6); err != nil || len(p) != 3 {
		t.Fatalf("still picture: %v, %d B, not a heartbeat", err, len(p))
	}
	b.SetSkipEmpty(true)
	b.setNow(80 * time.Millisecond)
	if p, err := b.Encode(f, 10, 6); err != nil || p != nil {
		t.Fatalf("still picture skipped: %v, %d B", err, len(p))
	}

	// steering: none before an interval is known; a frame far too large
	// takes points off at twice the pace
	b.interval, b.q = 0, 40
	b.steer(1 << 20)
	if b.q != 40 {
		t.Fatal("steered with no interval")
	}
	b.interval = 0.033
	b.steer(1 << 20)
	if b.q >= 40 {
		t.Fatal("a frame too large took nothing off")
	}

	if w, h := cropSize(0, 48, 10, 6); w != 0 || h != 48 {
		t.Fatal("an empty frame cropped")
	}
}

func TestShrinkCover(t *testing.T) {
	f := testFrame(16, 16, true)
	for i := range f.Data {
		f.Data[i] = 90
	}
	var buf []byte
	if g := shrinkCover(f, 32, 32, &buf); g.Width != 16 {
		t.Fatal("a small frame shrunk")
	}
	g := shrinkCover(f, 7, 9, &buf)
	if g.Width != 6 || g.Height != 8 || g.Data[0] != 90 || g.Data[len(g.Data)-1] != 90 {
		t.Fatalf("shrunk to %dx%d: %d", g.Width, g.Height, g.Data[0])
	}
	if g = shrinkCover(f, 4, 4, &buf); g.Width != 4 || &g.Data[0] != &buf[0] {
		t.Fatal("the buffer not reused")
	}
}

func TestSelfView(t *testing.T) {
	smoothVideo(t)
	f := testFrame(64, 48, false)
	onScreen(t, true)
	if tf, err := SelfView(f, 10, 6, nil); err != nil || tf.Pixels == nil {
		t.Fatalf("window: %v", err)
	}
	screen.Set(nil)
	if tf, err := SelfView(f, 10, 6, NewSelfViewEncoder()); err != nil || tf.Pixels != nil || tf.Cols != 10 {
		t.Fatalf("terminal: %v", err)
	}
}

func TestSmoothRxEdges(t *testing.T) {
	smoothVideo(t)
	r := newSmoothRx()
	if _, err := r.Decode([]byte{videoSmoothMark, 10, 6}); err != errSmoothFrame {
		t.Fatalf("a heartbeat before any picture: %v", err)
	}
	if _, err := r.Decode([]byte{videoSmoothMark, 10, 6, 1, 2, 3}); err == nil {
		t.Fatal("a broken frame decoded")
	}
	for _, grey := range []bool{true, false} {
		b := newSmoothBand(func() float64 { return 600 }, func() float64 { return 40 }, 1)
		p, err := b.Encode(testFrame(64, 48, grey), 10, 6)
		if err != nil {
			t.Fatal(err)
		}
		tf, err := r.Decode(p)
		if err != nil || tf.Cols != 10 || tf.Pixels != nil {
			t.Fatalf("grey %v: %v", grey, err)
		}
		if again, err := r.Decode(p[:3]); err != nil || again != tf {
			t.Fatalf("a heartbeat in the same grid: %v, a new frame", err)
		}
	}
	if _, err := r.Decode([]byte{videoSmoothMark, 200, 6}); err == nil {
		t.Fatal("cells past the codec's grid")
	}
}
