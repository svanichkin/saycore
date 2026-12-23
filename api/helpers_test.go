package api

import (
	"context"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/svanichkin/keyvault/cosign"
	"github.com/svanichkin/saycore/network"
)

// loopback is a node for the tests: every address is this machine's
// (127.0.0.1), what dial says aside (the relay's, a test's own).
type loopback struct {
	addr  string
	ready chan struct{}
	dial  func(host string, port int) (net.Conn, error)

	mu     sync.Mutex
	closed bool
}

func newLoopback() *loopback { return &loopback{addr: "200::1", ready: make(chan struct{})} }

func (l *loopback) Kind() network.TransportKind { return network.TransportYggdrasil }
func (l *loopback) LocalAddr() string           { return l.addr }
func (l *loopback) WaitReady(ctx context.Context, d time.Duration) error {
	select {
	case <-l.ready:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return errors.New("not ready")
	}
}
func (l *loopback) ListenTCP(port int) (net.Listener, error) {
	return net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
}
func (l *loopback) ListenUDP(port int) (net.PacketConn, error) {
	return net.ListenPacket("udp", fmt.Sprintf("127.0.0.1:%d", port))
}
func (l *loopback) DialTCP(host string, port int) (net.Conn, error) {
	l.mu.Lock()
	dial := l.dial // a test changes it while a registration goes on in the background
	l.mu.Unlock()
	if dial != nil {
		return dial(host, port)
	}
	return net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
}
func (l *loopback) Joined() (int, int)               { return 1, 2 }
func (l *loopback) IsLocalPeer(string) bool          { return false }
func (l *loopback) IsDirectPeer(string) bool         { return false }
func (l *loopback) StartDirect(string) (stop func()) { return func() {} }
func (l *loopback) Close() error {
	l.mu.Lock()
	l.closed = true
	l.mu.Unlock()
	return nil
}

// configure configures the core for the test, its files in a folder of
// its own; undone after it.
func configure(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := Configure(&Settings{AudioCodec: "opus", VideoCodec: "smooth", Version: "test",
		Menu: filepath.Join(dir, "c.json"), Key: filepath.Join(dir, "k.json"), Contacts: dir, Port: DefaultPort}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		Stop()
		settingsMu.Lock()
		settings = nil
		settingsMu.Unlock()
		appMu.Lock()
		theApp = nil
		appMu.Unlock()
	})
	return dir
}

// started is configure, then the node up (the loopback's).
func started(t *testing.T) *loopback {
	t.Helper()
	dir := configure(t)
	_ = dir
	l := newLoopback()
	was := setupTransport
	setupTransport = func(network.TransportKind, bool, string) (network.Transport, error) { return l, nil }
	t.Cleanup(func() { setupTransport = was })
	if err := Start(); err != nil {
		t.Fatal(err)
	}
	return l
}

// relayAnswering is a dial to a relay that answers reply to what it is
// asked.
func relayAnswering(reply string) func(string, int) (net.Conn, error) {
	return relayHearing(reply, nil)
}

// relayHearing is relayAnswering, told of each ask (nil: not).
func relayHearing(reply string, heard func(ask string)) func(string, int) (net.Conn, error) {
	return func(string, int) (net.Conn, error) {
		ours, its := net.Pipe()
		go func() {
			x := cosign.NewConn(its)
			defer x.Close()
			if b, err := x.ReadControl(context.Background()); err == nil {
				if heard != nil {
					heard(string(b))
				}
				_ = x.WriteControl([]byte(reply))
			}
		}()
		return ours, nil
	}
}

// eventually waits for cond.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); !cond(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("never: %s", what)
		}
	}
}
