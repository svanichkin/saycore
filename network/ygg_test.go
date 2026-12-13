package network

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	ygg "github.com/svanichkin/ygg"
	ycfg "github.com/yggdrasil-network/yggdrasil-go/src/config"
	"github.com/yggdrasil-network/yggdrasil-go/src/core"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
)

func TestPrettyAddr(t *testing.T) {
	for _, c := range []struct {
		host string
		port int
		want string
	}{
		{"200::1", DefaultListenPort, "[200::1]"},
		{"200::1", 7001, "[200::1]:7001"},
		{"[200::1]", 7001, "[200::1]:7001"},
		{"10.0.0.1", 7777, "10.0.0.1:7777"},
	} {
		if got := PrettyAddr(c.host, c.port); got != c.want {
			t.Errorf("PrettyAddr(%q, %d) = %q, want %q", c.host, c.port, got, c.want)
		}
	}
}

func TestTransportKind(t *testing.T) {
	if TransportYggdrasil.String() != "ygg" {
		t.Fatal(TransportYggdrasil.String())
	}
	if _, err := SetupTransport("tcp", false, ""); err == nil {
		t.Fatal("a transport that is gone was set up")
	}
}

// quiet is a core's logger that says nothing.
type quiet struct{}

func (quiet) Printf(string, ...any) {}
func (quiet) Println(...any)        {}
func (quiet) Infof(string, ...any)  {}
func (quiet) Infoln(...any)         {}
func (quiet) Warnf(string, ...any)  {}
func (quiet) Warnln(...any)         {}
func (quiet) Errorf(string, ...any) {}
func (quiet) Errorln(...any)        {}
func (quiet) Debugf(string, ...any) {}
func (quiet) Debugln(...any)        {}
func (quiet) Traceln(...any)        {}

// localNode is a Yggdrasil node with a netstack and no peers on the
// internet (the test's own: ygg.New would go to the public ones).
func localNode(t *testing.T) *ygg.Node {
	t.Helper()
	cfg := ycfg.GenerateConfig()
	if err := cfg.GenerateSelfSignedCertificate(); err != nil {
		t.Fatal(err)
	}
	c, err := core.New(cfg.Certificate, quiet{})
	if err != nil {
		t.Fatal(err)
	}
	n := &ygg.Node{Core: c, Config: cfg}
	if _, err := n.StartNetstack(); err != nil {
		t.Fatal(err)
	}
	return n
}

// localPair is two transports over nodes peered with each other over
// localhost, made as SetupTransport makes them (newNode the test's).
func localPair(t *testing.T) (server, client *yggTransport) {
	t.Helper()
	sn, cn := localNode(t), localNode(t)
	ln, err := sn.Core.Listen(&url.URL{Scheme: "tcp", Host: "127.0.0.1:0"}, "")
	if err != nil {
		t.Skipf("no TCP listener here: %v", err)
	}
	u, _ := url.Parse("tcp://" + ln.Addr().String())
	if err := cn.Core.AddPeer(u, ""); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := cn.WaitConnected(ctx, 20*time.Millisecond); err != nil {
		t.Fatalf("peering: %v", err)
	}
	nodes := []*ygg.Node{sn, cn}
	was := newNode
	newNode = func(string) (*ygg.Node, error) { n := nodes[0]; nodes = nodes[1:]; return n, nil }
	defer func() { newNode = was }()
	s, err := SetupTransport(TransportYggdrasil, false, "")
	if err != nil {
		t.Fatal(err)
	}
	c, err := SetupTransport("", false, "")
	if err != nil {
		t.Fatal(err)
	}
	server, client = s.(*yggTransport), c.(*yggTransport)
	t.Cleanup(func() { _ = server.Close(); _ = client.Close() })
	return server, client
}

