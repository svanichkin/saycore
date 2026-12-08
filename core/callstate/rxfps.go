package callstate

import (
	"sync"
	"time"
)

// rxFPS counts the peer's frames as the call's video gives them to the
// screens, a second at a time: every screen shows the same figure.
var rxFPS frameCount

type frameCount struct {
	mu       sync.Mutex
	lastTick time.Time
	frames   int
	perSec   int
}

func (c *frameCount) note(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lastTick.IsZero() {
		c.lastTick = now
	}
	c.frames++
	if elapsed := now.Sub(c.lastTick); elapsed >= time.Second {
		c.perSec = int(float64(c.frames) / elapsed.Seconds())
		c.frames, c.lastTick = 0, now
	}
}

// NoteRxVideoFrame counts a frame of the peer's given to the screens.
func NoteRxVideoFrame() { rxFPS.note(time.Now()) }

// RxVideoFPS is the frames a second of the peer's video.
func RxVideoFPS() int {
	rxFPS.mu.Lock()
	defer rxFPS.mu.Unlock()
	return rxFPS.perSec
}

// SetRxVideoFPS makes it n (a picture made for a shot).
func SetRxVideoFPS(n int) {
	rxFPS.mu.Lock()
	rxFPS.perSec, rxFPS.frames, rxFPS.lastTick = n, 0, time.Now()
	rxFPS.mu.Unlock()
}
