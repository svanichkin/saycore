package tcp

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/svanichkin/saycore/mediactrl"
)

// A whole call on this machine: a caller and a callee, each with its own
// owner of calls; its media, the sizes asked, a service's message, the
// pixels flag; hung up by the caller.
func TestWholeCall(t *testing.T) {
	var media atomic.Int32
	factory := func(_ string, _ *net.UDPAddr, _ PeerInfo) (MediaSession, error) {
		media.Add(1)
		return &fakeMedia{done: make(chan struct{})}, nil
	}
	peerSizes := make(chan [2]int, 8)
	pixels := make(chan bool, 8)
	SetPixelVideo(true)
	SetOnPeerPixels(func(on bool) { pixels <- on })
	t.Cleanup(func() { SetPixelVideo(false); SetOnPeerPixels(nil) })
	services := make(chan string, 1)
	SetServiceHandler(func(m ServiceMessage) { services <- m.Verb })
	t.Cleanup(func() { SetServiceHandler(nil) })

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	was := calls
	calls = &callOwner{} // the callee's own: both ends in one process
	sizes := make(chan TermSize, 1)
	stopServer := StartSignalServerTCP(ln, func(string) string { return "Friend" }, ringTest, 0,
		&TermSizeSync{Local: sizes, Initial: &TermSize{Cols: 80, Rows: 24}, OnPeer: func(c, r int) { peerSizes <- [2]int{c, r} }}, factory)
	calls = was
	defer stopServer()

	dial := func(string, int) (net.Conn, error) { return net.Dial("tcp", ln.Addr().String()) }
	type res struct {
		stop   func() error
		done   <-chan struct{}
		hungUp func() bool
		err    error
	}
	got := make(chan res, 1)
	rang := make(chan struct{})
	go func() {
		stop, done, hungUp, err := StartSignalClientTCP(context.Background(), "me", "127.0.0.1", 7777,
			&TermSizeSync{Local: make(chan TermSize), Current: func() (TermSize, bool) { return TermSize{Cols: 100, Rows: 30}, true },
				OnPeer: func(c, r int) { peerSizes <- [2]int{c, r} }}, factory, dial, func() { close(rang) })
		got <- res{stop, done, hungUp, err}
	}()
	<-rang
	answerRing(true)
	r := <-got
	if r.err != nil {
		t.Fatal(r.err)
	}
	seen := map[[2]int]bool{}
	for len(seen) < 2 {
		select {
		case s := <-peerSizes:
			seen[s] = true
		case <-time.After(5 * time.Second):
			t.Fatalf("the sizes asked: %v", seen)
		}
	}
	if !seen[[2]int{80, 24}] || !seen[[2]int{100, 30}] {
		t.Fatalf("sizes %v", seen)
	}
	if !<-pixels {
		t.Fatal("the pixels' flag not told")
	}
	sizes <- TermSize{Cols: 90, Rows: 20}
	mediactrl.SetPlaybackEnabled(false) // we play its sound no more: told
	mediactrl.SetPlaybackEnabled(true)
	if err := SendService(NewServiceMessage("PING")); err != nil {
		t.Fatal(err)
	}
	select {
	case v := <-services:
		if v != "PING" {
			t.Fatal(v)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the service's message not handed on")
	}
	for end := time.Now().Add(5 * time.Second); media.Load() < 2; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the media of both not started")
		}
	}
	r.stop()
	select {
	case <-r.done:
	case <-time.After(5 * time.Second):
		t.Fatal("not over")
	}
	if r.hungUp() {
		t.Fatal("we hung up, not the peer")
	}
	if err := SendService(NewServiceMessage("X")); err != ErrNoCall {
		t.Fatalf("a service's message with no call: %v", err)
	}
}

// fakePeer answers a caller's HELLO with replies (one line each, written
// at once), then keeps the line until it closes.
func fakePeer(replies ...string) TCPDialFunc {
	return func(string, int) (net.Conn, error) {
		ours, theirs := net.Pipe()
		go func() {
			br := bufio.NewReader(theirs)
			if _, err := br.ReadString('\n'); err != nil {
				return
			}
			if len(replies) == 0 {
				theirs.Close()
				return
			}
			for _, r := range replies {
				fmt.Fprint(theirs, r)
			}
			br.WriteTo(discard{})
			theirs.Close()
		}()
		return ours, nil
	}
}

type discard struct{}

func (discard) Write(b []byte) (int, error) { return len(b), nil }

func TestClientReplies(t *testing.T) {
	ok := helloLine("OK", "peer")
	old := "OK peer\tproto=1 min=1\n"
	for name, c := range map[string]struct {
		dial TCPDialFunc
		want func(error) bool
	}{
		"no dialer":   {nil, func(e error) bool { return e != nil }},
		"no route":    {func(string, int) (net.Conn, error) { return nil, errors.New("no route") }, func(e error) bool { return e != nil }},
		"busy":        {fakePeer(busyReply + " peer\n"), func(e error) bool { return errors.Is(e, ErrPeerBusy) }},
		"nonsense":    {fakePeer("WHAT\n"), func(e error) bool { return e != nil && strings.Contains(e.Error(), "unexpected") }},
		"older after": {fakePeer(old), func(e error) bool { var i *IncompatibleError; return errors.As(e, &i) }},
		"cut":         {fakePeer(), func(e error) bool { return e != nil && strings.Contains(e.Error(), "handshake") }},
	} {
		_, _, _, err := StartSignalClientTCP(context.Background(), "me", "200::1", 7777, nil, nil, c.dial, nil)
		if !c.want(err) {
			t.Errorf("%s: %v", name, err)
		}
	}

	// in a call already: the new one hung up
	release, _ := calls.acquire("201::9", nil)
	_, _, _, err := StartSignalClientTCP(context.Background(), "me", "200::1", 7777, nil, nil, fakePeer(ok), nil)
	release()
	if !errors.Is(err, ErrInCall) {
		t.Fatalf("in a call: %v", err)
	}

	// it rings and no answer comes in time
	wasRing := ringWait
	ringWait = 50 * time.Millisecond
	t.Cleanup(func() { ringWait = wasRing })
	_, _, _, err = StartSignalClientTCP(context.Background(), "me", "200::1", 7777, nil, nil, fakePeer(ringReply+" peer\n"), nil)
	if !errors.Is(err, ErrNoAnswer) {
		t.Fatalf("unanswered: %v", err)
	}

	// given up while it rings
	ctx, cancel := context.WithCancel(context.Background())
	ringWait = time.Minute
	go func() { time.Sleep(20 * time.Millisecond); cancel() }()
	_, _, _, err = StartSignalClientTCP(ctx, "me", "200::1", 7777, nil, nil, fakePeer(ringReply+" peer\n"), nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("given up: %v", err)
	}
}
