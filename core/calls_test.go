package core

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/svanichkin/keyvault/cosign"
	"github.com/svanichkin/saycore/contacts"
	"github.com/svanichkin/saycore/core/callstate"
	"github.com/svanichkin/saycore/network"
	"github.com/svanichkin/saycore/network/tcp"
	"github.com/svanichkin/saycore/network/udp"
)

// lo is a node for the tests: every address is this machine's.
type lo struct {
	local, direct atomic.Bool
	noUDP, noTCP  bool
	dial          func(host string, port int) (net.Conn, error)
	directs       atomic.Int32 // direct links asked and not stopped
}

func (l *lo) Kind() network.TransportKind                    { return network.TransportYggdrasil }
func (l *lo) LocalAddr() string                              { return "200::1" }
func (l *lo) WaitReady(context.Context, time.Duration) error { return nil }
func (l *lo) ListenTCP(port int) (net.Listener, error) {
	if l.noTCP {
		return nil, errors.New("taken")
	}
	return net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
}
func (l *lo) ListenUDP(port int) (net.PacketConn, error) {
	if l.noUDP {
		return nil, errors.New("taken")
	}
	return net.ListenPacket("udp", fmt.Sprintf("127.0.0.1:%d", port))
}
func (l *lo) DialTCP(host string, port int) (net.Conn, error) {
	if l.dial != nil {
		return l.dial(host, port)
	}
	return net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
}
func (l *lo) Joined() (int, int)       { return 1, 2 }
func (l *lo) IsLocalPeer(string) bool  { return l.local.Load() }
func (l *lo) IsDirectPeer(string) bool { return l.direct.Load() }
func (l *lo) Close() error             { return nil }
func (l *lo) StartDirect(string) (stop func()) {
	l.directs.Add(1)
	return func() { l.directs.Add(-1) }
}

// session is a call's media for the tests.
type session struct {
	done chan struct{}
	once sync.Once
}

func newSession() *session { return &session{done: make(chan struct{})} }
func (s *session) Stop() error {
	s.once.Do(func() { close(s.done) })
	return nil
}
func (s *session) Done() <-chan struct{} { return s.done }

// fakeMedia puts f in place of the call's media for the test.
func fakeMedia(t *testing.T, f func() (udp.Session, error)) {
	t.Helper()
	was, wasEvery := startSession, pathEvery
	startSession = func(net.PacketConn, *net.UDPAddr, string, int, bool) (udp.Session, error) { return f() }
	pathEvery = time.Millisecond
	t.Cleanup(func() { startSession, pathEvery = was, wasEvery })
}

// quick makes the waits between tries short for the test.
func quick(t *testing.T) {
	t.Helper()
	a, b, c, d, e := wakeFor, wakeGap, retryStep, redialFirst, redialMost
	wakeFor, wakeGap, retryStep, redialFirst, redialMost = 50*time.Millisecond, 2*time.Millisecond, 3*time.Millisecond, time.Millisecond, 2*time.Millisecond
	t.Cleanup(func() { wakeFor, wakeGap, retryStep, redialFirst, redialMost = a, b, c, d, e })
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func TestNewCalls(t *testing.T) {
	if _, err := NewCalls(&lo{noUDP: true}, 0, nil, MediaHooks{}); err == nil {
		t.Fatal("no media port, and calls")
	}
	c, err := NewCalls(&lo{noTCP: true}, 0, nil, MediaHooks{})
	if err != nil {
		t.Fatal(err)
	}
	if c.LocalAddr() == nil {
		t.Fatal("no media port's address")
	}
	if err := c.Serve(0, nil, nil); err == nil {
		t.Fatal("calls taken with no port")
	}
	c.Close()
}

// A call's media: told before and once begun; the way it goes shown until
// it ends.
func TestCallMedia(t *testing.T) {
	sess := newSession()
	var fail atomic.Bool
	fakeMedia(t, func() (udp.Session, error) {
		if fail.Load() {
			return nil, errors.New("no speaker")
		}
		return sess, nil
	})
	l := &lo{}
	var before, started atomic.Int32
	c, err := NewCalls(l, 0, nil, MediaHooks{
		Before:  func(string) { before.Add(1) },
		Started: func(string, <-chan struct{}) { started.Add(1) },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	fail.Store(true)
	if _, err := c.media("201::1", nil, tcp.PeerInfo{}); err == nil {
		t.Fatal("media with no speaker")
	}
	fail.Store(false)
	l.local.Store(true)
	ms, err := c.media("201::1", nil, tcp.PeerInfo{})
	if err != nil || before.Load() != 2 || started.Load() != 1 {
		t.Fatalf("hooks %d %d: %v", before.Load(), started.Load(), err)
	}
	waitPath := func(want string) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); callstate.PeerPathSnapshot() != want; time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("the way %q, want %q", callstate.PeerPathSnapshot(), want)
			}
		}
	}
	waitPath(callstate.PathMesh)
	l.direct.Store(true)
	waitPath(callstate.PathDirect)
	ms.Stop()
	waitPath("")

	// no hooks
	c2, err := NewCalls(l, 0, nil, MediaHooks{})
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()
	sess = newSession()
	l.local.Store(false)
	if ms, err = c2.media("201::1", nil, tcp.PeerInfo{}); err != nil {
		t.Fatal(err)
	}
	ms.Stop()
}

