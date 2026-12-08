package core

import "sync/atomic"

// Sounds is what the caller hears of a call made, played by the app (its
// own sounds, or none): the core only says when.
type Sounds interface {
	// RingBack: on, the call is being dialled; off, answered or over. Once
	// on, always off in the end.
	RingBack(on bool)
	// NotTaken: the call ended untaken (busy, declined, unanswered).
	NotTaken()
}

var sounds atomic.Pointer[Sounds]

// SetSounds gives what is heard of a call made to s (nil: silence).
func SetSounds(s Sounds) {
	if s == nil {
		sounds.Store(nil)
		return
	}
	sounds.Store(&s)
}

// TellNotTaken tells the app a call made was not taken.
func TellNotTaken() {
	if s := sounds.Load(); s != nil {
		(*s).NotTaken()
	}
}
