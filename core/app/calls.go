package app

import (
	"context"
	"errors"
	"log"
	"strings"
	"time"

	"github.com/svanichkin/saycore/contacts"
	"github.com/svanichkin/saycore/core"
	"github.com/svanichkin/saycore/ghost"
	"github.com/svanichkin/saycore/network/tcp"
)

// Way is how a call is made: with video or not (ghost mode apart, kept for
// each address: App.Ghost). A voice call starts with both cameras off
// (network/tcp: video=0). In ghost mode our voice is masked (package
// ghost), our eyes covered, no direct link is asked (the peer learns only
// our Yggdrasil address) and nothing of us is sent: no name, no version, no
// card (network/tcp).
type Way int

const (
	Voice Way = iota // a voice call: the cameras off at first
	Video            // a video call
)

// Events are what an app hears of the calls made to the book: Dialing as
// one begins (cancel gives it up), Step as where it is changes (the app's
// api.Dialing: the step, its target, the try), Ended the moment it is over
// (err: how it ended, api.NotTaken; nil, a call had and hung up), Dialed
// once its end was shown (a reason stays a moment). Any may be nil.
type Events struct {
	Dialing func(cancel context.CancelFunc)
	Step    func()
	Ended   func(err error)
	Dialed  func(err error)
}

// Stepped: the call being dialled is at another step (told as Step).
func (a *App) Stepped() {
	a.mu.Lock()
	f := a.events.Step
	a.mu.Unlock()
	if f != nil {
		f()
	}
}

// CallAddress calls an address typed or pasted, the way w, in ghost mode or
// not (kept for the address); not an address: an error.
func (a *App) CallAddress(s string, w Way, inGhost bool) error {
	host, port, err := contacts.ParseAddr(strings.TrimSpace(s))
	if err != nil {
		return err
	}
	a.SetGhost(host, inGhost)
	a.Call(contacts.Device{Host: host, Port: port}, w)
	return nil
}

// SetEvents gives the calls' events to e.
func (a *App) SetEvents(e Events) {
	a.mu.Lock()
	a.events = e
	a.mu.Unlock()
}

// SetDial is how calls are made, once the node is up and listening: to
// one device, or to a person's at once (the first to answer is the call).
func (a *App) SetDial(dial func(ctx context.Context, ds []contacts.Device) error) {
	a.mu.Lock()
	a.dial = dial
	a.mu.Unlock()
}

// LastWay is how the call with host was made last (a video call at first).
func (a *App) LastWay(host string) Way {
	if a.store.VoiceCall(host) {
		return Voice
	}
	return Video
}

// Ghost reports whether calls with host are in ghost mode: kept on its card,
// or, for an address of no card (or one not written), beside the settings.
func (a *App) Ghost(host string) bool { return a.store.Ghost(host) || ghost.For(host) }

// SetGhost keeps whether calls with host are in ghost mode.
func (a *App) SetGhost(host string, on bool) {
	kept := a.store.SetGhost(host, on)
	ghost.SetFor(host, on && !kept)
}

// SetPersonGhost keeps whether calls with the person are in ghost mode, for
// all their devices: their card written once.
func (a *App) SetPersonGhost(uid string, on bool) {
	p := a.store.Snapshot().ByUID(uid)
	if p == nil {
		return
	}
	_, err := a.store.Update(uid, func(q *contacts.Person) {
		for _, d := range q.Devices {
			q.SetGhost(d.Host, on)
		}
	})
	for _, d := range p.Devices {
		ghost.SetFor(d.Host, on && err != nil)
	}
}

// ghostsToCards moves the ghost modes kept beside the settings on to the
// cards their addresses are on (one added to the book since; the system's
// book before kept none).
func (a *App) ghostsToCards() {
	a.ghosts.Lock()
	defer a.ghosts.Unlock()
	for _, host := range ghost.Hosts() {
		_, p, _ := a.store.PersonOf(host)
		if p == nil || !p.Has(host) || a.ghostMoved[host] {
			continue
		}
		if a.ghostMoved == nil {
			a.ghostMoved = map[string]bool{}
		}
		a.ghostMoved[host] = true
		a.SetGhost(host, true)
	}
}

// PersonGhost reports whether ghost mode is on for the person (their card's
// switch turns it for all their devices): on for any of them.
func (a *App) PersonGhost(uid string) bool {
	p := a.store.Snapshot().ByUID(uid)
	if p == nil {
		return false
	}
	for _, d := range p.Devices {
		if a.Ghost(d.Host) {
			return true
		}
	}
	return false
}

