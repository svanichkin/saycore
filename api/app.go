// Say's data for the app (core/app): the address book, who of it is
// there, the calls made to it, the diagnostics. No interface in it: the
// app shows it its own way and hears what changed (StartApp's changed, and
// core/app's App.SetEvents: a call to the book dialled, where it is, over).
package api

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/svanichkin/saycore/contacts"
	"github.com/svanichkin/saycore/core"
	coreapp "github.com/svanichkin/saycore/core/app"
	"github.com/svanichkin/saycore/network"
	"github.com/svanichkin/saycore/network/relay"
	"github.com/svanichkin/saycore/network/tcp"
)

// Avatar is a person's picture: Photo(UID, Tag, px) when Tag is set (it
// changes with the picture), else the Initials.
type Avatar struct {
	UID      string `json:"uid"`
	Tag      string `json:"tag,omitempty"`
	Initials string `json:"initials,omitempty"`
}

// AvatarOf is the person's picture as an app shows it (nil: no one).
func AvatarOf(p *contacts.Person) *Avatar {
	if p == nil {
		return nil
	}
	return &Avatar{UID: p.UID, Tag: p.PhotoTag(), Initials: p.Initials()}
}

var (
	appMu   sync.Mutex
	theApp  *coreapp.App
	appStop context.CancelFunc
)

// StartApp makes Say's data, once, from Configure's settings (Menu: where
// they are kept, Contacts, Port): who of the contacts is online asked now
// and then, the cards given in calls, once the node is started too (Start,
// before it or after). kind is this device's label as Say puts it on our
// card, in the app's words ("Телефон"); changed is told after every change
// an app may show (nil: none). The data made (core/app's App), or the
// ones made before.
func StartApp(kind string, changed func()) (*coreapp.App, error) {
	a, made, err := openApp(kind, changed)
	if err != nil {
		return nil, err
	}
	if made {
		a.SetPeers(0) // no node yet
		useDial(a)
	}
	appOnline()
	return a, nil
}

