//go:build !plan9

package device

import (
	"errors"
	"sync"
	"testing"
	"time"
)

// A ring starts quiet and rises to its full level, never back down.
func TestToneGainRises(t *testing.T) {
	rise := 1000
	prev := 0.0
	for i := 0; i <= rise+10; i += 10 {
		g := toneGain(i, rise)
		if g < prev || g > 1 {
			t.Fatalf("gain %v at %d after %v", g, i, prev)
		}
		prev = g
	}
	if toneGain(0, rise) > 0.1 || toneGain(rise, rise) != 1 {
		t.Fatalf("from %v to %v", toneGain(0, rise), toneGain(rise, rise))
	}
}

// fakeSpeaker is the tones' device and its queue: what is queued while it
// runs is played at once.
type fakeSpeaker struct {
	mu            sync.Mutex
	running       bool
	starts, stops int
	fail          int // starts that fail first
	played        int
	whileStopped  bool // something was queued while it did not run
}

func (f *fakeSpeaker) Start() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail > 0 {
		f.fail--
		return errors.New("busy")
	}
	f.running = true
	f.starts++
	return nil
}

func (f *fakeSpeaker) Stop() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.running = false
	f.stops++
	return nil
}

func (f *fakeSpeaker) State() RingState {
	f.mu.Lock()
	defer f.mu.Unlock()
	return RingState{Written: uint64(f.played), Played: uint64(f.played)}
}

func (f *fakeSpeaker) Write(samples []int16) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.whileStopped = f.whileStopped || !f.running
	f.played += len(samples)
	return len(samples)
}

func (f *fakeSpeaker) wait(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
		f.mu.Lock()
		done := ok()
		f.mu.Unlock()
		if done {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("never: %s", what)
		}
	}
}

// The device runs while there is something to play and a while after, then
// rests; a sound starts it again, whole; a ring keeps it running.
func TestTonesDeviceRests(t *testing.T) {
	const rate = 8000
	tonePlayer.once.Do(func() { tonePlayer.rate = rate }) // no device of the system's
	f, end, over := &fakeSpeaker{fail: 1}, make(chan struct{}), make(chan struct{})
	const rest = 60 * time.Millisecond
	go func() { defer close(over); serveTones(f, f, rate, rest, end) }()
	defer func() { close(end); <-over }()

	PlayEffect(make([]int16, 1000), rate) // the first start failed: tried again
	f.wait(t, "the sound played", func() bool { return f.played == 1000 })
	f.wait(t, "the device at rest", func() bool { return f.stops == 1 && !f.running })
	PlayEffect(make([]int16, 500), rate)
	f.wait(t, "the next sound played", func() bool { return f.played == 1500 && f.starts == 2 })

	stop := PlayTone(make([]int16, 400), rate, true)
	time.Sleep(4 * rest)
	f.mu.Lock()
	running, stops := f.running, f.stops
	f.mu.Unlock()
	if !running || stops > 2 {
		t.Errorf("while it rings: running %v, stopped %d times", running, stops)
	}
	stop()
	f.wait(t, "at rest after the ring", func() bool { return !f.running })
	if f.whileStopped {
		t.Error("a sound was queued while the device did not run")
	}
}
