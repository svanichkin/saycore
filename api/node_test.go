package api

import (
	"context"
	"errors"
	"log"
	"net"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/svanichkin/saycore/codec"
	"github.com/svanichkin/saycore/core/screen"
	"github.com/svanichkin/saycore/ghost"
	"github.com/svanichkin/saycore/network"
)

// Nothing before Configure, then before Start; the node once started.
func TestStart(t *testing.T) {
	if err := Start(); err == nil {
		t.Fatal("started unconfigured")
	}
	configure(t)
	key := Address()
	if key == "" || Network().Found() {
		t.Fatalf("with no node: address %q (want the key's), network %+v", key, Network())
	}
	if WaitReady(1) == nil || RegisterPush("apns", "x", false) == nil || UnregisterPush() == nil {
		t.Fatal("a node's work with no node")
	}
	if WaitOnline(context.Background(), time.Millisecond) == nil {
		t.Fatal("online with no node")
	}

	was := setupTransport
	defer func() { setupTransport = was }()
	setupTransport = func(network.TransportKind, bool, string) (network.Transport, error) {
		return nil, errors.New("no node")
	}
	if Start() == nil {
		t.Fatal("a node that did not start")
	}
	// The address is told while the node looks for a peer: a screen asks for
	// it as it is drawn.
	looking, found := make(chan struct{}), make(chan struct{})
	setupTransport = func(network.TransportKind, bool, string) (network.Transport, error) {
		close(looking)
		<-found
		return nil, errors.New("no node")
	}
	ended := make(chan error)
	go func() { ended <- Start() }()
	<-looking
	told := make(chan string)
	go func() { told <- Address() }()
	select {
	case a := <-told:
		if a != key {
			t.Errorf("address %q before the node is up, the key's %q", a, key)
		}
	case <-time.After(5 * time.Second):
		t.Error("the address waits for the node to start")
	}
	close(found)
	if <-ended == nil {
		t.Fatal("a node that did not start")
	}
	l := newLoopback()
	setupTransport = func(network.TransportKind, bool, string) (network.Transport, error) { return l, nil }
	if err := Start(); err != nil || Start() != nil { // twice: once
		t.Fatal(err)
	}
	if Address() != "200::1" || !Network().Found() {
		t.Fatalf("address %q, network %+v", Address(), Network())
	}
	if WaitReady(0) == nil || WaitOnline(context.Background(), 0) == nil {
		t.Fatal("ready before the node said so")
	}
	close(l.ready)
	if WaitReady(1) != nil {
		t.Fatal("not ready")
	}
	if _, err := StartApp("Mac", nil); err != nil {
		t.Fatal(err)
	}
	if err := WaitOnline(context.Background(), time.Second); err != nil {
		t.Fatal(err)
	}
	if a, _ := TheApp(); a.Store().Snapshot().Self != "200::1" {
		t.Fatal("this device not on our card")
	}
	Stop()
	if !l.closed || Address() != key {
		t.Fatal("the node not down")
	}
}

// pushNoted waits for the diagnostics to tell the registration as want
// (1 done, -1 failed).
func pushNoted(t *testing.T, want int) {
	t.Helper()
	a, _ := TheApp()
	for end := time.Now().Add(5 * time.Second); func() int { _, p := a.Diag(); return p }() != want; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("the registration not noted as %d", want)
		}
	}
}

// setDial makes the node's dials go to f.
func setDial(l *loopback, f func(string, int) (net.Conn, error)) {
	l.mu.Lock()
	l.dial = f
	l.mu.Unlock()
}

// The relay registers the push token in the background, asked again while it
// does not answer: registered as it comes up.
func TestPush(t *testing.T) {
	l := started(t)
	if _, err := StartApp("Mac", nil); err != nil {
		t.Fatal(err)
	}
	setDial(l, relayAnswering(`{"op":"ok"}`))
	if err := RegisterPush("apns", "token", true); err != nil {
		t.Fatal(err)
	}
	pushNoted(t, 1)
	if err := UnregisterPush(); err != nil {
		t.Fatal(err)
	}
	gap := relayGap
	defer func() { relayGap = gap }()
	relayGap = time.Millisecond
	var tries atomic.Int32
	setDial(l, func(string, int) (net.Conn, error) { tries.Add(1); return nil, errors.New("no route") })
	if err := RegisterPush("fcm", "token", false); err != nil {
		t.Fatal(err)
	}
	pushNoted(t, -1)
	for tries.Load() < 2 {
		time.Sleep(time.Millisecond)
	}
	setDial(l, relayAnswering(`{"op":"ok"}`)) // the relay up: registered, no new start
	pushNoted(t, 1)

	// one going on ends with another asked, or the node down
	setDial(l, func(string, int) (net.Conn, error) { return nil, errors.New("no route") })
	RegisterPush("fcm", "token", false)
	UnregisterPush()
	RegisterPush("fcm", "token", false)
	Stop()
	time.Sleep(20 * time.Millisecond)
}

type lines []string

func (l *lines) Log(s string) { *l = append(*l, s) }

func TestLogger(t *testing.T) {
	var got lines
	SetLogger(&got)
	log.Printf("one\n")
	LogV("not verbose")
	SetLogger(nil)
	defer log.SetFlags(log.LstdFlags)
	if len(got) != 1 || !strings.HasSuffix(got[0], "one") {
		t.Fatalf("logged %q", got)
	}
	log.SetOutput(os.Stderr)
}

