package codec

import (
	"encoding/binary"
	"errors"
	"math/rand"
	"testing"
)

const tw, th, tcols, trows = 352, 288, 88, 36

func encodeOf(t *testing.T, enc *Encoder, data []byte) []byte {
	t.Helper()
	out, err := enc.Encode(Frame{Data: data, Width: tw, Height: th}, tcols, trows)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// textOf is a compact frame with the old TEXT header.
func textOf(t *testing.T, out []byte) []byte {
	t.Helper()
	ty := out[0] & compactHeaderBits
	frameType, refs := ty, ty >= frameTypeRefs
	if refs {
		frameType -= frameTypeRefs
	}
	pos := 1
	cols, rows := tcols, trows
	if frameType == frameTypeKey || frameType == frameTypeFull {
		cols, rows = int(out[1]), int(out[2])
		pos += 2
	}
	b := append([]byte(PayloadMagic), ty)
	b = binary.LittleEndian.AppendUint16(b, uint16(cols))
	b = binary.LittleEndian.AppendUint16(b, uint16(rows))
	if refs {
		id := binary.LittleEndian.Uint16(out[pos:])
		b = binary.LittleEndian.AppendUint16(b, id)
		pos += 2
		if frameType != frameTypeKey {
			b = binary.LittleEndian.AppendUint16(b, id-uint16(out[pos]))
			pos++
		}
	}
	return append(b, out[pos:]...)
}

// A stream with numbers and references: a frame lost, then recovered from
// the newest decoded; coded against one acknowledged; a frame no longer
// kept: a keyframe.
func TestRefs(t *testing.T) {
	enc := NewEncoder(false, 0, 0, false)
	enc.SetRefs(true)
	dec := NewDecoder()
	if _, ok := dec.LastGood(); ok {
		t.Fatal("a good frame before any")
	}
	frames := noisyFrames(16, 3)
	for f := range 4 {
		if _, err := dec.Decode(encodeOf(t, enc, frames[f])); err != nil {
			t.Fatalf("frame %d: %v", f, err)
		}
	}
	good, ok := dec.LastGood()
	if !ok || good != 3 {
		t.Fatalf("last good %d %v", good, ok)
	}
	encodeOf(t, enc, frames[4]) // lost
	if _, err := dec.Decode(encodeOf(t, enc, frames[5])); !errors.Is(err, ErrNoBase) {
		t.Fatalf("after a loss: %v", err)
	}
	enc.RecoverFrom(good)
	if _, err := dec.Decode(encodeOf(t, enc, frames[6])); err != nil {
		t.Fatalf("recovered: %v", err)
	}
	assertSameAsSent(t, enc, dec, 6)

	// against a frame acknowledged, older than the last decoded: the
	// decoder goes back to it
	for f := 7; f < 9; f++ {
		if _, err := dec.Decode(encodeOf(t, enc, frames[f])); err != nil {
			t.Fatal(err)
		}
	}
	enc.CodeAgainst(7)
	out := encodeOf(t, enc, frames[9])
	if _, err := dec.Decode(out); err != nil {
		t.Fatalf("against an older one: %v", err)
	}
	if _, err := dec.Decode(textOf(t, encodeOf(t, enc, frames[10]))); err != nil {
		t.Fatalf("the old header: %v", err)
	}

	// the same picture again, coded against an older frame: not skipped
	enc.SetSkipEmpty(true)
	enc.CodeAgainst(9)
	if out := encodeOf(t, enc, frames[10]); out == nil {
		t.Fatal("skipped: the receiver does not show it")
	}
	if out := encodeOf(t, enc, frames[10]); out != nil && !isFrame(out) {
		t.Fatal(out)
	}
	enc.SetSkipEmpty(false)

	// a frame no longer kept, or of another size: a keyframe
	enc.RecoverFrom(good + 1000)
	if !IsKeyframe(encodeOf(t, enc, frames[11])) {
		t.Fatal("recovered from a frame not kept: no keyframe")
	}
	enc.RecoverFrom(good + 9)
	other, err := enc.Encode(Frame{Data: frames[12], Width: tw, Height: th}, 40, 20)
	if err != nil || !IsKeyframe(other) {
		t.Fatal("recovered from a frame of another size: no keyframe", err)
	}
	enc.CodeAgainst(1)
	encodeOf(t, enc, frames[13]) // gone: on from the frame before

	// the decoder: a change frame against a frame it never had, or of
	// another size
	d2 := NewDecoder()
	if _, err := d2.Decode(out); !errors.Is(err, ErrNoBase) {
		t.Fatalf("no reference: %v", err)
	}
	if d2.rewindLocked(3, 1, 1) {
		t.Fatal("rewound to nothing")
	}
	var r refs
	r.slot(5).save(5, 2, 2, nil, nil, nil, nil, &rcChange{}, false)
	if r.at(5) == nil || r.at(5+refRing) != nil {
		t.Fatal("the ring")
	}
	r.clear()
	if r.at(5) != nil {
		t.Fatal("cleared")
	}

	// what the receiver shows, coded against an older frame
	er := encoderRefs{on: true, any: true, last: 1, sent: 2}
	er.frames.slot(2).save(2, 1, 1, []byte{3}, []byte{4}, []byte{5}, nil, &rcChange{}, false)
	if !er.showsSame([]byte{3}, []byte{4}, []byte{5}) || er.showsSame([]byte{9}, []byte{4}, []byte{5}) {
		t.Fatal("shows the same")
	}

	// a patch past the palette; one entry added
	pd := NewDecoder()
	pd.lastPalette = make([]paletteColor, 2)
	if !pd.applyPatchLocked([]byte{2, 0, 0}) || len(pd.lastPalette) != 3 || pd.applyPatchLocked([]byte{9, 0, 0}) {
		t.Fatal("patches")
	}

	// a change frame against a kept frame not the last: its size from it;
	// one coded against a frame not there
	cd := NewDecoder()
	cd.refs.frames.slot(7).save(7, 2, 2, make([]byte, 4), make([]byte, 4), make([]byte, 4), []paletteColor{{}}, &rcChange{}, false)
	cd.refs.last, cd.refs.any = 8, true
	cd.Decode([]byte{compactHeaderTag | frameTypeRefs | frameTypeDelta, 8, 0, 1})
	tx := append([]byte(PayloadMagic), frameTypeRefs+frameTypeDelta, 2, 0, 2, 0, 9, 0, 3, 0)
	if _, err := NewDecoder().Decode(tx); !errors.Is(err, ErrNoBase) {
		t.Fatalf("a reference not there: %v", err)
	}
	k := append([]byte(PayloadMagic), frameTypeRefs+frameTypeKey, 2, 0, 2, 0, 1, 0)
	NewDecoder().Decode(k) // a numbered keyframe with the old header (its body nothing)
}

func TestHeaders(t *testing.T) {
	enc := NewEncoder(false, 0, 0, false)
	dec := NewDecoder()
	frames := noisyFrames(3, 5)
	key := encodeOf(t, enc, frames[0])
	change := encodeOf(t, enc, frames[1])
	if !IsKeyframe(key) || !IsKeyframe(textOf(t, key)) || IsKeyframe(change) || IsKeyframe(nil) {
		t.Fatal("keyframes")
	}
	for _, out := range [][]byte{textOf(t, key), textOf(t, change)} {
		if _, err := dec.Decode(out); err != nil {
			t.Fatal(err)
		}
	}
	// a full frame before any palette
	full := append([]byte(PayloadMagic), frameTypeFull, tcols, 0, trows, 0)
	if _, err := NewDecoder().Decode(full); err == nil {
		t.Fatal("a full frame with no palette")
	}
	bad := map[string][]byte{
		"short":             []byte("TEX"),
		"magic":             []byte("XXXX\x00\x01\x00\x01\x00"),
		"no size":           append([]byte(PayloadMagic), 0, 0, 0, 1, 0),
		"a type of none":    append([]byte(PayloadMagic), 9, 1, 0, 1, 0),
		"refs cut":          append([]byte(PayloadMagic), frameTypeRefs+frameTypeDelta, 1, 0, 1, 0, 1),
		"compact key cut":   {compactHeaderTag | frameTypeKey, 1},
		"compact refs cut":  {compactHeaderTag | frameTypeRefs | frameTypeDelta, 1},
		"compact self ref":  {compactHeaderTag | frameTypeRefs | frameTypeDelta, 1, 0, 0},
		"compact too large": {compactHeaderTag | frameTypeKey, 200, 10},
		"compact no base":   {compactHeaderTag | frameTypeDelta},
		"compact key refs":  {compactHeaderTag | frameTypeRefs | frameTypeKey, 1, 1},
	}
	for name, b := range bad {
		if _, err := NewDecoder().Decode(b); err == nil {
			t.Errorf("%s: decoded", name)
		}
	}
}

func TestEncoderEdges(t *testing.T) {
	frame := noisyFrames(1, 7)[0]
	if _, err := Encode(Frame{Data: frame, Width: tw, Height: th}, tcols, trows); err != nil {
		t.Fatal(err)
	}
	if out, _ := Encode(Frame{Data: frame, Width: tw, Height: th}, tcols, trows); out != nil {
		if _, err := Decode(out); err != nil && !errors.Is(err, ErrNoBase) {
			t.Fatal(err)
		}
	}
	enc := NewEncoder(true, -1, -1, true) // grey, mirrored
	for name, c := range map[string]struct {
		f          Frame
		cols, rows int
	}{
		"no picture": {Frame{}, 10, 10},
		"cut short":  {Frame{Data: frame[:10], Width: tw, Height: th}, 10, 10},
		"no cells":   {Frame{Data: frame, Width: tw, Height: th}, 0, 10},
		"too many":   {Frame{Data: frame, Width: tw, Height: th}, MaxFrameCols + 1, 10},
	} {
		if _, err := enc.Encode(c.f, c.cols, c.rows); err == nil {
			t.Errorf("%s: encoded", name)
		}
		if _, err := enc.SelfView(c.f, c.cols, c.rows); err == nil {
			t.Errorf("%s: drawn", name)
		}
	}
	if enc.Cells(&Pixels{W: 1, H: 1, Y: []byte{1}, Cb: []byte{1}, Cr: []byte{1}}, 0, 0) != nil {
		t.Fatal("cells of nothing")
	}
	p := &Pixels{W: 8, H: 8, Y: make([]byte, 64), Cb: make([]byte, 64), Cr: make([]byte, 64)}
	if f := enc.Cells(p, 2, 1); f == nil || f.Cols != 2 {
		t.Fatal("cells")
	}
	if _, ok := GlyphPattern(-1); ok {
		t.Fatal("a glyph of none")
	}
	if len(GlyphCodepoints()) == 0 {
		t.Fatal("no glyphs")
	}
	enc.SetBW(true) // as it is: nothing
	enc.updateKeyframeCounter(0)
	if len(glyphCodepoints) > 64 {
		t.Fatal("more glyphs than 6 bits name")
	}
	if p, ok := GlyphPattern(GlyphCodepoints()[1]); !ok || p == 0 {
		t.Fatal("a glyph's pattern")
	}
	if glyphIndexOf(glyphIndexLookup(), -1) != 0 || clampByte(-1) != 0 || clampByte(300) != 255 {
		t.Fatal("bounds")
	}
	var m2 paletteMatcher
	m2.reset([][3]int{{0, 0, 0}, {255, 255, 255}})
	m2.reserve(4)
	for c := range 4 {
		m2.refresh(paletteColor{byte(c * 60), 128, 128})
	}

	// a picture larger than the cells by more than four: the box's wide sums
	big := make([]byte, 5*tw*5*th*3)
	rand.New(rand.NewSource(1)).Read(big)
	if _, err := NewEncoder(false, 0, 0, true).Encode(Frame{Data: big, Width: 5 * tw, Height: 5 * th}, tcols, trows); err != nil {
		t.Fatal(err)
	}
	four := make([]byte, 4*tw*4*th*3)
	if _, err := NewEncoder(false, 0, 0, false).Encode(Frame{Data: four, Width: 4 * tw, Height: 4 * th}, tcols, trows); err != nil {
		t.Fatal(err)
	}
	boxCols(nil, nil, nil)

	// the tables' generations come round
	e := NewEncoder(false, 0, 0, false)
	e.codeGen = 1 << 24
	if _, err := e.Encode(Frame{Data: frame, Width: tw, Height: th}, tcols, trows); err != nil {
		t.Fatal(err)
	}
	e.storePalette(nil)
	var m paletteMatcher
	m.reserve(10)
	m.gen = 0x100
	m.forget()
	if m.gen != 1 {
		t.Fatal("the matcher's generation")
	}
}

// The Go versions of the cells' and the box's SIMD give the same.
func TestSIMDMatchesGo(t *testing.T) {
	rng := rand.New(rand.NewSource(9))
	for range 200 {
		var b cellBlock
		for i := range b {
			b[i] = rng.Uint32() & 0xffffff
		}
		if cellMask(&b) != cellMaskGo(&b) {
			t.Fatal("masks differ")
		}
		var s1, s2 [6]uint32
		p := rng.Uint32()
		cellSums(&b, p, &s1)
		cellSumsGo(&b, p, &s2)
		if s1 != s2 {
			t.Fatal("sums differ")
		}
	}
	src := make([]byte, 7*100)
	rng.Read(src)
	a, b := make([]uint16, 70), make([]uint16, 70)
	boxRows(a, src, 100, 7)
	boxRowsGo(b, src, 100, 7)
	for i := range a {
		if a[i] != b[i] {
			t.Fatal("box sums differ")
		}
	}
}

// A patch past the palette the decoder holds: the base dropped, no frame;
// a change frame with no base; deltaFits for cells of another count.
func TestPatchPastThePalette(t *testing.T) {
	enc := NewEncoder(false, 0, 0, false)
	dec := NewDecoder()
	tried := false
	for _, frame := range driftingFrames(60) {
		out := encodeOf(t, enc, frame)
		if frameType(t, out) == frameTypeDeltaPatch && !tried {
			tried = true
			dec.mu.Lock()
			dec.lastPalette = dec.lastPalette[:1]
			dec.mu.Unlock()
			if _, err := dec.Decode(out); !errors.Is(err, ErrNoBase) {
				t.Fatalf("a patch past the palette: %v", err)
			}
			break
		}
		if _, err := dec.Decode(out); err != nil {
			t.Fatal(err)
		}
	}
	if !tried {
		t.Skip("no patch frame")
	}
	if _, err := NewDecoder().Decode(append([]byte(PayloadMagic), frameTypeDelta, 2, 0, 2, 0)); !errors.Is(err, ErrNoBase) {
		t.Fatalf("a change frame with no base: %v", err)
	}
	e := NewEncoder(false, 0, 0, false)
	e.sentCells = 5
	if e.deltaFits(nil, nil, nil, 6) {
		t.Fatal("cells of another count fit")
	}
}
