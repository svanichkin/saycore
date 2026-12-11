package app

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/svanichkin/saycore/contacts"
	"github.com/svanichkin/saycore/ghost"
	"github.com/svanichkin/saycore/network/relay"
	"github.com/svanichkin/saycore/network/tcp"
)

// fakeWhich puts f in place of the relay for the test.
func fakeWhich(t *testing.T, f func(ctx context.Context, dial relay.DialFunc, self string, addrs []string) ([]string, error)) {
	t.Helper()
	was := which
	which = f
	t.Cleanup(func() { which = was })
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
	if !a.Calling() || !ghost.For("201::1") || !a.PersonGhost("BOB") || a.PersonGhost("ANN") || a.PersonGhost("NONE") {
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

func TestWatchPresence(t *testing.T) {
	was := presenceStartup
	t.Cleanup(func() { presenceStartup = was })
	for _, startup := range []time.Duration{time.Hour, 0} {
		presenceStartup = startup
		a := twoPeople(t)
		waits := make(chan time.Duration, 8)
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			a.WatchPresence(ctx, func(_ string, _ int, wait time.Duration) bool { waits <- wait; return false })
			close(done)
		}()
		want := PresenceTimeout
		if startup > 0 {
			want = presenceStartTimeout
		}
		for round := range 2 {
			for range 2 { // both devices
				if w := <-waits; w != want {
					t.Fatalf("started %v ago: waited %v", startup, w)
				}
			}
			if round == 0 {
				a.askPresenceSoon() // the contacts changed: at once
			}
		}
		cancel()
		<-done
	}
}

func TestPresenceEdges(t *testing.T) {
	a := twoPeople(t)
	a.noteAnswer("209::9", true) // a device gone from the book: forgotten
	a.AskPresence(func(string, int) bool { return true })
	a.mu.Lock()
	_, kept := a.online["209::9"]
	a.mu.Unlock()
	if kept {
		t.Fatal("a device no more in the book kept")
	}
	if a.PersonOffline(nil, "") || a.PersonOnline(nil, "") || a.PersonAsking(nil, "") {
		t.Fatal("no person")
	}
	bob := a.Store().Snapshot().ByUID("BOB")
	if a.PersonOffline(bob, "201::1") || a.PersonOnline(bob, "201::1") {
		t.Fatal("Bob's only device is this one: neither")
	}
}

// The relay asked alongside the round: the phones it wakes are green.
func TestAskPhones(t *testing.T) {
	a := twoPeople(t)
	fakeWhich(t, func(_ context.Context, dial relay.DialFunc, _ string, addrs []string) ([]string, error) {
		dial("relay", 1)
		return []string{"201::1"}, nil
	})
	a.SetRelayDial(func(string, int) (net.Conn, error) { return nil, nil })
	a.AskPresence(func(string, int) bool { return false })
	eventually(t, "Bob a phone", func() bool { return inList(t, a, "BOB").Online })
	eventually(t, "Ann not one", func() bool { return inList(t, a, "ANN").Offline })
	if _, r, _ := a.Diag(); r != 0 {
		t.Fatal("the diagnostics shown before opened")
	}
	a.diag.mu.Lock()
	was := a.diag.relayWas
	a.diag.mu.Unlock()
	if was != 1 {
		t.Fatal("the relay's answer not kept for the diagnostics")
	}
}

// A call: the devices the relay was not asked about are asked now.
func TestToWakeAsks(t *testing.T) {
	devs := []contacts.Device{{Host: "201::1"}, {Host: "201::2"}, {Host: "201::3"}}
	for name, c := range map[string]struct {
		got  []string
		err  error
		want []bool
	}{
		"answered":       {[]string{"201::2"}, nil, []bool{false, true, false}},
		"no answer":      {nil, errors.New("lost"), []bool{false, true, true}},
		"not this build": {nil, relay.ErrUnavailable, []bool{false, false, false}},
	} {
		a := twoPeople(t)
		a.SetRelayDial(noDial)
		a.noteAnswer("201::1", true) // online: not woken
		fakeWhich(t, func(context.Context, relay.DialFunc, string, []string) ([]string, error) { return c.got, c.err })
		if got := a.ToWake(context.Background(), devs); !slices.Equal(got, c.want) {
			t.Errorf("%s: woken %v, want %v", name, got, c.want)
		}
	}
}

func TestDiag(t *testing.T) {
	changed := make(chan struct{}, 16)
	a := New(filepath.Join(t.TempDir(), "c.json"), t.TempDir(), "200::1", "Mac", 7777, func() { changed <- struct{}{} })
	waitDiag := func(net, rel int) {
		t.Helper()
		eventually(t, "the diagnostics", func() bool { n, r, _ := a.Diag(); return n == net && r == rel })
	}
	a.CheckDiag() // no node, no relay
	waitDiag(-1, -1)

	a.NotePush(nil)
	if _, _, p := a.Diag(); p != 1 {
		t.Fatal("registered")
	}
	a.NotePush(errors.New("no"))
	if _, _, p := a.Diag(); p != -1 {
		t.Fatal("not registered")
	}

	// the relay answers while the network's check goes on: the network up
	checks := make(chan chan error, 2)
	a.SetNetCheck(func(ctx context.Context) error { c := make(chan error); checks <- c; return <-c })
	a.SetRelayDial(noDial)
	fakeWhich(t, func(context.Context, relay.DialFunc, string, []string) ([]string, error) { return nil, nil })
	a.noteRelay(false)
	a.CheckDiag()
	if _, r, _ := a.Diag(); r != -1 {
		t.Fatal("what the relay said last not shown at once")
	}
	first := <-checks
	waitDiag(1, 1)
	a.CheckDiag() // opened again: the first check's answer counts no more
	second := <-checks
	first <- errors.New("late")
	second <- nil
	waitDiag(1, 1)
	time.Sleep(10 * time.Millisecond)
	if n, _, _ := a.Diag(); n != 1 {
		t.Fatal("an answer of a check before taken")
	}

	// this build cannot ask the relay
	fakeWhich(t, func(context.Context, relay.DialFunc, string, []string) ([]string, error) {
		return nil, relay.ErrUnavailable
	})
	if err := relayAnswers(context.Background(), noDial, "200::1"); !errors.Is(err, relay.ErrUnavailable) {
		t.Fatalf("unavailable: %v", err)
	}
}