func TestSettings(t *testing.T) {
	if SettingsFile() != "" {
		t.Fatal("a file unconfigured")
	}
	p := PhoneSettings("/app", "/files")
	if p.Menu != "/app/config.json" || p.Key != "/app/ygg.json" || !p.ContactsFixed || p.Contacts != "/files" {
		t.Fatalf("%+v", p)
	}
	if Configure(nil) == nil {
		t.Fatal("no settings taken")
	}
	for _, s := range []Settings{
		{AudioCodec: "mp3"},
		{AudioCodec: "opus", VideoCodec: "mpeg"},
		{AudioCodec: "opus", NetSim: "nonsense=1"},
		{AudioCodec: "opus", PushPart: "x", PushKey: "y"},
	} {
		if Configure(&s) == nil {
			t.Errorf("%+v taken", s)
		}
	}
	dir := configure(t)
	if !strings.HasPrefix(SettingsFile(), dir) {
		t.Fatal(SettingsFile())
	}
}

func TestSwitches(t *testing.T) {
	configure(t)
	defer SetNetLAN(true)
	defer SetNetDirect(true)
	SetNetLAN(false)
	SetNetDirect(false)
	if NetLAN() || NetDirect() || NetLANForced() || NetDirectForced() {
		t.Fatal("switches")
	}
	SelfPlain(true)
	SelfPlain(false)
	SelfBare(true)
	SelfBare(false)
	if SelfTaken() {
		t.Fatal("a frame held")
	}
	if _, ok := SelfTake(); ok {
		t.Fatal("a frame with no camera")
	}
	SelfRelease()
	if sq := SelfSquare(8, 4); *sq != (Square{2, 0, 4}) {
		t.Fatalf("%+v", *sq)
	}
	if CallVoice() {
		t.Fatal("a voice call with none")
	}
}

func TestPhotoAndPortrait(t *testing.T) {
	if Photo("u", "t") != nil || PortraitOf("200::2") != nil {
		t.Fatal("a picture with no data")
	}
	if AvatarOf(nil) != nil {
		t.Fatal("no one's picture")
	}
	configure(t)
	if _, err := StartApp("Mac", nil); err != nil {
		t.Fatal(err)
	}
	if Photo("u", "") != nil || Photo("u", "t") != nil || PortraitOf("200::2") != nil {
		t.Fatal("a picture of no one")
	}
}

func TestDemo(t *testing.T) {
	if Demo("200::9", nil) == nil {
		t.Fatal("a demo with no data")
	}
	configure(t)
	if _, err := StartApp("Mac", nil); err != nil {
		t.Fatal(err)
	}
	if err := Demo("200::9", func(string) bool { return true }); err != nil || Address() != "200::9" {
		t.Fatal(err)
	}
	DemoCall(true)
	if !ChatConnected() {
		t.Fatal("no chat in a demo call")
	}
	DemoPeer("200::5")
	DemoRates(1, 2, 3, 4, 40*time.Millisecond)
	if PeerHost() != "200::5" || PeerLatency() != 40*time.Millisecond || PeerLatencyMs() != 40 {
		t.Fatal("the demo's call")
	}
	DemoSending("/tmp/a.txt", 1, 2)
	DemoReceiving("b.txt", 1, 2)
	if len(Messages()) != 2 {
		t.Fatalf("%+v", Messages())
	}
	DemoCall(false)
	mu.Lock()
	keySelf = ""
	mu.Unlock()
}

// eyesAt are eyes found in every frame (a face where a test puts it).
type eyesAt struct{ shown bool }

func (e eyesAt) Frame(data []byte, w, h int, at time.Duration) ([]byte, bool) { return data, e.shown }

func TestGhost(t *testing.T) {
	if err := ghost.Load(t.TempDir() + "/g.json"); err != nil {
		t.Fatal(err)
	}
	if _, ok := GhostVoiceOf("none"); ok {
		t.Fatal("a voice that is not")
	}
	if v, ok := GhostVoiceOf(GhostChosen()); !ok || v.ID != GhostChosen() {
		t.Fatalf("the chosen voice: %+v", v)
	}
	if GhostKnobs() != len(ghost.Knobs) {
		t.Fatal("knobs")
	}
	fr := codec.Frame{Data: make([]byte, 64*64*3), Width: 64, Height: 64}
	if _, err := GhostStill(fr, 16, 8); err == nil {
		t.Fatal("a face in a grey picture")
	}
	was := newEyes
	defer func() { newEyes = was }()
	newEyes = func() eyes { return eyesAt{true} }
	if tf, err := GhostStill(fr, 16, 8); err != nil || tf == nil {
		t.Fatal(err)
	}
	SetGhostColour(func() [3]int { return [3]int{1, 2, 3} })
	SetGhostColour(nil)
}

func TestScreen(t *testing.T) {
	SetScreen(phone{})
	defer SetScreen(nil)
	for range cap(viewChanges) + 2 { // full: the newest kept
		ViewChanged(10, 5)
	}
	for len(viewChanges) > 0 {
		<-viewChanges
	}
	if s := viewSync(); s.Initial == nil || s.Initial.Cols != 88 {
		t.Fatalf("%+v", s.Initial)
	}
	p := phone{}
	if !p.Pixels() || p.Mono() || p.SetLocal(nil) || p.SetRemote(nil) {
		t.Fatal("the phone's screen")
	}
	if _, _, ok := p.SelfSlot(); ok {
		t.Fatal("a self slot")
	}
	p.ClearFrames()
	p.ClearLocal()
	p.Redraw()
	p.Start(context.Background())
	_ = screen.FreezeAfter
}