// A call over the network, taken by Serve and made by Dial.
func TestServeAndDial(t *testing.T) {
	fakeMedia(t, func() (udp.Session, error) { return newSession(), nil })
	port := freePort(t)
	l := &lo{}
	callee, err := NewCalls(l, 0, nil, MediaHooks{})
	if err != nil {
		t.Fatal(err)
	}
	ring := func(_, _ string, _, _, _ bool, answer func(yes, ghost bool)) func() {
		answer(true, false)
		return func() {}
	}
	if err := callee.Serve(port, func(string) string { return "Bob" }, ring); err != nil {
		t.Fatal(err)
	}
	defer callee.Close()
	caller, err := NewCalls(l, 0, nil, MediaHooks{})
	if err != nil {
		t.Fatal(err)
	}
	defer caller.Close()
	ctx, cancel := context.WithCancel(context.Background())
	connected := make(chan struct{})
	var once sync.Once
	errc := make(chan error, 1)
	go func() {
		errc <- caller.Dial(ctx, contacts.Device{Host: "127.0.0.1", Port: port}, false, func(e DialEvent) {
			if e.Step == DialConnected {
				once.Do(func() { close(connected) })
			}
		})
	}()
	select {
	case <-connected:
	case err := <-errc:
		t.Fatalf("not connected: %v", err)
	}
	cancel()
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
}

// try is one dial's outcome, as a fake signal gives it.
type try struct {
	err    error
	hungUp bool
	hold   bool // waits for ctx's end, then comes up all the same
}

// tries makes the dials give these outcomes in turn (the last one again).
func tries(t *testing.T, ts ...try) *atomic.Int32 {
	t.Helper()
	old := signal
	t.Cleanup(func() { signal = old })
	var n atomic.Int32
	stopped := &atomic.Int32{}
	signal = func(_ *Calls, ctx context.Context, _ string, _ int, ringing func()) (func() error, <-chan struct{}, func() bool, error) {
		k := min(int(n.Add(1))-1, len(ts)-1)
		o := ts[k]
		ringing()
		if o.hold {
			<-ctx.Done()
		}
		if o.err != nil {
			return nil, nil, nil, o.err
		}
		done := make(chan struct{})
		close(done) // over at once
		return func() error { stopped.Add(1); return nil }, done, func() bool { return o.hungUp }, nil
	}
	return &n
}

func steps(ev *[]DialStep, mu *sync.Mutex) func(DialEvent) {
	return func(e DialEvent) {
		mu.Lock()
		*ev = append(*ev, e.Step)
		mu.Unlock()
	}
}

