package api

import (
	"github.com/svanichkin/saycore/core/menu"
	"github.com/svanichkin/saycore/ghost"
)

// The marks' colours: green on, added, online; red off, deleting, offline,
// x with words; orange x alone (it closes, hangs up, cancels).
var (
	Green  = menu.Green
	Red    = menu.Red
	Orange = menu.Orange
)

// Trash is the delete's text under the line (the font's trash can), Copy
// the sign of what copies (Item.Icon "copy": two squares).
const (
	Trash = menu.Trash
	Copy  = menu.Clipboard
)

// SetGhostColour gives the colour ghost mode's cover is filled with when
// "our colour" is chosen: the app's (nil: the core's own). Asked at each
// frame.
func SetGhostColour(f func() [3]int) { ghost.SetAccent(f) }
