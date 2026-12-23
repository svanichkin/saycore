package api

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/svanichkin/saycore/contacts"
	coreapp "github.com/svanichkin/saycore/core/app"
	"github.com/svanichkin/saycore/core/screen"
)

// freePort is a port nothing listens on here (TCP and UDP).
func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// bob is a card with a device at 201::1 in dir.
func bob(t *testing.T, dir string) {
	t.Helper()
	card := "BEGIN:VCARD\nVERSION:3.0\nUID:BOB\nFN:Bob\nitem1.URL:say:[201::1]\nEND:VCARD\n"
	if err := os.WriteFile(filepath.Join(dir, "bob.vcf"), []byte(card), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestStartApp(t *testing.T) {
	if _, err := StartApp("Mac", nil); err == nil {
		t.Fatal("data unconfigured")
	}
	if _, err := TheApp(); err == nil || func() bool { _, e := LookupName("Bob"); return e == nil }() || CallAddress("[201::1]", WayVoice, false) == nil || Redial("201::1", 7777) == nil {
		t.Fatal("the data's work with none")
	}
	notePush(nil) // none to tell
	dir := configure(t)
	bob(t, dir)
	changed := make(chan struct{}, 64)
	a, err := StartApp("Mac", func() {
		select {
		case changed <- struct{}{}:
		default:
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := StartApp("Mac", nil); b != a {
		t.Fatal("made twice")
	}
	eventually(t, "the book read", func() bool { return a.Store().Snapshot().Ready && len(a.Store().Snapshot().People) == 1 })
	if addr, err := LookupName("Bob"); err != nil || addr != "[201::1]:7777" {
		t.Fatalf("Bob at %q: %v", addr, err)
	}
	if _, err := LookupName("Ann"); err == nil {
		t.Fatal("Ann found")
	}
	if p := PortraitOf("201::1"); p == nil || p.UID != "BOB" || p.Initials == "" {
		t.Fatalf("Bob's picture: %+v", p)
	}
	if CallAddress("not an address", WayVoice, false) == nil {
		t.Fatal("not an address called")
	}
	if NotTaken(nil) {
		t.Fatal("nothing ended untaken")
	}
}

// The data with no folder for the settings, or the app's own folder.
func TestStartAppFolders(t *testing.T) {
	dir := t.TempDir()
	defer func() {
		settingsMu.Lock()
		settings = nil
		settingsMu.Unlock()
		appMu.Lock()
		theApp = nil
		appMu.Unlock()
	}()
	if err := Configure(&Settings{AudioCodec: "opus"}); err != nil {
		t.Fatal(err)
	}
	if _, err := StartApp("Mac", nil); err == nil {
		t.Fatal("data with no folder")
	}
	if err := Configure(&Settings{AudioCodec: "opus", Menu: filepath.Join(dir, "c.json"), ContactsFixed: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := StartApp("Phone", nil); err == nil {
		t.Fatal("a phone's data with no folder of its own")
	}
	if err := Configure(&Settings{AudioCodec: "opus", Menu: filepath.Join(dir, "c.json"), ContactsFixed: true, Contacts: dir}); err != nil {
		t.Fatal(err)
	}
	defer contacts.FixFolder("") // the other tests' folders are their own
	if _, err := StartApp("Phone", nil); err != nil || !contacts.FolderFixed() {
		t.Fatalf("a phone's own folder: %v", err)
	}
	stopApp()
}

// heard counts what a test hears of the calls.
type heard struct {
	ring, over, starting, started, ended chan string
}

func newEvents() *heard {
	mk := func() chan string { return make(chan string, 8) }
	return &heard{mk(), mk(), mk(), mk(), mk()}
}

func (e *heard) Ringing(who, host string, video, peerGhost, ghostFirst bool) { e.ring <- host }
func (e *heard) RingingOver()                                                { e.over <- "" }
func (e *heard) CallStarting(host string)                                    { e.starting <- host }
func (e *heard) CallStarted(host string)                                     { e.started <- host }
func (e *heard) CallEnded(host string)                                       { e.ended <- host }

// Calls taken on a port; one taken twice, or busy, takes none.
func TestListen(t *testing.T) {
	if ListenOn(nil, 1) == nil {
		t.Fatal("calls taken with no node")
	}
	if nameOf("201::1") != "" {
		t.Fatal("a name with no data")
	}
	l := started(t)
	ev := newEvents()
	// A phone's: on Say's port, the app's own views as the screen (none set
	// before).
	screen.Set(nil)
	defer SetScreen(nil)
	if err := Listen(ev); err != nil {
		t.Fatal(err)
	}
	if _, ok := screen.Get().(phone); !ok {
		t.Fatalf("the screen: %T", screen.Get())
	}
	stopCalls()
	l.addr = "" // a node with no address yet: the socket's said
	if err := ListenOn(ev, freePort(t)); err != nil {
		t.Fatal(err)
	}
	stopCalls()
	l.addr = "200::1"
	port := freePort(t)
	if err := ListenOn(ev, port); err != nil {
		t.Fatal(err)
	}
	if takingCalls() == nil {
		t.Fatal("no calls")
	}
	if err := Listen(ev); err != nil { // taking already: the events changed only
		t.Fatal(err)
	}
	stopCalls()

	busy, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	if err := ListenOn(ev, port); !errors.Is(err, ErrCallsOutOnly) {
		t.Fatalf("a port taken: %v", err)
	}
	stopCalls()
	udpBusy, err := net.ListenPacket("udp", "127.0.0.1:0") // a port of ours for sure
	if err != nil {
		t.Fatal(err)
	}
	defer udpBusy.Close()
	if err := ListenOn(ev, udpBusy.LocalAddr().(*net.UDPAddr).Port); err == nil || errors.Is(err, ErrCallsOutOnly) {
		t.Fatalf("the media's port taken: %v", err)
	}
}

// A call that rings: the app hears it and answers; an answer given before
// it came answers it at once.
func TestRing(t *testing.T) {
	ev := newEvents()
	callMu.Lock()
	events = ev
	callMu.Unlock()
	defer func() { callMu.Lock(); events = nil; callMu.Unlock() }()

	var got []bool
	reply := func(yes, ghost bool) { got = append(got, yes, ghost) }
	over := ring("Bob", "201::1", false, false, true, reply)
	if <-ev.ring != "201::1" || PeerHost() != "201::1" {
		t.Fatal("not rung")
	}
	Answer(true, true)
	over()
	<-ev.over
	if len(got) != 2 || !got[0] || !got[1] {
		t.Fatalf("answered %v", got)
	}

	Answer(false, false) // before the call
	got = nil
	ring("Bob", "201::1", false, false, false, reply)()
	if len(got) != 2 || got[0] {
		t.Fatalf("answered early %v", got)
	}

	callMu.Lock()
	events = nil
	callMu.Unlock()
	ring("Bob", "201::1", false, false, false, reply)() // no one to tell
	got = nil
	callMu.Lock()
	answer = reply
	callMu.Unlock()
	HangUp() // declines the ringing
	if len(got) != 2 || got[0] {
		t.Fatalf("hung up %v", got)
	}
	callMu.Lock()
	answer = nil
	callMu.Unlock()
}

// The media's hooks: the call about to begin, begun, over.
func TestCallHooks(t *testing.T) {
	dir := configure(t)
	bob(t, dir)
	a, err := StartApp("Mac", nil)
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "the book read", func() bool { return len(a.Store().Snapshot().People) == 1 })
	ev := newEvents()
	callMu.Lock()
	events = ev
	callMu.Unlock()
	defer func() { callMu.Lock(); events = nil; callMu.Unlock() }()
	callBefore("201::1")
	if <-ev.starting != "201::1" {
		t.Fatal("not starting")
	}
	done := make(chan struct{})
	callStarted("201::1", done)
	<-ev.started
	close(done)
	<-ev.ended
	callMu.Lock()
	events = nil
	callMu.Unlock()
	callBefore("201::1")
	callStarted("201::1", done)
	if nameOf("201::1") != "Bob" {
		t.Fatalf("named %q", nameOf("201::1"))
	}
	if PeerAddr("201::1", 7777) != "201::1" && PeerAddr("201::1", 7777) != "[201::1]" {
		t.Fatal(PeerAddr("201::1", 7777))
	}
}

// Calls made from the data: dialled through the calls taken, a phone woken
// first; the command line's redialled until hung up.
func TestDialling(t *testing.T) {
	l := started(t)
	dir := filepath.Dir(SettingsFile())
	bob(t, dir)
	// Bob's device is a phone the relay wakes: it says so when asked.
	l.dial = func(host string, port int) (net.Conn, error) {
		if port == 7700 {
			return relayAnswering(`{"op":"ok","addrs":["201::1"]}`)(host, port)
		}
		return nil, errors.New("no route")
	}
	a, err := StartApp("Mac", nil)
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "the book read", func() bool { return len(a.Store().Snapshot().People) == 1 })
	eventually(t, "on the network", func() bool { return a.Peers() > 0 })
	dialed := make(chan error, 4)
	a.SetEvents(coreapp.Events{Dialed: func(err error) { dialed <- err }})

	a.CallPerson("BOB", coreapp.Video) // no calls taken: not dialled
	if err := <-dialed; err == nil {
		t.Fatal("dialled with no calls taken")
	}
	if err := ListenOn(newEvents(), freePort(t)); err != nil {
		t.Fatal(err)
	}
	woken := make(chan struct{})
	l.dial = func(host string, port int) (net.Conn, error) {
		if port == 7700 {
			return relayHearing(`{"op":"ok"}`, func(ask string) {
				if strings.Contains(ask, `"wake"`) && strings.Contains(ask, "201::1") {
					close(woken)
				}
			})(host, port)
		}
		return nil, errors.New("no route")
	}
	a.CallPerson("BOB", coreapp.Video)
	<-woken
	HangUp() // a phone is dialled while it wakes: given up
	if err := <-dialed; err == nil {
		t.Fatal("reached no one")
	}
	if js, _ := Dialing(); js != "" {
		t.Fatalf("still dialling: %s", js)
	}
	if err := CallAddress("[201::2]", WayVoice, true); err != nil {
		t.Fatal(err)
	}
	eventually(t, "calling 201::2", func() bool { js, _ := Dialing(); return js != "" })
	HangUp()
	if err := <-dialed; err == nil {
		t.Fatal("reached no one at 201::2")
	}

	if err := Redial("201::1", 7777); err != nil {
		t.Fatal(err)
	}
	eventually(t, "redialling", func() bool { js, _ := Dialing(); return js != "" })
	HangUp()
	if err := <-dialed; err == nil {
		t.Fatal("hung up, no error")
	}

	stopCalls()
	if err := Redial("201::1", 7777); err != nil {
		t.Fatal(err)
	}
	if err := <-dialed; err == nil {
		t.Fatal("redialled with no calls taken")
	}
}

// Online with a node: the relay asked once it is in the network, the people
// in the book never; given up when stopped meanwhile.
func TestAppOnline(t *testing.T) {
	l := started(t)
	a, err := StartApp("Mac", nil)
	if err != nil {
		t.Fatal(err)
	}
	appOnline() // online already
	if a.Store().Snapshot().Self != "200::1" {
		t.Fatal("our address not taken")
	}
	stopApp() // given up while it waits for the network
	appMu.Lock()
	appStop = nil
	appMu.Unlock()
	bob(t, filepath.Dir(SettingsFile()))
	eventually(t, "the book read", func() bool { return len(a.Store().Snapshot().People) == 1 })
	asked := make(chan string, 64)
	l.dial = func(host string, port int) (net.Conn, error) {
		select {
		case asked <- host:
		default:
		}
		return nil, errors.New("not there")
	}
	close(l.ready)
	appOnline() // now in the network: the relay asked
	for range 2 {
		if h := <-asked; h != "200:1::1" {
			t.Fatalf("%s asked, not the relay", h)
		}
	}
	eventually(t, "its peers known", func() bool { return a.Peers() == 1 })
	stopApp()
	eventually(t, "no peers once stopped", func() bool { return a.Peers() == 0 })
}

// The demo: a call made going nowhere.
func TestDemoCall(t *testing.T) {
	dir := configure(t)
	bob(t, dir)
	a, err := StartApp("Mac", nil)
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "the book read", func() bool { return len(a.Store().Snapshot().People) == 1 })
	if err := Demo("200::9"); err != nil {
		t.Fatal(err)
	}
	dialed := make(chan error, 1)
	a.SetEvents(coreapp.Events{Dialed: func(err error) { dialed <- err }})
	a.CallPerson("BOB", coreapp.Voice)
	if err := <-dialed; err != nil {
		t.Fatalf("the demo's call: %v", err)
	}
	mu.Lock()
	keySelf = ""
	mu.Unlock()
}