// Call dials a device, the way w (kept for its address), in ghost mode if
// its switch is on for it.
func (a *App) Call(d contacts.Device, w Way) {
	a.store.SetVoiceCall(d.Host, w == Voice)
	a.mu.Lock()
	dial := a.dial
	a.mu.Unlock()
	if dial != nil { // nil: the node not up yet
		inGhost := a.Ghost(d.Host)
		a.Place(d, func(ctx context.Context, d contacts.Device) error {
			defer dialWay(w, inGhost)()
			return a.dialNoted(ctx, dial, []contacts.Device{d})
		})
	}
}

// dialWay makes our next HELLO say how the call is made (ghost mode: the
// voice and links follow it; a voice call: the cameras off), until done.
func dialWay(w Way, inGhost bool) (done func()) {
	tcp.SetCallGhost(inGhost)
	tcp.SetCallVoice(w == Voice)
	return func() {
		tcp.SetCallGhost(false)
		tcp.SetCallVoice(false)
	}
}

// CallPerson calls the person's devices at once, the way w (kept for each
// address), in ghost mode if its switch is on for them (PersonGhost); the
// first to answer is the call.
func (a *App) CallPerson(uid string, w Way) {
	ds := a.Callable(uid)
	a.mu.Lock()
	dial := a.dial
	a.mu.Unlock()
	if dial == nil || len(ds) == 0 { // nil: the node not up yet
		return
	}
	for _, d := range ds {
		a.store.SetVoiceCall(d.Host, w == Voice)
	}
	inGhost := a.PersonGhost(uid)
	a.Place(ds[0], func(ctx context.Context, _ contacts.Device) error {
		defer dialWay(w, inGhost)()
		return a.dialNoted(ctx, dial, ds)
	})
}

// dialNoted calls ds with dial; not taken (nobody answered, busy, given
// up, not reached), the call goes into the history for each of them (one
// taken goes there from network/tcp, the device that took it).
func (a *App) dialNoted(ctx context.Context, dial func(ctx context.Context, ds []contacts.Device) error, ds []contacts.Device) error {
	at := time.Now()
	err := dial(ctx, ds)
	if err != nil {
		a.notTaken(ds, at)
	}
	return err
}

// CanCall reports whether a call can go to host: it is not this device, and
// we are on the network. Whether it is there, only the call tells.
func (a *App) CanCall(host string) bool {
	self := a.store.Snapshot().Self
	a.mu.Lock()
	defer a.mu.Unlock()
	return host != self && !a.cutOff()
}

// Callable are the person's devices a call goes to: all but this one, and
// none while we are off the network (CanCall).
func (a *App) Callable(uid string) []contacts.Device {
	sn := a.store.Snapshot()
	p := sn.ByUID(uid)
	if p == nil {
		return nil
	}
	var ds []contacts.Device
	for _, d := range p.Devices {
		if a.CanCall(d.Host) {
			ds = append(ds, d)
		}
	}
	return ds
}

// Calling reports whether a call to the book is being made (dialled, or on).
func (a *App) Calling() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.calling != nil
}

// CancelDial gives up the call being dialled (its redials too), if any.
func (a *App) CancelDial() {
	a.mu.Lock()
	cancel := a.calling
	a.mu.Unlock()
	if cancel != nil {
		log.Printf("[p2p] the call being dialled is given up")
		cancel()
	}
}

// reasonStays is how long a call's end's reason stays on the screen (a
// test's own: none).
var reasonStays = 2 * time.Second

// Place makes a call with dial (a few tries, or the command line's redials
// until hung up), telling the events (Dialing, then Dialed).
func (a *App) Place(d contacts.Device, dial func(ctx context.Context, d contacts.Device) error) {
	a.mu.Lock()
	if a.calling != nil {
		a.mu.Unlock()
		return // a call on
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.calling = cancel
	ev := a.events
	a.mu.Unlock()
	if ev.Dialing != nil {
		ev.Dialing(cancel)
	}
	go func() {
		err := dial(ctx, d)
		a.mu.Lock()
		a.calling = nil
		a.mu.Unlock()
		cancel()
		if ev.Ended != nil {
			ev.Ended(err)
		}
		if err != nil && !errors.Is(err, context.Canceled) && !core.NotTaken(err) {
			log.Printf("[p2p] call to %s: %v", d.Addr(), err)
			time.Sleep(reasonStays)
		}
		a.changed()
		if ev.Dialed != nil {
			ev.Dialed(err)
		}
	}()
}
