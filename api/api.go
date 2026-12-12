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
)

// relayTimeout bounds a talk with the relay; RegisterPush tries again,
// relayGap apart, for registerFor (a node just up may not have its way to
// the relay yet), then on in the background until the relay takes it.
const relayTimeout = 20 * time.Second

var (
	relayGap    = 5 * time.Second
	registerFor = 2 * time.Minute
)

// pushGen counts the registrations asked (RegisterPush, UnregisterPush):
// one tried in the background gives up once another is asked.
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
	mu.Lock()
	if tr != nil {
		mu.Unlock()
		return nil
	}
	t, err := setupTransport(network.TransportYggdrasil, s.Verbose, s.Key)
	if err != nil {
		mu.Unlock()
		return err
	}
	tr = t
	mu.Unlock()
	log.Printf("[api] core %s", s.Version)
	appOnline()
	return nil
}

// Address is the phone's Yggdrasil address ("" before Start): the one on
// its card, the one a call wakes.
func Address() string {
	mu.Lock()
	defer mu.Unlock()
	if tr == nil {
		return demoSelf
	}
	return tr.LocalAddr()
}

// Net is how far the node is in the network: its Peers up, the Nodes it
// knows of there, itself among them.
type Net struct{ Peers, Nodes int }

// Found reports whether the node is in the network: it has peers, and knows
// of others through them.
func (n *Net) Found() bool { return n.Peers > 0 && n.Nodes > 1 }

// Network is how far the node is in the network now (nothing before Start;
// while Start connects, it waits for it: not for a screen's own thread).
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

// RegisterPush gives the relay the token Apple or Google gave the app
// (platform "apns" or "fcm"; sandbox: APNs' development server, a debug
// build's): a call to this phone's address then wakes it. Call it at each
// start, and when the token changes.
//
// A relay that does not take it within registerFor (down, or no way to it
// yet) is asked on, relayGap apart, in the background: the phone is
// registered as the relay comes up, with no new start. It ends with the
// node (Stop) or another registration asked.
func RegisterPush(platform, token string, sandbox bool) error {
	t, err := transport()
	if err != nil {
		return err
	}
	gen, gap := pushGen.Add(1), relayGap
	try := func(t network.Transport) error {
		ctx, cancel := context.WithTimeout(context.Background(), relayTimeout)
		defer cancel()
		return relay.Register(ctx, t.DialTCP, platform, token, sandbox)
	}
	end := time.Now().Add(registerFor)
	err = try(t)
	for err != nil && !time.Now().Add(gap).After(end) {
		time.Sleep(gap)
		err = try(t)
	}
	notePush(err) // Settings → Diagnostics
	if err != nil {
		go func() {
			for {
				time.Sleep(gap)
				t, err := transport()
				if err != nil || pushGen.Load() != gen {
					return // the node down, or another registration asked
				}
				if try(t) == nil {
					notePush(nil)
					log.Printf("[api] registered with the relay")
					return
				}
			}
		}()
	}
	return err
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
