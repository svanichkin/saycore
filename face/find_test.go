package face

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"image/color"
	"math"
	"strconv"
	"testing"
)

// drawFace draws a face as a child would (an oval, the eyes with their
// pupils and brows, a nose, a mouth) of radius r at cx, cy on a w×h frame,
// RGB: BlazeFace and the landmarks model take it for one.
func drawFace(rgb []byte, w, h int, cx, cy, r float64) {
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			p := rgb[3*(y*w+x):]
			u, v := (float64(x)-cx)/r, (float64(y)-cy)/r
			if u*u+v*v/1.69 >= 1 {
				continue
			}
			p[0], p[1], p[2] = 225, 180, 150 // skin
			for _, ex := range []float64{-0.38, 0.38} {
				eu, ev := u-ex, v+0.25
				if eu*eu/0.04+ev*ev/0.012 < 1 {
					p[0], p[1], p[2] = 250, 250, 250
				}
				if eu*eu+ev*ev < 0.01 {
					p[0], p[1], p[2] = 40, 30, 30
				}
				if math.Abs(ev+0.22) < 0.04 && math.Abs(eu) < 0.22 {
					p[0], p[1], p[2] = 70, 50, 40
				}
			}
			if mv := v - 0.55; u*u/0.1+mv*mv/0.006 < 1 {
				p[0], p[1], p[2] = 170, 60, 60
			}
			if nv := v - 0.15; math.Abs(u) < 0.06 && nv > -0.25 && nv < 0.1 {
				p[0], p[1], p[2] = 200, 150, 120
			}
		}
	}
}

// frame is a w×h frame of one colour.
func frame(w, h int, c byte) []byte {
	rgb := make([]byte, 3*w*h)
	for i := range rgb {
		rgb[i] = c
	}
	return rgb
}

func toYCC(rgb []byte) []byte {
	out := make([]byte, len(rgb))
	for i := 0; i+2 < len(rgb); i += 3 {
		out[i], out[i+1], out[i+2] = color.RGBToYCbCr(rgb[i], rgb[i+1], rgb[i+2])
	}
	return out
}

func TestFindDrawn(t *testing.T) {
	const w, h = 352, 288
	rgb := frame(w, h, 100)
	drawFace(rgb, w, h, 176, 144, 60)
	f, ok := Find(rgb, w, h)
	if !ok || f.X > 176 || f.X+f.W < 176 || f.Eyes[0][0] >= f.Eyes[1][0] {
		t.Fatalf("the face drawn: %v %+v", ok, f)
	}
	two := frame(w, h, 100)
	drawFace(two, w, h, 90, 144, 45)
	drawFace(two, w, h, 262, 144, 45)
	if fs := FindYCC(toYCC(two), w, h); len(fs) != 2 {
		t.Fatalf("two faces drawn: %d found", len(fs))
	}
	if FindYCC(two[:10], w, h) != nil || FindYCC(two, 0, h) != nil {
		t.Fatal("a face in no frame")
	}
	if iou([4]float64{0, 0, 0, 0}, [4]float64{1, 1, 0, 0}) != 0 {
		t.Fatal("boxes of nothing overlap")
	}

	// a net that answers what it should not: none
	once.Do(load)
	was := net
	t.Cleanup(func() { net = was })
	net = mustModel(t, oneOutput())
	if FindYCC(toYCC(two), w, h) != nil {
		t.Fatal("found by a net of one output")
	}
}

func TestTracker(t *testing.T) {
	const w, h = 352, 288
	var tr Tracker
	if _, _, ok := tr.Eyes(frame(w, h, 100), w, h); ok {
		t.Fatal("eyes in an empty frame")
	}
	rgb := frame(w, h, 100)
	drawFace(rgb, w, h, 176, 144, 60)
	for k := range 2 { // found, then followed
		box, pts, ok := tr.Eyes(rgb, w, h)
		if !ok || len(pts) != len(eyePoints) || box[0] > 176 || box[2] < 176 || box[1] > 144 {
			t.Fatalf("frame %d: the eyes %v %v", k, ok, box)
		}
	}
	if _, _, ok := tr.Eyes(frame(w, h, 100), w, h); ok || tr.have {
		t.Fatal("the face gone: still followed")
	}
	edge := frame(w, h, 100) // at the frame's edge: the square round it goes out
	drawFace(edge, w, h, 50, 70, 45)
	var at Tracker
	if _, _, ok := at.Eyes(edge, w, h); !ok {
		t.Fatal("a face at the edge")
	}

	meshOnce.Do(func() { mesh, meshErr = loadModel(landmarkData) })
	was := mesh
	t.Cleanup(func() { mesh, meshErr = was, nil })
	for _, m := range [][]byte{oneOutput(), twoOutputs()} { // no points or no presence
		mesh = mustModel(t, m)
		tr = Tracker{}
		if _, _, ok := tr.Eyes(rgb, w, h); ok {
			t.Fatal("eyes from a net of no landmarks")
		}
	}
	meshErr = errors.New("no model")
	if _, _, ok := tr.Eyes(rgb, w, h); ok {
		t.Fatal("eyes with no model")
	}
}