// The key's address is known with no node: the one the node has, the same
// each time; a key not there yet is made for both.
func TestKeyAddress(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key.json")
	first, err := KeyAddress(path)
	if err != nil || !strings.HasPrefix(first, "2") {
		t.Fatalf("address %q, %v", first, err)
	}
	if again, err := KeyAddress(path); again != first || err != nil {
		t.Fatalf("another address: %q, %q, %v", first, again, err)
	}
	app, err := ygg.LoadOrInitAppConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := ygg.PrepareYggConfig(app)
	if err != nil {
		t.Fatal(err)
	}
	n, err := ygg.StartAndConnect(cfg, nil, nil)
	if n == nil {
		t.Skipf("no node here: %v", err)
	}
	defer n.Close()
	if a := n.Core.Address().String(); a != first {
		t.Fatalf("the node's address %q, its key's %q", a, first)
	}
	bad := filepath.Join(t.TempDir(), "bad.json")
	os.WriteFile(bad, []byte("{"), 0o600)
	if _, err := KeyAddress(bad); err == nil {
		t.Fatal("no error of a file that is no settings")
	}
}

func TestSetupTransportFails(t *testing.T) {
	was := newNode
	defer func() { newNode = was }()
	newNode = func(string) (*ygg.Node, error) { return nil, errors.New("no node") }
	if _, err := SetupTransport(TransportYggdrasil, true, ""); err == nil {
		t.Fatal("no error")
	}
}

func TestYggTransport(t *testing.T) {
	if testing.Short() {
		t.Skip("starts real Yggdrasil cores")
	}
	server, client := localPair(t)
	if server.Kind() != TransportYggdrasil || server.LocalAddr() != server.node.Core.Address().String() {
		t.Fatalf("kind %s, address %s", server.Kind(), server.LocalAddr())
	}

	// Ready once the node says it is in the network: before, a timeout or
	// the context's end.
	if err := client.WaitReady(context.Background(), 10*time.Millisecond); err == nil {
		t.Fatal("ready before the node said so")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := client.WaitReady(ctx, time.Minute); !errors.Is(err, context.Canceled) {
		t.Fatalf("a context ended: %v", err)
	}
	client.connected(false)
	client.connected(true)
	client.connected(true) // once
	if err := client.WaitReady(context.Background(), time.Second); err != nil {
		t.Fatal(err)
	}

	// TCP between the two, over their netstacks.
	ln, err := server.ListenTCP(7000)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_, _ = io.Copy(c, c)
	}()
	c, err := client.DialTCP(server.LocalAddr(), 7000)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Write([]byte("say")); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 3)
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.ReadFull(c, got); err != nil || string(got) != "say" {
		t.Fatalf("echo %q: %v", got, err)
	}

	// UDP: a socket, and the watchers started with it once.
	pc, err := server.ListenUDP(7001)
	if err != nil {
		t.Fatal(err)
	}
	pc.Close()
	if pc, err := server.ListenUDP(7002); err != nil {
		t.Fatal(err)
	} else {
		pc.Close()
	}

	// The peers: the server is the client's, over loopback.
	if peers, nodes := client.Joined(); peers != 1 || nodes < 1 {
		t.Fatalf("joined: %d peers, %d nodes", peers, nodes)
	}
	if !client.IsDirectPeer(server.LocalAddr()) || !client.IsLocalPeer("["+server.LocalAddr()+"]") {
		t.Fatal("the server is not the client's direct local peer")
	}
	for _, host := range []string{"not an address", "200::1"} {
		if client.IsDirectPeer(host) {
			t.Fatalf("%s a peer", host)
		}
	}
	client.StartDirect(server.LocalAddr())() // off: a no-op

	// A peer not up is no one's direct peer.
	u, _ := url.Parse("tcp://127.0.0.1:1")
	if err := client.node.Core.AddPeer(u, ""); err != nil {
		t.Fatal(err)
	}
	if client.IsDirectPeer("200::1") {
		t.Fatal("a peer not up")
	}
	if err := client.Close(); err != nil || client.Close() != nil { // twice: the watchers stopped once
		t.Fatal("closing")
	}
}

func TestYggTransportWithoutANode(t *testing.T) {
	var none *yggTransport
	if none.Close() != nil {
		t.Fatal("closing none")
	}
	bare := &yggTransport{node: &ygg.Node{}}
	if peers, nodes := (&yggTransport{}).Joined(); peers != 0 || nodes != 0 {
		t.Fatal("a node without a core joined")
	}
	if (&yggTransport{}).IsDirectPeer("200::1") {
		t.Fatal("a peer without a node")
	}
	if _, err := bare.ListenUDP(7000); err == nil {
		t.Fatal("UDP without a netstack")
	}
}

