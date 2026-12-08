package ghost

import "sync/atomic"

// accentOf is the colour the app gives the cover filled with "our colour"
// (FillAccent): each interface has its own.
var accentOf atomic.Pointer[func() [3]int]

// SetAccent gives the colour of the cover filled with our colour (nil: the
// core's own, cyan).
func SetAccent(f func() [3]int) {
	if f == nil {
		accentOf.Store(nil)
		return
	}
	accentOf.Store(&f)
}

// Accent is that colour now.
func Accent() [3]int {
	if f := accentOf.Load(); f != nil {
		return (*f)()
	}
	return [3]int{0, 255, 255}
}
