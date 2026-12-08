//go:build !plan9

package device

import (
	"log"
	"sync"
	"time"

	malgo "github.com/svanichkin/saycore/third_party/malgo"
)

// The tones (a call ringing, the fail sound) play on a device of their own,
// apart from a call's sound, opened once when Say starts (WarmTones) and
// kept open: Core Audio took seconds to open a device on a busy Mac, and a
// ring is wanted at once. It runs only while there is something to play and
// toneRest after: running, silent or not, it keeps the computer from
// sleeping and takes CPU. It is served as a call's speaker is: its audio
// thread runs only C, from a ring (ring.go) a goroutine keeps a little
// ahead (toneAhead), so a tone stopped stops at once.

// toneAhead is how far ahead of the device the tones are queued.
const toneAhead = 80 * time.Millisecond

// toneRest is how long the device runs on in silence: a menu's sounds come
// seconds apart, each at once.
const toneRest = 10 * time.Second

// toneRise is how long a ring takes to reach its full level, from
// toneQuiet of it.
const (
	toneRise  = 8 * time.Second
	toneQuiet = 0.08
)

// toneGain is the level of sample i of a ring rising over rise samples:
// from toneQuiet up, in steps the ear hears as even (squared).
func toneGain(i, rise int) float64 {
	if i >= rise {
		return 1
	}
	k := float64(i) / float64(rise)
	return toneQuiet + (1-toneQuiet)*k*k
}

// toneTrack is a tone being played.
type toneTrack struct {
	gen   func(dst []int16) // a stream made as it plays (PlayStream), instead of pcm
	pcm   []int16
	loop  bool
	pos   int // the next sample to queue
	total int // samples queued so far
}

var tonePlayer struct {
	once  sync.Once
	mu    sync.Mutex
	rate  int
	track *toneTrack
	fx    *toneTrack // a short sound over the track (PlayEffect)
}

// toneWake: there is something to play.
var toneWake = make(chan struct{}, 1)

func wakeTones() {
	select {
	case toneWake <- struct{}{}:
	default:
	}
}

// WarmTones opens the tones' device aside, at rate (the tones' own); a
// call's ring then starts at once.
func WarmTones(rate int) {
	tonePlayer.once.Do(func() {
		tonePlayer.rate = rate
		go runTones(rate)
	})
}

// PlayTone plays pcm (mono 16-bit at the rate WarmTones was given): round
// and round when loop (a call ringing, rising from quiet), else once (the
// fail sound). It replaces a tone playing. stop ends it at once; it may be
// called again.
func PlayTone(pcm []int16, rate int, loop bool) (stop func()) {
	WarmTones(rate)
	t := &toneTrack{pcm: pcm, loop: loop}
	tonePlayer.mu.Lock()
	if tonePlayer.rate != rate {
		log.Printf("[audio] tone at %d Hz on a device at %d Hz", rate, tonePlayer.rate)
	}
	tonePlayer.track = t
	tonePlayer.mu.Unlock()
	wakeTones()
	return func() {
		tonePlayer.mu.Lock()
		if tonePlayer.track == t {
			tonePlayer.track = nil
		}
		tonePlayer.mu.Unlock()
	}
}

// PlayEffect plays a short sound once over whatever plays (a menu's
// sound): mixed in, not replacing it; a new one replaces the one before.
func PlayEffect(pcm []int16, rate int) {
	WarmTones(rate)
	tonePlayer.mu.Lock()
	tonePlayer.fx = &toneTrack{pcm: pcm}
	tonePlayer.mu.Unlock()
	wakeTones()
}

// PlayStream plays what gen makes, as it is needed (a little ahead of the
// device, toneAhead), until stop: a sound that changes while it plays (a
// voice being tuned). It replaces a tone playing, and a ring replaces it.
// gen runs on the tones' goroutine.
func PlayStream(gen func(dst []int16), rate int) (stop func()) {
	WarmTones(rate)
	t := &toneTrack{gen: gen}
	tonePlayer.mu.Lock()
	tonePlayer.track = t
	tonePlayer.mu.Unlock()
	wakeTones()
	return func() {
		tonePlayer.mu.Lock()
		if tonePlayer.track == t {
			tonePlayer.track = nil
		}
		tonePlayer.mu.Unlock()
	}
}