// appOnline puts the data on the node, once both are there (StartApp and
// Start, in either order): our address on it, the relay for waking phones,
// the peers it has, the cards given in calls, who of the contacts is
// online asked now and then.
func appOnline() {
	t, err := transport()
	if err != nil {
		return
	}
	appMu.Lock()
	a := theApp
	if a == nil || appStop != nil {
		appMu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	appStop = cancel
	appMu.Unlock()
	if self := t.LocalAddr(); self != "" {
		a.SetSelf(self)
	}
	if relay.There() {
		a.SetRelayDial(t.DialTCP)
	}
	tcp.SetCards(a.Store().MyCardFor, a.TakeCard)
	go watchNetwork(ctx, a, t)
	go func() {
		// Asked once the node has found the network: before, every
		// contact would look offline.
		if t.WaitReady(ctx, onlineWait) != nil && ctx.Err() != nil {
			return
		}
		a.WatchPresence(ctx, func(host string, port int, wait time.Duration) bool {
			return tcp.Probe(host, port, t.DialTCP, wait)
		})
	}()
	a.Changed() // the screens shown before the data was made show it now
}

// networkEvery is how often the node's peers are looked at.
const networkEvery = time.Second

// watchNetwork tells the data the peers the node has, until ctx ends (the
// node stopped: none).
func watchNetwork(ctx context.Context, a *coreapp.App, t network.Transport) {
	tick := time.NewTicker(networkEvery)
	defer tick.Stop()
	for {
		peers, _ := t.Joined()
		a.SetPeers(peers)
		select {
		case <-ctx.Done():
			a.SetPeers(0)
			return
		case <-tick.C:
		}
	}
}

// onlineWait: who is online is asked once the node is up, or after so long.
const onlineWait = 30 * time.Second

// openApp makes the data (made false: it was made before).
func openApp(kind string, changed func()) (a *coreapp.App, made bool, err error) {
	s := configured()
	if s == nil {
		return nil, false, errors.New("say: not configured")
	}
	appMu.Lock()
	defer appMu.Unlock()
	if theApp != nil {
		return theApp, false, nil
	}
	if s.Menu == "" || (s.ContactsFixed && s.Contacts == "") {
		return nil, false, errors.New("say: no folder for the settings")
	}
	contactsDir := s.Contacts
	if s.ContactsFixed {
		contacts.FixFolder(contactsDir) // the app's own folder: no other is chosen
		contactsDir = ""
	}
	a = coreapp.New(s.Menu, contactsDir, "", kind, s.Port, changed)
	theApp = a
	tcp.SetGhostMemory(a.Ghost, a.SetGhost)             // ghost mode remembered for whoever calls
	prefsChanged.Do(func() { core.OnPrefs(a.Changed) }) // a switch turned: every screen shows it
	return a, true, nil
}

var prefsChanged sync.Once

// TheApp is the data StartApp made.
func TheApp() (*coreapp.App, error) {
	appMu.Lock()
	a := theApp
	appMu.Unlock()
	if a == nil {
		return nil, errors.New("say: no data yet (StartApp)")
	}
	return a, nil
}

// Demo is the data (StartApp's) with no network under it, as for
// screenshots: this device at self, the contacts online as online says
// (asked once), nothing called.
func Demo(self string, online func(host string) bool) error {
	a, err := TheApp()
	if err != nil {
		return err
	}
	a.SetSelf(self)
	mu.Lock()
	keySelf = self
	mu.Unlock()
	a.SetPeers(1)
	a.SetDial(func(context.Context, []contacts.Device) error { return nil })
	a.AskPresence(func(host string, _ int) bool { return online(host) })
	return nil
}

// directFirst is how long a phone seen awake is called before it is woken.
const directFirst = 2 * time.Second

// useDial makes a's calls (one device, or a person's at once): a phone
// asleep woken by the relay first, as Say's (core.Calls; taking calls,
// ListenOn, made them).
func useDial(a *coreapp.App) {
	a.SetDial(func(ctx context.Context, ds []contacts.Device) error {
		c := takingCalls()
		if c == nil {
			return errors.New("say: not taking calls (Listen)")
		}
		notePeer(ds[0].Host)
		defer noteDial(nil)
		dialStatus(a, core.DialEvent{Step: core.DialCalling, Target: core.PeerAddr(ds[0].Host, ds[0].Port), Attempt: 1})
		woken := a.ToWake(ctx, ds) // each phone asleep woken by the relay
		self := a.Store().Snapshot().Self
		// Either the call itself or the wake: a phone whose Say answered
		// lately is called first, and woken only if its call does not ring
		// there by then (its Say put to sleep since).
		wake := func(i int, rang <-chan struct{}) {
			if a.Answered(ds[i].Host) {
				select {
				case <-rang:
					return
				case <-ctx.Done():
					return
				case <-time.After(directFirst):
				}
			}
			c.Wake(ctx, self, ds[i].Host)
		}
		return c.DialAll(ctx, ds, woken, wake, func(e core.DialEvent) { dialStatus(a, e) })
	})
}

// Redial calls host by Say's command line: dialled again while the line
// drops, until hung up (HangUp).
func Redial(host string, port int) error {
	a, err := TheApp()
	if err != nil {
		return err
	}
	a.Place(contacts.Device{Host: host, Port: port}, func(ctx context.Context, d contacts.Device) error {
		c := takingCalls()
		if c == nil {
			return errors.New("say: not taking calls (ListenOn)")
		}
		defer noteDial(nil)
		return c.Redial(ctx, d.Host, d.Port, func(e core.DialEvent) { dialStatus(a, e) })
	})
	return nil
}

// dialStatus: the call being dialled is at e (Dialing), told to the app
// (core/app's Events.Step).
func dialStatus(a *coreapp.App, e core.DialEvent) {
	noteDial(&e)
	a.Stepped()
}

// NotTaken reports whether a call ended untaken there (core/app's Events'
// err): the line busy, the call declined or unanswered.
func NotTaken(err error) bool { return core.NotTaken(err) }

// stopApp stops asking who is online (Stop).
func stopApp() {
	appMu.Lock()
	defer appMu.Unlock()
	if appStop != nil {
		appStop()
		appStop = nil
	}
}

// LookupName is the address of a person in the book by name (`say
// <name>`), as typed; no one by that name: an error.
func LookupName(name string) (string, error) {
	a, err := TheApp()
	if err != nil {
		return "", err
	}
	d, ok := a.Lookup(name)
	if !ok {
		return "", fmt.Errorf("%q is not in the contacts", name)
	}
	return d.Addr(), nil
}

// PortraitOf is the picture of whoever is at host in the book (nil: no
// one; a call's portraits).
func PortraitOf(host string) *Avatar {
	a, err := TheApp()
	if err != nil {
		return nil
	}
	_, _, p := a.PersonAt(host)
	return AvatarOf(p)
}

// The ways to call (CallAddress): a voice call, a video call.
const (
	WayVoice = int(coreapp.Voice)
	WayVideo = int(coreapp.Video)
)

// CallAddress calls an address typed in the app's own field (its call
// buttons), the way way (WayVoice, WayVideo), in ghost mode or not; not an
// address: an error.
func CallAddress(addr string, way int, inGhost bool) error {
	a, err := TheApp()
	if err != nil {
		return err
	}
	return a.CallAddress(addr, coreapp.Way(way), inGhost)
}

// notePush tells the diagnostics how the registration went.
func notePush(err error) {
	appMu.Lock()
	a := theApp
	appMu.Unlock()
	if a != nil {
		a.NotePush(err)
	}
}
