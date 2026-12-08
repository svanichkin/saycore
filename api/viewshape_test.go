package api

import "testing"

// The peer is asked for the shape the app shows, within the camera's.
func TestSetViewShape(t *testing.T) {
	defer viewShape.Store(nil)
	drain := func() (n int) {
		for {
			select {
			case <-viewChanges:
				n++
			default:
				return n
			}
		}
	}
	drain()
	if c, r, ok := (phone{}).View(); !ok || c != 88 || r != 36 {
		t.Fatalf("none given: %dx%d", c, r)
	}
	for _, c := range []struct{ w, h, cols, rows int }{{300, 300, 72, 36}, {1618, 1000, 88, 27}, {0, 0, 88, 36}} {
		SetViewShape(c.w, c.h)
		if cols, rows, _ := (phone{}).View(); cols != c.cols || rows != c.rows {
			t.Errorf("%dx%d: %dx%d cells, want %dx%d", c.w, c.h, cols, rows, c.cols, c.rows)
		}
		if drain() != 1 {
			t.Errorf("%dx%d: the peer not told once", c.w, c.h)
		}
		if SetViewShape(c.w, c.h); drain() != 0 {
			t.Errorf("%dx%d again: the peer told", c.w, c.h)
		}
	}
}
