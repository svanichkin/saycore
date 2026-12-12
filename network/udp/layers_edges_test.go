package udp

import (
	"encoding/binary"
	"testing"
	"time"

	"github.com/svanichkin/saycore/codec"
)

// reportMsg is a receiver's report (layerReceiver.report): what arrived in
// a second, its loss (of 255), the standing queue, the newest datagram's
// media index, the flags, then the smooth part ext.
func reportMsg(bytes1s uint32, loss byte, queue time.Duration, flags byte, ext []byte) []byte {
	msg := binary.LittleEndian.AppendUint32([]byte{ctlReport}, bytes1s)
	msg = append(msg, loss)
	msg = binary.LittleEndian.AppendUint16(msg, uint16(queue/time.Millisecond))
	msg = binary.LittleEndian.AppendUint16(msg, 0)
	return append(append(msg, flags), ext...)
}

// smoothExt is a report's smooth part: what the newest datagram waited,
// what arrived in three windows, the grid, and per band its frames.
func smoothExt(qNow time.Duration, got3 uint32, gen byte, bands ...[3]uint16) []byte {
	ext := binary.LittleEndian.AppendUint16(nil, uint16(qNow/time.Millisecond))
	ext = binary.LittleEndian.AppendUint32(ext, got3)
	ext = append(ext, gen, byte(len(bands)))
	for _, b := range bands {
		ext = binary.LittleEndian.AppendUint16(binary.LittleEndian.AppendUint16(append(ext, byte(b[0])), b[1]), b[2])
	}
	return ext
}

// sentAtZero maps every media index to the start.
func sentAtZero(uint16) time.Duration { return 0 }

func TestLayerSenderPanes(t *testing.T) {
	cellVideo(t)
	s := newLayerSender(false)
	if p, err := s.frame(0, testFrame(64, 48, false)); p != nil || err != nil {
		t.Fatal("a frame before the pane is known")
	}
	s.setPane(0, 20, 10)
	gen := s.gen
	s.setPane(0, 30, 10) // the aspect only: the grid kept, anew
	if s.gen == gen || s.hiRows != 10 || s.hiCols != 30 {
		t.Fatalf("aspect: grid %dx%d", s.hiCols, s.hiRows)
	}

	// the grid for the rate: down when it asks for fewer rows, up when more
	s.rc.perCellN, s.rc.perCell, s.rc.rate = 1, 1000, 20
	s.adaptGrid(time.Hour)
	if s.hiRows >= 10 {
		t.Fatalf("a slow rate kept %d rows", s.hiRows)
	}
	s.rc.rate = 4000
	s.adaptGrid(2 * time.Hour)
	if s.hiRows <= 4 {
		t.Fatalf("a fast rate kept %d rows", s.hiRows)
	}

	// smooth video: the grid's coder goes on in the next grid
	smoothVideo(t)
	s.setPane(3*time.Hour, 20, 10)
	b := s.hi[0].enc
	s.setPane(3*time.Hour, 20, 12)
	if s.hi[0].enc != b {
		t.Fatal("the smooth coder not kept across grids")
	}
	if _, ok := smoothKept(s.hi, [][2]int{{0, 6}, {6, 12}}, 0); ok {
		t.Fatal("kept across a change of the bands")
	}
}

