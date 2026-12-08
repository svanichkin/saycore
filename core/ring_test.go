package core

import (
	"slices"
	"testing"
)

type heard struct{ got []string }

func (h *heard) RingBack(on bool) {
	if on {
		h.got = append(h.got, "on")
	} else {
		h.got = append(h.got, "off")
	}
}
func (h *heard) NotTaken() { h.got = append(h.got, "fail") }

// The app is told once that the call rings and once that it is over, in
// whatever order the core asks; each try of a redial rings on its own.
func TestRingTold(t *testing.T) {
	h := &heard{}
	SetSounds(h)
	defer SetSounds(nil)
	r := &Ringer{}
	r.Start()
	r.Start()
	r.End()
	r.End()
	r.Start() // over for good
	(&Ringer{}).End()
	var try TryRing
	for _, s := range []DialStep{DialCalling, DialRingingThere, DialLost, DialCalling, DialRingingThere, DialConnected} {
		try.On(s)
	}
	try.End()
	TellNotTaken()
	if want := []string{"on", "off", "on", "off", "on", "off", "fail"}; !slices.Equal(h.got, want) {
		t.Fatalf("told %v, want %v", h.got, want)
	}
}

// No sounds given: silence.
func TestRingSilent(t *testing.T) {
	SetSounds(nil)
	r := &Ringer{}
	r.Start()
	r.End()
	TellNotTaken()
}