// blz makes a model of ours (loadModel's format) for the tests.
type blz struct {
	tensors map[string]map[string]any
	blob    []byte
	ops     []op
}

func newBLZ() *blz { return &blz{tensors: map[string]map[string]any{}} }

// val is a value's shape.
func (b *blz) val(id int, shape ...int) *blz {
	b.tensors[strconv.Itoa(id)] = map[string]any{"shape": shape}
	return b
}

// fixed is a constant.
func (b *blz) fixed(id int, shape []int, v []float32) *blz {
	b.tensors[strconv.Itoa(id)] = map[string]any{"shape": shape, "off": len(b.blob), "n": len(v)}
	for _, x := range v {
		b.blob = binary.LittleEndian.AppendUint32(b.blob, math.Float32bits(x))
	}
	return b
}

func (b *blz) ints(id int, shape []int, v []int32) *blz {
	b.tensors[strconv.Itoa(id)] = map[string]any{"shape": shape, "off": len(b.blob), "n": len(v), "int": true}
	for _, x := range v {
		b.blob = binary.LittleEndian.AppendUint32(b.blob, uint32(x))
	}
	return b
}

func (b *blz) op(o op) *blz { b.ops = append(b.ops, o); return b }

func (b *blz) bytes(input int, outputs ...int) []byte {
	head, _ := json.Marshal(map[string]any{"input": input, "outputs": outputs, "tensors": b.tensors, "ops": b.ops})
	out := append([]byte("BLZ1"), binary.LittleEndian.AppendUint32(nil, uint32(len(head)))...)
	return append(append(out, head...), b.blob...)
}

