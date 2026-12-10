package api

import (
	"errors"
	"time"

	"github.com/svanichkin/saycore/codec"
	"github.com/svanichkin/saycore/ghost"
	"github.com/svanichkin/saycore/network/udp"
)

// Ghost mode's voices (the settings' «Призрак»: the menu changes them) and
// its cover of our camera's picture.

// GhostVoice is a voice of ghost mode: its id, its name ("": «Голос N»)
// and its knobs' values by key.
type GhostVoice struct {
	ID     string             `json:"id"`
	Name   string             `json:"name,omitempty"`
	Values map[string]float64 `json:"values"`
}

// GhostVoiceOf is the voice id (false: none such).
func GhostVoiceOf(id string) (GhostVoice, bool) {
	v, ok := ghost.Get(id)
	if !ok {
		return GhostVoice{}, false
	}
	return GhostVoice{ID: v.ID, Name: v.Name, Values: v.Values}, true
}

// GhostChosen is the id of the voice calls are in.
func GhostChosen() string { return ghost.Chosen() }

// GhostKnobs is how many knobs a voice has (its settings' lines before
// Ресет).
func GhostKnobs() int { return len(ghost.Knobs) }

// GhostStill is a still picture of our camera's (fr) covered as ghost mode
// covers it in a call, made for a pane of cols x rows cells, as for a
// screenshot; an error when no face is found in it.
func GhostStill(fr codec.Frame, cols, rows int) (*codec.TextFrame, error) {
	e := newEyes()
	var out []byte
	shown := false
	for i := range 12 { // found, and sure of: a second's frames
		out, shown = e.Frame(fr.Data, fr.Width, fr.Height, time.Duration(i)*time.Second/30)
	}
	if !shown {
		return nil, errors.New("say: no face found in the picture")
	}
	return udp.SelfView(codec.Frame{Data: out, Width: fr.Width, Height: fr.Height}, cols, rows, udp.NewSelfViewEncoder())
}

// eyes covers the eyes of the faces in a frame (ghost.Eyes).
type eyes interface {
	Frame(data []byte, w, h int, at time.Duration) ([]byte, bool)
}

// newEyes finds and covers the eyes (ghost.NewEyes); a test's own knows
// where the face is.
var newEyes = func() eyes { return ghost.NewEyes() }

// SetGhostColour gives the colour ghost mode's cover is filled with when
// "our colour" is chosen: the app's (nil: the core's own). Asked at each
// frame.
func SetGhostColour(f func() [3]int) { ghost.SetAccent(f) }