func TestDialTries(t *testing.T) {
	quick(t)
	var c Calls
	var mu sync.Mutex
	var got []DialStep
	ev := steps(&got, &mu)
	d := contacts.Device{Host: "201::1", Port: 7777}
	failure := errors.New("no route")

	// three tries, then why
	n := tries(t, try{err: failure})
	if err := c.Dial(context.Background(), d, false, ev); err != failure || n.Load() != 3 {
		t.Fatalf("%v after %d tries", err, n.Load())
	}
	if got[len(got)-1] != DialFailed {
		t.Fatalf("heard %v", got)
	}

	// a phone waking: tried until wakeFor
	n = tries(t, try{err: failure})
	if err := c.Dial(context.Background(), d, true, ev); err != failure || n.Load() < 4 {
		t.Fatalf("woken: %v after %d tries", err, n.Load())
	}

	// the versions: at once, and said
	got = nil
	n = tries(t, try{err: &tcp.IncompatibleError{}})
	if err := c.Dial(context.Background(), d, false, ev); err == nil || n.Load() != 1 || got[len(got)-1] != DialIncompatible {
		t.Fatalf("incompatible: %v %d %v", err, n.Load(), got)
	}

	// declined: at once, nothing said
	got = nil
	tries(t, try{err: tcp.ErrDeclined})
	if err := c.Dial(context.Background(), d, false, ev); !errors.Is(err, tcp.ErrDeclined) || got[len(got)-1] == DialFailed {
		t.Fatalf("declined: %v %v", err, got)
	}

	// given up between tries
	retryStep = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	tries(t, try{err: failure})
	go func() { time.Sleep(10 * time.Millisecond); cancel() }()
	if err := c.Dial(ctx, d, false, ev); !errors.Is(err, context.Canceled) {
		t.Fatalf("given up: %v", err)
	}

	// given up while dialling: one that comes up afterwards is hung up
	ctx, cancel = context.WithCancel(context.Background())
	tries(t, try{hold: true})
	go func() { time.Sleep(10 * time.Millisecond); cancel() }()
	if err := c.Dial(ctx, d, false, ev); !errors.Is(err, context.Canceled) {
		t.Fatalf("given up while dialling: %v", err)
	}
}

func TestDialAllEdges(t *testing.T) {
	var c Calls
	if err := c.DialAll(context.Background(), nil, nil, nil, func(DialEvent) {}); err == nil {
		t.Fatal("no device called")
	}
	tries(t, try{})
	connected := false
	if err := c.DialAll(context.Background(), []contacts.Device{{Host: "201::1"}}, []bool{false}, nil, func(e DialEvent) {
		connected = connected || e.Step == DialConnected
	}); err != nil || !connected {
		t.Fatalf("one device: %v", err)
	}
	// given up: why is ours
	ctx, cancel := context.WithCancel(context.Background())
	tries(t, try{hold: true, err: errors.New("x")})
	go func() { time.Sleep(10 * time.Millisecond); cancel() }()
	if err := c.DialAll(ctx, []contacts.Device{{Host: "201::1"}, {Host: "201::2"}}, []bool{false, false}, nil, func(DialEvent) {}); !errors.Is(err, context.Canceled) {
		t.Fatalf("given up: %v", err)
	}
	// another came up all the same: hung up
	results := make(chan dialOutcome, 2)
	var late atomic.Bool
	results <- dialOutcome{1, dialResult{stop: func() error { late.Store(true); return nil }}, nil}
	results <- dialOutcome{2, dialResult{}, errors.New("given up")}
	hangUpLate(results, 2)
	if !late.Load() {
		t.Fatal("the late one not hung up")
	}

	// the worst of the reasons
	other := errors.New("other")
	inc := &tcp.IncompatibleError{}
	for _, c := range []struct {
		errs []error
		want error
	}{
		{[]error{other, tcp.ErrNoAnswer, tcp.ErrPeerBusy}, tcp.ErrPeerBusy},
		{[]error{other, tcp.ErrNoAnswer}, tcp.ErrNoAnswer},
		{[]error{other, inc}, inc},
		{[]error{other, errors.New("last")}, nil},
	} {
		got := worst(c.errs)
		if c.want == nil {
			c.want = c.errs[len(c.errs)-1]
		}
		if got != c.want {
			t.Errorf("worst of %v: %v", c.errs, got)
		}
	}
}