func mustModel(t *testing.T, b []byte) *model {
	t.Helper()
	m, err := loadModel(b)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// oneOutput: an input of 1×1×1×3, given back.
func oneOutput() []byte {
	return newBLZ().val(0, 1, 1, 1, 3).op(op{Op: "RELU", In: []int{0}, Out: []int{1}}).bytes(0, 1)
}

// twoOutputs: the same, twice, and of no landmarks' length.
func twoOutputs() []byte {
	return newBLZ().val(0, 1, 1, 1, 3).op(op{Op: "RELU", In: []int{0}, Out: []int{1}}).
		op(op{Op: "RELU", In: []int{0}, Out: []int{2}}).bytes(0, 1, 2)
}

// spotNet is a net that sees bright spots: the input (side×side, or any
// size when side is 0) pooled by each of pools, then a 1×1 convolution to ch
// channels, the first 10×red, the rest given by rest.
func spotNet(side, ch int, rest []float32, pools ...int) []byte {
	b := newBLZ().val(0, 1, max(side, 32), max(side, 32), 3)
	w := make([]float32, ch*3)
	w[0] = 10
	bias := make([]float32, ch)
	copy(bias[1:], rest)
	b.fixed(1, []int{ch, 1, 1, 3}, w).fixed(2, []int{ch}, bias)
	var outs []int
	for i, p := range pools {
		pooled, out := 10+2*i, 11+2*i
		b.op(op{Op: "MAX_POOL_2D", In: []int{0}, Out: []int{pooled}, FH: p, FW: p, SH: p, SW: p, Pad: "VALID"})
		b.op(op{Op: "CONV_2D", In: []int{pooled, 1, 2}, Out: []int{out}, SH: 1, SW: 1, Pad: "VALID"})
		outs = append(outs, out)
	}
	return b.bytes(0, outs...)
}

// spots is a dark w×h frame with bright squares of side n at the points.
func spots(w, h, n int, at ...[2]int) []byte {
	rgb := frame(w, h, 0)
	for _, p := range at {
		for y := p[1]; y < min(h, p[1]+n); y++ {
			for x := p[0]; x < min(w, p[0]+n); x++ {
				rgb[3*(y*w+x)] = 255
			}
		}
	}
	return rgb
}

func TestEyeNet(t *testing.T) {
	if _, err := LoadEyeNet([]byte("nonsense")); err == nil {
		t.Fatal("a net of nonsense")
	}
	n, err := LoadEyeNet(spotNet(eyeIn, 3, nil, 4))
	if err != nil {
		t.Fatal(err)
	}
	if n.Find(nil, 10, 10, 0.5) != nil {
		t.Fatal("eyes in no frame")
	}
	// letterboxed (wider than tall); a spot at the corner, one in the middle
	// with a dimmer cell beside it
	rgb := spots(128, 64, 8, [2]int{0, 0}, [2]int{64, 32})
	for y := 32; y < 40; y++ {
		for x := 72; x < 80; x++ {
			rgb[3*(y*128+x)] = 200
		}
	}
	eyes := n.Find(rgb, 128, 64, 0.9)
	if len(eyes) < 2 || eyes[0].X0 > 8 || eyes[0].Y0 > 8 {
		t.Fatalf("eyes %+v", eyes)
	}
	bad, _ := LoadEyeNet(spotNet(eyeIn, 2, nil, 4)) // a map of another size
	if bad.Find(rgb, 128, 64, 0.5) != nil {
		t.Fatal("eyes from a map of another size")
	}

	// a net of any size: at the frame's own
	for _, ch := range []int{3, 5} {
		whole, _ := LoadEyeNet(spotNet(0, ch, []float32{0, 0, 0.25, 0.25}, 4))
		rgb := spots(40, 40, 4, [2]int{8, 8}, [2]int{12, 8})
		for y := 8; y < 12; y++ { // the second dimmer: no peak
			for x := 12; x < 16; x++ {
				rgb[3*(y*40+x)] = 200
			}
		}
		eyes := whole.Find(rgb, 40, 40, 0.9)
		if len(eyes) == 0 || eyes[0].X0 > 16 {
			t.Fatalf("%d channels: eyes %+v", ch, eyes)
		}
	}
	whole, _ := LoadEyeNet(spotNet(0, 4, nil, 4))
	if whole.Find(spots(40, 40, 4), 40, 40, 0.5) != nil {
		t.Fatal("eyes from a map of 4 channels")
	}
}

func TestPupil(t *testing.T) {
	if _, err := LoadPupil(nil); err == nil {
		t.Fatal("a net of nothing")
	}
	rest := []float32{0, 0, 0, 0, -0.1, 0, 0.1, 0}
	n, err := LoadPupil(spotNet(32, 17, rest, 2, 4))
	if err != nil {
		t.Fatal(err)
	}
	// smaller than the net's input: some of its rows and columns have no
	// pixel of the frame
	rgb := spots(24, 12, 4, [2]int{4, 4}, [2]int{20, 0})
	f, ok := n.Find(rgb, 24, 12, 0.9)
	if !ok || f.W <= 0 || f.Eyes[0][0] >= f.Eyes[1][0] {
		t.Fatalf("the face %v %+v", ok, f)
	}
	for name, c := range map[string]struct {
		net       []byte
		rgb       []byte
		threshold float64
	}{
		"no threshold":      {spotNet(32, 17, rest, 2, 4), rgb, 0},
		"one map":           {spotNet(32, 17, rest, 2), rgb, 0.9},
		"maps of 16":        {spotNet(32, 16, rest, 2, 4), rgb, 0.9},
		"nothing bright":    {spotNet(32, 17, rest, 2, 4), spots(24, 12, 4), 0.9},
		"a frame cut short": {spotNet(32, 17, rest, 2, 4), rgb[:5], 0.9},
	} {
		p, _ := LoadPupil(c.net)
		if _, ok := p.Find(c.rgb, 24, 12, c.threshold); ok {
			t.Errorf("%s: a face", name)
		}
	}
}

func TestPair(t *testing.T) {
	pupil, _ := LoadPupil(spotNet(32, 17, []float32{0, 0, 2}, 2, 4))
	eyes, _ := LoadEyeNet(spotNet(0, 3, nil, 4))
	p := &Pair{Pupil: pupil, Eyes: eyes, Least: 0.9, Wide: 2}
	rgb := spots(96, 96, 8, [2]int{44, 44})
	found, px := p.Find(rgb, 96, 96, 0.9)
	if px == 0 || len(found) == 0 || found[0].X0 < 32 {
		t.Fatalf("eyes %+v in %d pixels", found, px)
	}
	if _, px := p.Find(spots(96, 96, 8), 96, 96, 0.9); px != 0 {
		t.Fatal("no face, and looked")
	}
	p.Wide = 0.001
	if _, px := p.Find(rgb, 96, 96, 0.9); px != 0 {
		t.Fatal("a piece of nothing looked at")
	}
	if s, l := piece(math.NaN(), 10, 100); s != 0 || l != 0 {
		t.Fatal("a piece round no middle")
	}
}

// Every op of the graph, run.
func TestModelOps(t *testing.T) {
	b := newBLZ().val(0, 1, 4, 4, 2)
	w := make([]float32, 2*3*3*2)
	for i := range w {
		w[i] = float32(i%5) - 2
	}
	b.fixed(10, []int{2, 3, 3, 2}, w).fixed(11, []int{2}, []float32{0.5, -0.5})
	b.fixed(12, []int{2}, []float32{1, -1}).fixed(13, []int{2}, []float32{0.1, 0.2})
	b.ints(14, []int{8}, []int32{0, 0, 1, 1, 1, 1, 0, 0})
	b.op(op{Op: "CONV_2D", In: []int{0, 10, 11}, Out: []int{1}, SH: 1, SW: 1, Pad: "EXPLICIT", P: 1, Act: "RELU6"})
	b.op(op{Op: "RESIZE_NEAREST_NEIGHBOR", In: []int{1}, Out: []int{2}})
	b.op(op{Op: "ADD", In: []int{2, 12}, Out: []int{3}})
	b.op(op{Op: "PRELU", In: []int{3, 13}, Out: []int{4}})
	b.op(op{Op: "LOGISTIC", In: []int{4}, Out: []int{5}, Act: "RELU"})
	b.op(op{Op: "MAX_POOL_2D", In: []int{5}, Out: []int{6}, FH: 3, FW: 3, SH: 2, SW: 2, Pad: "SAME"})
	b.op(op{Op: "PAD", In: []int{6, 14}, Out: []int{7}})
	b.op(op{Op: "MAX_POOL_2D", In: []int{7}, Out: []int{8}, FH: 2, FW: 2, SH: 2, SW: 2, Pad: "VALID"})
	b.op(op{Op: "CONCATENATION", In: []int{8, 8}, Out: []int{9}, Axis: -1})
	b.val(15, 1, 36)
	b.op(op{Op: "RESHAPE", In: []int{9}, Out: []int{15}})
	m := mustModel(t, b.bytes(0, 15))
	in := make([]float32, 4*4*2)
	for i := range in {
		in[i] = float32(i%7)/3 - 1
	}
	outs, err := m.run(in)
	if err != nil {
		t.Fatal(err)
	}
	if len(outs) != 1 || len(outs[0]) != 36 {
		t.Fatalf("outputs %d", len(outs[0]))
	}
	for i, v := range outs[0] {
		if v <= 0 || v >= 1 || v != outs[0][i/4*4+i%2] {
			t.Fatalf("out %d: %v (each a logistic's, twice)", i, v)
		}
	}

	if _, err := mustModel(t, newBLZ().val(0, 1, 1, 1, 1).op(op{Op: "FOO", In: []int{0}, Out: []int{1}}).bytes(0, 1)).run([]float32{1}); err == nil {
		t.Fatal("an op not known run")
	}
	good := oneOutput()
	for name, bad := range map[string][]byte{
		"short":       []byte("BLZ"),
		"not ours":    []byte("ABCD1234"),
		"cut short":   good[:12],
		"not json":    append([]byte("BLZ1\x01\x00\x00\x00"), '{'),
		"out of blob": newBLZ().fixed(1, []int{1}, []float32{1}).bytes(0, 1)[:len(newBLZ().fixed(1, []int{1}, []float32{1}).bytes(0, 1))-1],
	} {
		if _, err := loadModel(bad); err == nil {
			t.Errorf("%s: loaded", name)
		}
	}
}