// runTones opens the device and serves it for as long as Say runs.
func runTones(rate int) {
	callStreams()
	ctx, err := malgo.InitContext(nil, malgo.ContextConfig{}, func(message string) {
		log.Printf("[malgo] %s", message)
	})
	if err != nil {
		log.Printf("[audio] tones: %v", err)
		return
	}
	ring, err := newNativeRing(rate, 1)
	if err != nil {
		log.Printf("[audio] tones: %v", err)
		return
	}
	cfg := malgo.DefaultDeviceConfig(malgo.Playback)
	cfg.Playback.Format = malgo.FormatS16
	cfg.Playback.Channels = 1
	cfg.SampleRate = uint32(rate)
	dev, err := malgo.InitDeviceRaw(ctx.Context, cfg, deviceDataProc(), ring.ptr(), nil)
	if err != nil {
		log.Printf("[audio] tones: %v", err)
		return
	}
	serveTones(dev, ring, rate, toneRest, nil)
}

// toneDevice is the tones' device: started, it plays the ring.
type toneDevice interface {
	Start() error
	Stop() error
}

// toneQueue is the ring the device plays from.
type toneQueue interface {
	State() RingState
	Write(samples []int16) int
}

// serveTones keeps the queue a little ahead of dev while there is something
// to play, dev stopped once there was nothing for rest; until end is closed
// (nil: never).
func serveTones(dev toneDevice, ring toneQueue, rate int, rest time.Duration, end <-chan struct{}) {
	running := false
	run := func() bool {
		if running {
			return true
		}
		if err := dev.Start(); err != nil {
			log.Printf("[audio] tones: %v", err)
			return false
		}
		running = true
		return true
	}
	run() // once as Say starts: the system's first start is its slowest
	buf := make([]int16, int(toneAhead.Seconds()*float64(rate)))
	rise := int(toneRise.Seconds() * float64(rate))
	for {
		tonePlayer.mu.Lock()
		t, fx := tonePlayer.track, tonePlayer.fx
		tonePlayer.mu.Unlock()
		wait := ringPoll
		switch {
		case t != nil || fx != nil:
			if !run() {
				wait = time.Second // tried again, if it is still to be played
				break
			}
			st := ring.State()
			if room := len(buf) - int(st.Written-st.Played); room > 0 {
				ring.Write(buf[:fillTones(buf[:room], t, fx, rise)])
			}
		case running:
			select {
			case <-end:
				return
			case <-toneWake:
			case <-time.After(rest):
				if err := dev.Stop(); err != nil {
					log.Printf("[audio] tones: %v", err)
				}
				running = false
			}
			continue
		default:
			select {
			case <-end:
				return
			case <-toneWake:
			}
			continue
		}
		select {
		case <-end:
			return
		case <-time.After(wait):
		}
	}
}

// fillTones puts what comes next of t and fx into buf (a device's, as much
// as it has room for) and returns how many samples that is; one played to
// its end is over.
func fillTones(buf []int16, t, fx *toneTrack, rise int) (n int) {
	room := len(buf)
	clear(buf[:room])
	switch {
	case t != nil && t.gen != nil:
		t.gen(buf[:room])
		n = room
	case t != nil:
		for n < room {
			if t.pos >= len(t.pcm) {
				if !t.loop {
					break
				}
				t.pos = 0
			}
			v := float64(t.pcm[t.pos])
			if t.loop && t.total < rise {
				v *= toneGain(t.total, rise)
			}
			buf[n] = int16(v)
			n++
			t.pos++
			t.total++
		}
		if !t.loop && t.pos >= len(t.pcm) {
			tonePlayer.mu.Lock()
			if tonePlayer.track == t {
				tonePlayer.track = nil // all queued: played out within toneAhead
			}
			tonePlayer.mu.Unlock()
		}
	}
	if fx != nil { // a menu's sound over whatever plays
		k := 0
		for ; k < room && fx.pos < len(fx.pcm); k++ {
			v := int32(buf[k]) + int32(fx.pcm[fx.pos])
			buf[k] = int16(max(-32768, min(32767, v)))
			fx.pos++
		}
		n = max(n, k)
		if fx.pos >= len(fx.pcm) {
			tonePlayer.mu.Lock()
			if tonePlayer.fx == fx {
				tonePlayer.fx = nil
			}
			tonePlayer.mu.Unlock()
		}
	}
	return n
}