func TestRedial(t *testing.T) {
	quick(t)
	var c Calls
	var mu sync.Mutex
	var got []DialStep
	ev := steps(&got, &mu)
	busy, failure := tcp.ErrPeerBusy, errors.New("no route")

	// lost, busy, failed, then answered and hung up there
	tries(t, try{}, try{err: busy}, try{err: failure}, try{hungUp: true})
	if err := c.Redial(context.Background(), "201::1", 7777, ev); err != nil {
		t.Fatal(err)
	}
	want := []DialStep{DialCalling, DialRingingThere, DialConnected, DialLost, DialCalling, DialRingingThere, DialBusy,
		DialCalling, DialRingingThere, DialFailed, DialCalling, DialRingingThere, DialConnected}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("heard %v\nwant  %v", got, want)
	}

	for name, o := range map[string]try{"incompatible": {err: &tcp.IncompatibleError{}}, "declined": {err: tcp.ErrDeclined}} {
		tries(t, o)
		if err := c.Redial(context.Background(), "201::1", 7777, ev); err == nil {
			t.Errorf("%s: redialled", name)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := c.Redial(ctx, "201::1", 7777, ev); !errors.Is(err, context.Canceled) {
		t.Fatalf("over before: %v", err)
	}

	// given up while dialling, while waiting to redial, during the call
	redialFirst = time.Hour
	for _, o := range []try{{hold: true, err: failure}, {err: failure}} {
		ctx, cancel = context.WithCancel(context.Background())
		tries(t, o)
		go func() { time.Sleep(10 * time.Millisecond); cancel() }()
		if err := c.Redial(ctx, "201::1", 7777, ev); !errors.Is(err, context.Canceled) {
			t.Fatalf("given up: %v", err)
		}
	}
	old := signal
	signal = func(_ *Calls, _ context.Context, _ string, _ int, _ func()) (func() error, <-chan struct{}, func() bool, error) {
		return func() error { return nil }, make(chan struct{}), func() bool { return false }, nil
	}
	defer func() { signal = old }()
	ctx, cancel = context.WithCancel(context.Background())
	go func() { time.Sleep(10 * time.Millisecond); cancel() }()
	if err := c.Redial(ctx, "201::1", 7777, ev); !errors.Is(err, context.Canceled) {
		t.Fatalf("hung up by us: %v", err)
	}
}

func TestSignalDefault(t *testing.T) {
	c, err := NewCalls(&lo{dial: func(string, int) (net.Conn, error) { return nil, errors.New("no route") }}, 0, nil, MediaHooks{})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, _, _, err := signal(c, context.Background(), "201::1", 7777, func() {}); err == nil {
		t.Fatal("dialled no route")
	}
}

// relayAnswering is a dial to a relay that answers reply.
func relayAnswering(reply string) func(string, int) (net.Conn, error) {
	return func(string, int) (net.Conn, error) {
		ours, its := net.Pipe()
		go func() {
			x := cosign.NewConn(its)
			defer x.Close()
			if _, err := x.ReadControl(context.Background()); err == nil {
				_ = x.WriteControl([]byte(reply))
			}
		}()
		return ours, nil
	}
}

func TestWake(t *testing.T) {
	l := &lo{dial: relayAnswering(`{"op":"ok"}`)}
	c, err := NewCalls(l, 0, nil, MediaHooks{})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.Wake(context.Background(), "200::1", "201::1")

	old := wakeRetry
	wakeRetry = time.Millisecond
	defer func() { wakeRetry = old }()
	asked := 0
	after := func(lost int, then func(string, int) (net.Conn, error)) func(string, int) (net.Conn, error) {
		asked = 0
		return func(h string, p int) (net.Conn, error) {
			if asked++; asked <= lost {
				return nil, errors.New("no route")
			}
			return then(h, p)
		}
	}
	l.dial = after(2, relayAnswering(`{"op":"ok"}`))
	if c.Wake(context.Background(), "200::1", "201::1"); asked != 3 {
		t.Errorf("not reached twice: asked %d times, want 3", asked)
	}
	l.dial = after(0, relayAnswering(`{"op":"error","error":"push failed"}`))
	if c.Wake(context.Background(), "200::1", "201::1"); asked != 1 {
		t.Errorf("refused: asked %d times, want once", asked)
	}
	ctx, cancel := context.WithCancel(context.Background())
	l.dial = func(string, int) (net.Conn, error) { cancel(); return nil, errors.New("no route") }
	c.Wake(ctx, "200::1", "201::1") // the call given up: no more tries
}

func TestPeerAddr(t *testing.T) {
	for in, want := range map[[2]any]string{
		{"", 7777}:         "<address>",
		{" [201::1] ", 0}:  "201::1",
		{"201::1", 7777}:   "201::1",
		{"201::1", 8000}:   "[201::1]:8000",
		{"10.0.0.1", 8000}: "10.0.0.1:8000",
	} {
		if got := PeerAddr(in[0].(string), in[1].(int)); got != want {
			t.Errorf("%v: %q, want %q", in, got, want)
		}
	}
}

// keepPrefs keeps the switches as they were for after the test.
func keepPrefs(t *testing.T) {
	t.Helper()
	netPrefs.Lock()
	path, lan, direct, fl, fp := netPrefs.path, netPrefs.LAN, netPrefs.Direct, netPrefs.forcedLAN, netPrefs.forcedP2P
	netPrefs.Unlock()
	t.Cleanup(func() {
		netPrefs.Lock()
		netPrefs.path, netPrefs.LAN, netPrefs.Direct, netPrefs.forcedLAN, netPrefs.forcedP2P = path, lan, direct, fl, fp
		netPrefs.Unlock()
		applyCallLinks()
	})
}

func TestPrefs(t *testing.T) {
	keepPrefs(t)
	if PrefsPath("") != "" || PrefsPath("/a/config.json") != "/a/config-net.json" {
		t.Fatal("the switches' file")
	}
	path := filepath.Join(t.TempDir(), "c-net.json")
	LoadPrefs(path, false, true) // none kept: both on; P2P off by the command line
	if !LAN() || Direct() {
		t.Fatal("as loaded")
	}
	if lan, direct := Forced(); lan || !direct {
		t.Fatal("forced")
	}
	var told atomic.Int32
	OnPrefs(func() { told.Add(1) })
	SetLAN(false)
	SetDirect(false)
	if told.Load() != 2 {
		t.Fatal("the turns not told")
	}
	LoadPrefs(path, false, false)
	if LAN() || Direct() {
		t.Fatal("not kept")
	}
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	LoadPrefs(path, false, false)
	if !LAN() || !Direct() {
		t.Fatal("a broken file: not both on")
	}
	LoadPrefs(t.TempDir(), false, false) // a folder: not written
	SetLAN(true)
	LoadPrefs("", false, false) // no file: nothing written
	SetDirect(true)
}

// Ghost mode in a call: the caller's direct link asked, dropped as ghost
// mode turns on, asked again as it turns off; gone with the call.
func TestCallGhost(t *testing.T) {
	keepPrefs(t)
	LoadPrefs("", false, false)
	t.Cleanup(func() { tcp.SetCallGhost(false) })
	l := &lo{}
	s := StartCallGhost(newSession(), l, "201::1", true, false)
	if l.directs.Load() != 1 {
		t.Fatal("no direct link asked")
	}
	ToggleCallGhost()
	if l.directs.Load() != 0 {
		t.Fatal("ghost mode: the direct link kept")
	}
	ToggleCallGhost()
	if l.directs.Load() != 1 {
		t.Fatal("ghost mode off: no direct link")
	}
	s.Stop()
	if l.directs.Load() != 0 {
		t.Fatal("the call over: the direct link kept")
	}
	ToggleCallGhost() // no call: nothing
	ToggleCallGhost()
	tcp.SetCallGhost(true)
	s = StartCallGhost(newSession(), l, "201::1", true, false) // in ghost mode from the start
	if l.directs.Load() != 0 {
		t.Fatal("ghost mode: a direct link asked")
	}
	s.Stop()
}

// Two calls' links at once: the first's end keeps them for the second.
func TestCallLinksTwice(t *testing.T) {
	keepPrefs(t)
	LoadPrefs("", false, false)
	end1 := beginCallLinks("201::1")
	end2 := beginCallLinks("201::2")
	end1()
	if lan, p2p := callLinksState(); !lan || !p2p {
		t.Fatal("a call still on: the links off")
	}
	end2()
	if lan, p2p := callLinksState(); lan || p2p {
		t.Fatal("no call: the links on")
	}
}
