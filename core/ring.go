package core

import "sync"

// Ringer is the ring the caller hears (Sounds.RingBack): Start begins it
// (once), End stops it for good; either may come from another goroutine,
// End before Start.
type Ringer struct {
	mu   sync.Mutex
	on   Sounds // who rings (nil: no one)
	done bool
}

// Start begins the ring, unless it began or ended already.
func (r *Ringer) Start() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if s := sounds.Load(); s != nil && !r.done && r.on == nil {
		r.on = *s
		r.on.RingBack(true)
	}
}

// End stops the ring for good.
func (r *Ringer) End() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.done = true
	if r.on != nil {
		r.on.RingBack(false)
		r.on = nil
	}
}

// TryRing is the ring of a call redialled: each try's own, from the ring
// there to whatever comes next.
type TryRing struct {
	mu sync.Mutex
	r  *Ringer
}

// On follows the dialling to step.
func (t *TryRing) On(step DialStep) {
	t.mu.Lock()
	defer t.mu.Unlock()
	switch {
	case step == DialCalling:
		if t.r != nil {
			t.r.End()
		}
		t.r = &Ringer{}
	case t.r == nil:
	case step == DialRingingThere:
		t.r.Start() // it rings there
	default:
		t.r.End()
	}
}

// End stops the ring for good.
func (t *TryRing) End() { t.On(DialLost) }
