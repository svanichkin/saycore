// Package api is Say's core for the interfaces drawn around it: first the
// phones' apps (mobile), bound with gomobile into a static framework
// for iOS and an .aar for Android: the Go core (the Yggdrasil node, and in steps the calls,
// Babe's video, the voice, the contacts) with an API of plain types; the
// apps around it are native (PushKit and CallKit, FCM and
// ConnectionService), as a phone's calls must be.
//
// Its first step: the node up, its address, and the push token registered
// with the relay, so a call wakes the phone.
//
//	gomobile bind -tags nobignum -target ios ./api
//	gomobile bind -tags nobignum -target android ./api
package api

import (
	"context"
	"errors"
	"github.com/svanichkin/saycore/logs"
	"log"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/svanichkin/saycore/network"
	"github.com/svanichkin/saycore/network/relay"
)

var (
	mu sync.Mutex
	tr network.Transport
	// starting is held by Start and Stop whole, mu only to change tr: the
	// node may look for its first peer long (no internet), and the screens
	// ask for the address meanwhile.
	starting sync.Mutex
)

// relayTimeout bounds a talk with the relay; RegisterPush asks again
// relayGap apart until it takes the token (a node just up may not have its
// way to the relay yet, the relay may be down).
const relayTimeout = 20 * time.Second

var relayGap = 5 * time.Second

// pushGen counts the registrations asked (RegisterPush, UnregisterPush):
// one going on gives up once another is asked.
var pushGen atomic.Int64

// setupTransport brings the node up (network.SetupTransport: on the
// internet's peers); a test's own is on its machine.
var setupTransport = network.SetupTransport

// Start brings the Yggdrasil node up, its key where Configure said (a
// phone's: Configure(PhoneSettings(dir, contactsDir)) first): the address
// is for good. The data made before (StartApp) go online with it.
func Start() error {
	s := configured()
	if s == nil {
		return errors.New("say: not configured (Configure)")
	}
	starting.Lock()
	defer starting.Unlock()
	if _, err := transport(); err == nil {
		return nil // started before
	}
	t, err := setupTransport(network.TransportYggdrasil, s.Verbose, s.Key)
	if err != nil {
		return err
	}
	mu.Lock()
	tr = t
	mu.Unlock()
	log.Printf("[api] core %s", s.Version)
	appOnline()
	return nil
}

// Address is the phone's Yggdrasil address ("" before Configure): the one on
// its card, the one a call wakes. It is the key's: known before the node is
// up, and before it has found a peer.
func Address() string {
	mu.Lock()
	defer mu.Unlock()
	if tr == nil {
		return keySelf
	}
	return tr.LocalAddr()
}

// Net is how far the node is in the network: its Peers up, the Nodes it
// knows of there, itself among them.
type Net struct{ Peers, Nodes int }

// Found reports whether the node is in the network: it has peers, and knows
// of others through them.
func (n *Net) Found() bool { return n.Peers > 0 && n.Nodes > 1 }

// Network is how far the node is in the network now (nothing until Start
// has made the node).
func Network() *Net {
	t, err := transport()
	if err != nil {
		return &Net{}
	}
	peers, nodes := t.Joined()
	return &Net{Peers: peers, Nodes: nodes}
}

// WaitReady waits until the node has found the network (at most seconds).
func WaitReady(seconds int) error {
	t, err := transport()
	if err != nil {
		return err
	}
	return t.WaitReady(context.Background(), time.Duration(seconds)*time.Second)
}

// HasRelay reports whether this build has a relay that wakes phones (an
// official one has its address: Settings.PushRelay): without it none is
// asked, and an app shows none.
func HasRelay() bool { return relay.There() }

// RegisterPush gives the relay the token Apple or Google gave the app
// (platform "apns" or "fcm"; sandbox: APNs' development server, a debug
// build's): a call to this phone's address then wakes it. Call it at each
// start, and when the token changes.
//
// It returns at once (an error: no node yet, or no relay in this build); the relay is asked in the
// background, relayGap apart, until it takes the token, so a relay down at
// the start registers the phone as it comes up. Settings → Diagnostics
// tells how it goes. It ends with the node (Stop) or another registration
// asked; nothing more is asked once registered.
func RegisterPush(platform, token string, sandbox bool) error {
	if _, err := transport(); err != nil {
		return err
	}
	if !relay.There() {
		return relay.ErrUnavailable
	}
	gen, gap := pushGen.Add(1), relayGap
	go func() {
		for {
			t, err := transport()
			if err != nil || pushGen.Load() != gen {
				return // the node down, or another registration asked
			}
			ctx, cancel := context.WithTimeout(context.Background(), relayTimeout)
			err = relay.Register(ctx, t.DialTCP, platform, token, sandbox)
			cancel()
			notePush(err)
			if err == nil {
				log.Printf("[api] registered with the relay")
				return
			}
			time.Sleep(gap)
		}
	}()
	return nil
}

// UnregisterPush: no more pushes to this phone (the user turned them off).
func UnregisterPush() error {
	pushGen.Add(1) // a registration tried in the background: no more
	t, err := transport()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), relayTimeout)
	defer cancel()
	return relay.Unregister(ctx, t.DialTCP)
}

// Stop brings the node down.
func Stop() {
	starting.Lock()
	defer starting.Unlock()
	stopApp()
	stopCalls()
	mu.Lock()
	defer mu.Unlock()
	if tr != nil {
		tr.Close()
		tr = nil
	}
}

func transport() (network.Transport, error) {
	mu.Lock()
	defer mu.Unlock()
	if tr == nil {
		return nil, errors.New("say: not started")
	}
	return tr, nil
}

// Logger takes the core's log, line by line (the app's console).
type Logger interface {
	Log(line string)
}

type logWriter struct{ l Logger }

func (w logWriter) Write(p []byte) (int, error) {
	w.l.Log(strings.TrimRight(string(p), "\n"))
	return len(p), nil
}

// LogV writes a line to Say's log when it is verbose (a screen's own
// news, beside the core's).
func LogV(format string, args ...any) { logs.LogV(format, args...) }

// SetLogger sends the core's log to l (nil: the default, stderr).
func SetLogger(l Logger) {
	if l == nil {
		log.SetOutput(os.Stderr)
		return
	}
	log.SetOutput(logWriter{l})
	log.SetFlags(log.Lmicroseconds)
}