func TestLayerSenderControl(t *testing.T) {
	smoothVideo(t)
	s := newLayerSender(false)
	s.setPane(0, 20, 10)
	t0 := 10 * time.Second
	s.control(t0, nil, sentAtZero)
	s.control(t0, []byte{ctlReport, 1}, sentAtZero)
	s.control(t0, []byte{ctlAcks, s.gen + 1, 0, 1, 0}, sentAtZero) // a grid gone
	s.control(t0, []byte{ctlKeyframe, 0}, sentAtZero)
	s.control(t0, ctlMessage(ctlKeyframe, 0, s.gen+1, 0), sentAtZero)
	s.control(t0, ctlMessage(ctlKeyframe, 0, s.gen, 0), sentAtZero)
	if !s.hi[0].keyReq {
		t.Fatal("a keyframe request not taken")
	}

	// the troubles a report tells: silence, a cut, a queue
	s.qCap = 42
	s.control(t0, reportMsg(1000, 0, 0, ctlNone|ctlSilent, nil), sentAtZero)
	if s.trouble != t0 || s.badQ != 42 {
		t.Fatal("silence no trouble")
	}
	s.rc.lastCut, s.rc.why = t0+time.Second, "test"
	s.control(t0+time.Second, reportMsg(1000, 0, 0, ctlNone, smoothExt(0, 0, s.gen)[:4]), sentAtZero)
	if s.trouble != t0+time.Second {
		t.Fatal("a cut no trouble")
	}
	s.control(t0+1500*time.Millisecond, reportMsg(1000, 30, 0, 0, nil), sentAtZero)
	if s.trouble != t0+1500*time.Millisecond {
		t.Fatal("loss no trouble")
	}
	s.control(t0+2*time.Second, reportMsg(1000, 0, rateHoldQ, 0, smoothExt(0, 0, s.gen+1)), sentAtZero)
	if s.trouble != t0+2*time.Second || s.rxHas != nil {
		t.Fatal("a queue no trouble, or another grid's frames taken")
	}

	// a queue growing on a path long past an outage, less arriving than
	// went: the rate cut at once
	at := t0 + 10*time.Second
	for k := range 10 {
		s.rc.spent(at-time.Duration(k)*30*time.Millisecond, 20000)
	}
	rate := s.rc.rate
	s.lastReport, s.silentAt = at-rateReportEvery, -time.Hour
	s.control(at, reportMsg(1000, 0, 0, 0, smoothExt(200*time.Millisecond, 100, s.gen, [3]uint16{0, 7, 5})),
		func(uint16) time.Duration { return at })
	if s.rc.rate >= rate || len(s.rxHas[0]) != 2 {
		t.Fatalf("queueing: rate %.0f of %.0f, frames %v", s.rc.rate, rate, s.rxHas)
	}
}

func TestLayerSenderQuality(t *testing.T) {
	smoothVideo(t)
	videoSmoothQ, videoSmoothQMax = 40, 60
	s := newLayerSender(false)
	SetPeerPixels(true)
	t.Cleanup(func() { SetPeerPixels(false) })

	// clean for long: a point every smoothQRise, up to the top
	s.capNow = time.Minute
	if q := s.smoothQCap(); q != 40 {
		t.Fatalf("first cap %v", q)
	}
	s.capNow += 5 * time.Second
	if q := s.smoothQCap(); q != 50 {
		t.Fatalf("rose to %v", q)
	}
	// trouble above the least: remembered, the cap no higher than a little below it
	s.troubled(s.capNow, "test")
	if s.badQ != 50 {
		t.Fatalf("trouble at %v", s.badQ)
	}
	s.capNow += 5 * time.Second
	if q := s.smoothQCap(); q != 50-smoothBadMargin {
		t.Fatalf("after trouble: %v", q)
	}

	// a standing queue with less arriving than went: at most a share of it
	s.rc.rate, s.queue, s.got, s.went, s.lastReport = 1000, smoothQueueHigh, 100, 500, time.Hour
	if r := s.effRate(); r != smoothDrain*100 {
		t.Fatalf("drained at %v", r)
	}
}

func TestLayerSenderFrames(t *testing.T) {
	smoothVideo(t)
	was := videoBandRows
	videoBandRows = 3
	t.Cleanup(func() { videoBandRows = was })
	s := newLayerSender(false)
	s.setPane(0, 20, 6)
	if len(s.hi) != 2 {
		t.Fatalf("%d bands", len(s.hi))
	}
	f := testFrame(80, 48, false)
	p, err := s.frame(time.Second, f)
	if err != nil || len(p) != 2 {
		t.Fatalf("frame: %v, %d bands", err, len(p))
	}
	s.hi[1].keyReq = true
	if p, err = s.frame(2*time.Second, f); err != nil || len(p) != 2 || !p[1].key {
		t.Fatalf("a keyframe asked: %v %d", err, len(p))
	}
	// the reports stopped: coded against what the receiver has
	s.rxHas, s.lastReport = map[byte][]uint16{0: {1, 2}}, time.Second
	s.hi[0].haveAck = false
	if _, err = s.frame(3*time.Second, f); err != nil {
		t.Fatal(err)
	}
	if _, err = s.frame(3*time.Second, codec.Frame{Width: 80}); err == nil {
		t.Fatal("an empty frame coded")
	}
}

func TestLayerReceiverEdges(t *testing.T) {
	smoothVideo(t)
	r := newLayerReceiver(func([]byte) {})
	if r.process(layerArrival{head: layerHead{gen: 1, rows: 6, bands: 1, layer: 3}}, 0) {
		t.Fatal("a band past the grid's")
	}
	dec := r.hi[0].dec
	r.process(layerArrival{head: layerHead{gen: 2, rows: 8, bands: 1, layer: 3}}, 0)
	if r.hi[0].dec != dec {
		t.Fatal("the smooth decoder not kept across grids")
	}
	rx := r.hi[0]
	rx.haveSeq, rx.lastSeq, rx.lastArrival = true, 5, 0
	if r.take(rx, 0, 2, 5, nil, time.Millisecond) {
		t.Fatal("a duplicate taken")
	}
	if r.pixels(10, 6) == nil && (&layerReceiver{}).pixels(10, 6) != nil {
		t.Fatal("pixels with no bands")
	}
}

