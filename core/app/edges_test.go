package app

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/svanichkin/saycore/contacts"
	"github.com/svanichkin/saycore/ghost"
	"github.com/svanichkin/saycore/network/relay"
	"github.com/svanichkin/saycore/network/tcp"
)

// fakePing puts f in place of the relay for the test.
func fakePing(t *testing.T, f func(ctx context.Context, dial relay.DialFunc) error) {
	t.Helper()
	was := ping
	ping = f
	t.Cleanup(func() { ping = was })
}

func noDial(string, int) (net.Conn, error) { return nil, errors.New("no route") }

func TestAppBook(t *testing.T) {
	dir := t.TempDir()
	conf := filepath.Join(t.TempDir(), "c.json")
	if err := os.Mkdir(filepath.Join(filepath.Dir(conf), "c-ghost.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeCard(t, filepath.Join(dir, "bob.vcf"), "BEGIN:VCARD\nVERSION:3.0\nUID:BOB\nFN:Bob\nitem1.URL:say:[201::1]\nEND:VCARD\n")
	var changed atomic.Int32
	a := New(conf, dir, "", "Mac", 7777, func() { changed.Add(1) }) // the voices not read: told, and on
	a.SetSelf("200::1")
	if a.Store().Snapshot().Self != "200::1" {
		t.Fatal("our address not taken")
	}
	if a.NameOf("201::1") != "Bob" || a.NameOf("209::9") != "" {
		t.Fatal("names by address")
	}
	if name, _, p := a.PersonAt("201::1"); name != "Bob" || p == nil || p.UID != "BOB" {
		t.Fatalf("the person at Bob's: %q %v", name, p)
	}
	if d, ok := a.Lookup("Bob"); !ok || d.Host != "201::1" {
		t.Fatalf("Bob looked up: %+v %v", d, ok)
	}
	a.Noted("201::1")
	n := changed.Load()
	a.Changed()
	if changed.Load() <= n {
		t.Fatal("a change not told")
	}

	t.Setenv("HOME", "/home/x")
	if ExpandHome("~/b") != filepath.Join("/home/x", "b") || ExpandHome("/a") != "/a" {
		t.Fatal("the home folder")
	}
	t.Setenv("HOME", "")
	if ExpandHome("~/b") != "~/b" {
		t.Fatal("no home folder: the path not kept")
	}
}

func TestCalls(t *testing.T) {
	a := twoPeople(t)
	t.Cleanup(func() { ghost.SetFor("201::1", false) })
	wasStays := reasonStays
	reasonStays = 0
	t.Cleanup(func() { reasonStays = wasStays })

	if a.LastWay("201::1") != Video {
		t.Fatal("the first call is not a video one")
	}
	a.Call(contacts.Device{Host: "201::1", Port: 7777}, Voice) // the node not up: nothing dialled
	if a.Calling() || a.LastWay("201::1") != Voice {
		t.Fatal("a voice call not kept, or dialled with no node")
	}
	a.CallPerson("ANN", Video) // nor so
	if a.Calling() {
		t.Fatal("a person dialled with no node")
	}
	a.Stepped()    // no events: nothing
	a.CancelDial() // nothing dialled: nothing

	type dialled struct {
		ds           []contacts.Device
		ghost, voice bool
	}
	got := make(chan dialled, 1)
	end := make(chan error, 1)
	a.SetDial(func(ctx context.Context, ds []contacts.Device) error {
		got <- dialled{ds, tcp.CallGhost(), tcp.CallVoice()}
		select {
		case err := <-end:
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	steps, ended, dialledEnd := make(chan struct{}, 4), make(chan error, 4), make(chan error, 4)
	var cancelled context.CancelFunc
	a.SetEvents(Events{
		Dialing: func(c context.CancelFunc) { cancelled = c },
		Step:    func() { steps <- struct{}{} },
		Ended:   func(err error) { ended <- err },
		Dialed:  func(err error) { dialledEnd <- err },
	})

	if err := a.CallAddress("nonsense", Video, false); err == nil {
		t.Fatal("not an address called")
	}
	if err := a.CallAddress(" [201::1]:7777 ", Video, true); err != nil {
		t.Fatal(err)
	}
	d := <-got
	if len(d.ds) != 1 || d.ds[0].Host != "201::1" || !d.ghost || d.voice || cancelled == nil {
		t.Fatalf("dialled %+v", d)
	}
	if !a.Calling() || !a.Ghost("201::1") || !a.PersonGhost("BOB") || a.PersonGhost("ANN") || a.PersonGhost("NONE") {
		t.Fatal("the call on, in ghost mode for Bob")
	}
	a.CallPerson("ANN", Voice) // a call on: not another
	select {
	case d := <-got:
		t.Fatalf("a second call dialled: %+v", d)
	default:
	}
	a.Stepped()
	<-steps
	a.CancelDial()
	if err := <-ended; !errors.Is(err, context.Canceled) || !errors.Is(<-dialledEnd, context.Canceled) {
		t.Fatalf("given up: %v", err)
	}
	if tcp.CallGhost() || tcp.CallVoice() {
		t.Fatal("the next HELLO still in ghost mode")
	}

	end <- errors.New("refused") // a reason
	a.CallPerson("ANN", Voice)
	if d := <-got; len(d.ds) != 1 || d.ds[0].Host != "201::2" || d.ghost || !d.voice {
		t.Fatalf("Ann dialled %+v", d)
	}
	if err := <-dialledEnd; err == nil || err.Error() != "refused" {
		t.Fatalf("the reason %v", err)
	}
	if a.Calling() || a.LastWay("201::2") != Voice {
		t.Fatal("after Ann's call")
	}
	a.CallPerson("NONE", Video)
	if a.Callable("NONE") != nil || a.Calling() {
		t.Fatal("no such person called")
	}
}

// The relay is asked at once, and as its answer grows old; a build with no
// relay asks none.
func TestWatchRelay(t *testing.T) {
	asked := make(chan struct{}, 8)
	fakePing(t, func(context.Context, relay.DialFunc) error { asked <- struct{}{}; return nil })
	a := twoPeople(t)
	a.SetPeers(1)
	a.SetRelayDial(noDial)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { a.WatchRelay(ctx); close(done) }()
	<-asked
	eventually(t, "the relay there", func() bool { r, _ := a.Diag(); return r == 1 })
	cancel()
	<-done

	a.checkRelaySoon() // answered just now
	a.mu.Lock()
	was := a.relayCheck
	a.relayAt = time.Now().Add(-relayAgain)
	a.mu.Unlock()
	if was != 1 {
		t.Fatal("the relay asked again at once")
	}
	a.checkRelaySoon()
	<-asked

	t.Setenv("SAY_RELAY", "")
	b := twoPeople(t)
	b.SetPeers(1)
	b.CheckDiag()
	if r, _ := b.Diag(); r != 0 {
		t.Fatal("a relay from nothing")
	}
}

// A call goes to every device of a person but this one, whether it is there
// or not; off the network to none.
func TestCanCall(t *testing.T) {
	a := twoPeople(t)
	bob := []contacts.Device{{Host: "201::1", Port: 7777}}
	for _, c := range []struct {
		peers int
		can   bool
	}{{0, false}, {1, true}, {0, false}} {
		a.SetPeers(c.peers)
		if a.CanCall("201::1") != c.can || a.CanCall("209::9") != c.can || (len(a.Callable("BOB")) == len(bob)) != c.can {
			t.Fatalf("%d peers: Bob called %v", c.peers, a.CanCall("201::1"))
		}
	}
	a.SetPeers(1)
	a.SetSelf("201::1")
	if a.CanCall("201::1") || len(a.Callable("BOB")) != 0 {
		t.Fatal("this device called")
	}
}

func TestDiag(t *testing.T) {
	a := New(filepath.Join(t.TempDir(), "c.json"), t.TempDir(), "200::1", "Mac", 7777, nil)
	waitRelay := func(want int) {
		t.Helper()
		eventually(t, "the relay", func() bool { r, _ := a.Diag(); return r == want })
	}
	a.SetPeers(1)
	a.CheckDiag() // reached through no node
	waitRelay(-1)

	a.NotePush(nil)
	if _, p := a.Diag(); p != 1 {
		t.Fatal("registered")
	}
	a.NotePush(errors.New("no"))
	if _, p := a.Diag(); p != -1 {
		t.Fatal("not registered")
	}

	// Asked again: what it said last stands until it answers; only the
	// last check counts.
	asked := make(chan chan error, 2)
	a.SetRelayDial(noDial)
	fakePing(t, func(context.Context, relay.DialFunc) error {
		c := make(chan error)
		asked <- c
		return <-c
	})
	a.CheckDiag()
	if r, _ := a.Diag(); r != -1 {
		t.Fatal("what the relay said last not shown at once")
	}
	first := <-asked
	a.CheckDiag()
	second := <-asked
	first <- nil
	time.Sleep(10 * time.Millisecond)
	if r, _ := a.Diag(); r != -1 {
		t.Fatal("an answer of a check before taken")
	}
	second <- relay.Refused("too often") // an answer too
	waitRelay(1)

	// The network lost: the relay with it, an answer asked before too.
	a.CheckDiag()
	third := <-asked
	a.SetPeers(0)
	if r, _ := a.Diag(); r != -1 || a.Peers() != 0 {
		t.Fatal("the relay answering with no network")
	}
	a.CheckDiag() // nothing to ask through
	third <- nil
	a.noteRelay(true)
	time.Sleep(10 * time.Millisecond)
	a.SetPeers(2)
	if r, _ := a.Diag(); r != 0 || a.Peers() != 2 {
		t.Fatal("back on the network: the relay not known yet")
	}

	// this build cannot ask the relay
	fakePing(t, func(context.Context, relay.DialFunc) error { return relay.ErrUnavailable })
	if err := relayAnswers(context.Background(), noDial); !errors.Is(err, relay.ErrUnavailable) {
		t.Fatalf("unavailable: %v", err)
	}
}
