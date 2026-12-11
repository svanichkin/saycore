package snow

import (
	"testing"
	"time"

	"github.com/svanichkin/saycore/codec"
)

// Snow of a size, in pixels and in cells; none of no size; rows of a
// frame's cells replaced, not past its end.
func TestSnow(t *testing.T) {
	if Pixels(0, 4, time.Now()) != nil || Cells(0, 1) != nil {
		t.Fatal("snow of no size")
	}
	p := Pixels(6, 4096, time.Now()) // tall: a bright streak among the rows
	if p.W != 6 || len(p.Y) != 6*4096 || p.Cb[0] != 128 {
		t.Fatalf("%dx%d", p.W, p.H)
	}
	c := Cells(4, 2)
	if c == nil || c.Cols != 4 || c.Rows != 2 {
		t.Fatal("no cells")
	}
	f := &codec.TextFrame{Cols: 4, Rows: 3, Glyphs: make([]byte, 12), FgYCbCr: make([]byte, 36), BgYCbCr: make([]byte, 36)}
	Rows(f, 1, 3)
	Rows(f, 2, 5) // past the end: nothing
	Rows(f, 1, 1) // none: nothing
}