// pixBand is a decoded band of cols x rows cells whose picture is w wide.
func pixBand(cols, rows, w int) *layerRx {
	h := rows * 8 * w / (cols * 4)
	p := &codec.Pixels{W: w, H: h, Y: make([]byte, w*h), Cb: make([]byte, w*h), Cr: make([]byte, w*h)}
	return &layerRx{tf: pixelFrame(cols, rows, p)}
}

func TestLayerPixels(t *testing.T) {
	smoothVideo(t)
	onScreen(t, true)

	// one band: a new grid's not here yet shows the picture before
	r := &layerReceiver{hi: []*layerRx{{}}}
	if r.pixels(10, 6) != nil {
		t.Fatal("pixels of nothing")
	}
	r.last = pixBand(10, 6, 40).tf
	if r.pixels(10, 6) != r.last.Pixels {
		t.Fatal("not the picture before")
	}
	r.hi[0].broken = true
	if p := r.pixels(10, 6); p == nil || p.W != 40 {
		t.Fatal("a broken band in the window not snow")
	}

	// two bands: put together, a broken one as snow, one of another width none
	was := videoBandRows
	videoBandRows = 3
	t.Cleanup(func() { videoBandRows = was })
	r.hi = []*layerRx{pixBand(10, 3, 80), pixBand(10, 3, 80)}
	if p := r.pixels(10, 6); p == nil || p.W != 80 || p.H != 96 {
		t.Fatalf("two bands: %+v", p)
	}
	r.hi[0].broken = true
	if p := r.pixels(10, 6); p == nil || p.H != 96 {
		t.Fatal("a broken band not snow")
	}
	r.hi[1].broken = true
	if p := r.pixels(10, 6); p == nil || p.W != 40 {
		t.Fatal("both broken: not the cells' width")
	}
	r.hi = []*layerRx{pixBand(10, 3, 80), pixBand(10, 3, 40)}
	if r.pixels(10, 6) != nil {
		t.Fatal("bands of two widths put together")
	}
}

func TestLastInGrid(t *testing.T) {
	enc := codec.NewEncoder(false, 0, maxVideoFPS, false)
	src, err := enc.SelfView(testFrame(40, 48, false), 10, 6)
	if err != nil {
		t.Fatal(err)
	}
	r := &layerReceiver{last: src}
	if r.lastInGrid(10, 6) != src {
		t.Fatal("the same grid not the same picture")
	}
	up := r.lastInGrid(20, 12)
	if up.Cols != 20 || up.Rows != 12 || r.lastInGrid(20, 12) != up {
		t.Fatal("a larger grid not kept")
	}
}

// After a loss: the receiver acknowledges what it decodes, the sender
// codes against the newest acknowledged and recovers from what is asked.
func TestLayerAcks(t *testing.T) {
	smoothVideo(t)
	oneBand(t)
	var sent [][]byte
	r := newLayerReceiver(func(m []byte) { sent = append(sent, m) })
	s := newLayerSender(false)
	s.setPane(0, 10, 6)
	p, err := s.frame(time.Second, testFrame(40, 48, false))
	if err != nil || len(p) != 1 {
		t.Fatalf("frame: %v %d", err, len(p))
	}
	r.process(layerArrival{head: p[0].head, frame: p[0].frame}, time.Second)
	r.hi[0].lastLoss = time.Second // a loss just now: acknowledged
	r.take(r.hi[0], 0, p[0].head.gen, p[0].head.seq+1, p[0].frame, time.Second)
	r.report(r.start.Add(time.Second))
	var acks []byte
	for _, m := range sent {
		if m[0] == ctlAcks {
			acks = m
		}
	}
	if acks == nil {
		t.Fatal("no acknowledgement")
	}
	s.control(2*time.Second, acks, sentAtZero)
	if !s.hi[0].haveAck {
		t.Fatal("the acknowledgement not taken")
	}
	s.control(2*time.Second, ctlMessage(ctlRecover, 0, s.gen, s.hi[0].acked), sentAtZero)
	if _, err := s.frame(2*time.Second, testFrame(40, 48, false)); err != nil {
		t.Fatal(err)
	}
}