func TestLinks(t *testing.T) {
	SetLinks(false, false)
	AllowDirect("200::1")() // let, then undone
	was := setLAN
	defer func() { setLAN = was }()
	setLAN = func(bool, string) error { return errors.New("no multicast") }
	if out := logged(t, func() { SetLinks(true, false) }); !strings.Contains(out, "local network: no multicast") {
		t.Fatalf("logged %q", out)
	}
}

// logged is what f logs.
func logged(t *testing.T, f func()) string {
	t.Helper()
	var buf bytes.Buffer
	var mu sync.Mutex
	log.SetOutput(writerFunc(func(p []byte) (int, error) { mu.Lock(); defer mu.Unlock(); return buf.Write(p) }))
	defer log.SetOutput(os.Stderr)
	f()
	mu.Lock()
	defer mu.Unlock()
	return buf.String()
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

func TestNetstackDrops(t *testing.T) {
	st := stack.New(stack.Options{})
	out := logged(t, func() {
		ticks, stop, done := make(chan time.Time), make(chan struct{}), make(chan struct{})
		go func() { logNetstackDrops(st, ticks, stop); close(done) }()
		ticks <- time.Now() // nothing dropped: nothing said
		st.Stats().UDP.ReceiveBufferErrors.Increment()
		ticks <- time.Now() // a drop: said at once
		for range 8 {
			ticks <- time.Now() // the tenth: the summary
		}
		close(stop)
		<-done
	})
	if !strings.Contains(out, "rx buffer full 1") || !strings.Contains(out, "10 s:") || strings.Count(out, "drops in 1 s") != 1 {
		t.Fatalf("logged:\n%s", out)
	}
	logNetstackDrops(nil, nil, nil) // no netstack: nothing to watch
}

func TestWatchPeers(t *testing.T) {
	key := func(b byte) []byte { return bytes.Repeat([]byte{b}, 32) }
	steps := [][]core.PeerInfo{
		{{URI: "tls://a", Up: true, Root: key(1), Latency: time.Millisecond}},
		{{URI: "tls://a", Up: false, LastError: errors.New("reset")}},
		{{URI: "tls://a", Up: true, Root: key(1)}},
		{{URI: "tls://a", Up: true, Root: key(2), LastError: errors.New("slow")}},
		{{URI: "tls://a", Up: true, Root: key(2), LastError: errors.New("slow")}, {URI: "tls://b", Root: []byte{1}}},
		{},
	}
	next := make(chan []core.PeerInfo, len(steps)) // a tick's peers: the next step's
	for _, s := range steps {
		next <- s
	}
	peers := func() []core.PeerInfo { return <-next }
	retried := 0
	out := logged(t, func() {
		ticks, stop, done := make(chan time.Time), make(chan struct{}), make(chan struct{})
		go func() { watchPeers(peers, func() { retried++ }, ticks, stop); close(done) }()
		now := time.Now()
		for i := range steps {
			if i == 2 {
				now = now.Add(time.Minute) // the system slept
			}
			now = now.Add(peersEvery)
			ticks <- now
		}
		close(stop)
		<-done
	})
	for _, want := range []string{
		"+tls://a up=true 1ms",
		"tls://a up true→false 0s (reset)",
		"tls://a up false→true",
		"tls://a root 01010101→02020202",
		"+tls://b up=false",
		"-tls://a (slow)",
		"-tls://b",
		"[clock]",
		"peers 0 up of 0",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	if retried != 1 {
		t.Fatalf("the peers called again %d times after the sleep", retried)
	}
	if short([]byte{1}) != "-" {
		t.Fatal("a short key")
	}
}

func TestEvery(t *testing.T) {
	stop := make(chan struct{})
	ticks := every(time.Millisecond, stop)
	<-ticks
	close(stop)
	stopped := make(chan struct{})
	ticks = every(time.Millisecond, stopped)
	time.Sleep(5 * time.Millisecond) // a tick waits to be taken: stop ends it
	close(stopped)
	time.Sleep(5 * time.Millisecond)
}
