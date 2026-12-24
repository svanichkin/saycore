// Package app is Say's data as an app works with it, no interface in it:
// the address book (contacts.Store reads and writes it), how Say is
// connected, the relay too
// (diag.go), the calls made to the book's devices (calls.go). What changes
// is told (New's changed); what an app shows of it, and how, is the app's.
package app

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/svanichkin/saycore/contacts"
	"github.com/svanichkin/saycore/ghost"
	"github.com/svanichkin/saycore/network/relay"
)

// App is the address book and the calls made to it.
type App struct {
	store   *contacts.Store
	changed func() // told after every change an app may show

	mu      sync.Mutex
	dial    func(ctx context.Context, ds []contacts.Device) error // calls devices at once (a person's); returns when the call is over
	calling context.CancelFunc
	events  Events

	// relayDial dials the relay over Yggdrasil (nil: the node not up yet).
	relayDial relay.DialFunc
	// How Say is connected (diag.go): the node's peers (-1: not told yet),
	// the relay (1 answers, -1 not, 0 not known), when it was asked and the
	// checks begun (only the last one's answer counts), a phone's registration
	// with it (0 none here, a computer, 1 done, -1 not).
	peers      int
	relay      int
	relayAt    time.Time
	relayCheck int
	push       int

	ghosts     sync.Mutex      // the ghost modes being moved on to the cards
	ghostMoved map[string]bool // those tried this run (once each)
}

// New opens the address book the settings at configPath name (contactsDir,
// if set, as its folder from now on), ghost mode's voices beside them; self
// is our address ("": not yet), kind this device's label as Say puts it on
// our card (in the app's words: "Телефон"), port the one Say listens on.
// changed is called after every change an app may show.
func New(configPath, contactsDir, self, kind string, port int, changed func()) *App {
	if changed == nil {
		changed = func() {}
	}
	a := &App{peers: -1, changed: changed}
	if err := ghost.Load(strings.TrimSuffix(configPath, filepath.Ext(configPath)) + "-ghost.json"); err != nil {
		log.Printf("[ghost] the voices: %v", err)
	}
	made := make(chan struct{}) // a.store is there
	a.store = contacts.NewStore(contacts.SettingsPath(configPath), ExpandHome(contactsDir), kind, port, func() {
		<-made
		a.ghostsToCards()
		a.changed()
	})
	close(made)
	if self != "" {
		a.store.SetSelf(self)
	}
	a.listenCalls()
	return a
}

// ExpandHome is p with a leading ~/ as the user's home folder.
func ExpandHome(p string) string {
	if strings.HasPrefix(p, "~/") {
		if h, err := os.UserHomeDir(); err == nil {
			return filepath.Join(h, p[2:])
		}
	}
	return p
}

// Store is the address book.
func (a *App) Store() *contacts.Store { return a.store }

// SetSelf is our address, once the node has it: it goes on our card.
func (a *App) SetSelf(addr string) { a.store.SetSelf(addr) }

// NameOf is a caller's name in the address book ("": not there).
func (a *App) NameOf(host string) string { return a.store.NameOf(host) }

// Noted records a call with host: its person comes up first next time.
func (a *App) Noted(host string) { a.store.Noted(host) }

// Changed tells the app that something it may show changed.
func (a *App) Changed() { a.changed() }

// PersonAt is whoever has a device at host: their name, the device's
// label, their card ("", "", nil: not in the address book).
func (a *App) PersonAt(host string) (name, label string, p *contacts.Person) {
	name, p, label = a.store.PersonOf(host)
	return name, label, p
}

// TakeCard takes the card host gave in a call among the pending ones (or
// as the one it updates).
func (a *App) TakeCard(host string, card []byte) { a.store.Received(host, card) }

// Lookup is the address of a person (by name) for `say <name>`.
func (a *App) Lookup(name string) (contacts.Device, bool) { return a.store.Lookup(name) }
