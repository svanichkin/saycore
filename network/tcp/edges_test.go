package tcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/svanichkin/saycore/codec"
	"github.com/svanichkin/saycore/core/callstate"
	"github.com/svanichkin/saycore/core/chat"
	"github.com/svanichkin/saycore/mediactrl"
)

func TestCallLinks(t *testing.T) {
	t.Cleanup(func() { callLinks.Store(nil) })
	beginCallLinks("a")() // none set
	ended := false
	SetCallLinks(func(string) func() { return func() { ended = true } })
	beginCallLinks("a")()
	if !ended {
		t.Fatal("the call's end not told")
	}
	SetCallLinks(func(string) func() { return nil })
	beginCallLinks("a")()
}

func TestCallOwnerEdges(t *testing.T) {
	HangUp() // no call: nothing
	o := &callOwner{}
	a, b := net.Pipe()
	defer b.Close()
	go io.Copy(io.Discard, b)
	release, ok := o.acquire("201::1", a)
	if !ok {
		t.Fatal("not taken")
	}
	if _, ok := o.acquire("201::2", nil); ok {
		t.Fatal("a second call from elsewhere taken")
	}
	o.hangupActive()
	release()

	// the same host again while its call does not let go: refused in time
	was := callTakeoverWait
	callTakeoverWait = 10 * time.Millisecond
	t.Cleanup(func() { callTakeoverWait = was })
	c, d := net.Pipe()
	defer d.Close()
	release, _ = o.acquire("201::1", c)
	if _, ok := o.acquire("201::1", nil); ok {
		t.Fatal("taken over a call that never let go")
	}
	release()
}

func TestCardEdges(t *testing.T) {
	t.Cleanup(func() { SetCards(nil, nil) })
	a, b := net.Pipe()
	SetCards(func(string) []byte { return nil }, nil)
	sendCard(a, PeerInfo{}) // none
	SetCards(func(string) []byte { return []byte("CARD") }, func(string, []byte) { t.Fatal("a card too big taken") })
	b.Close()
	sendCard(a, PeerInfo{}) // the line broken
	receiveCard("x", make([]byte, maxCard+1))
}

func TestHelloEdges(t *testing.T) {
	SetGhostAlways(true)
	if !CallGhost() {
		t.Fatal("ghost always")
	}
	SetGhostAlways(false)
	kept := map[string]bool{}
	SetGhostMemory(func(h string) bool { return kept[h] }, func(h string, on bool) { kept[h] = on })
	t.Cleanup(func() { SetGhostMemory(nil, nil) })
	keepGhostFor("a", true)
	if !ghostFor("a") {
		t.Fatal("ghost mode not kept")
	}
	if p := parseHello("x\tproto=20 svc=%zz"); p.Service != "" {
		t.Fatal("a broken escape taken")
	}
	notePeer(PeerInfo{Legacy: true})
	ms := chat.Messages()
	if n := ms[len(ms)-1].Note; n == nil || n.Kind != chat.NoteOlderPeer {
		t.Fatal("an older peer not noted")
	}
}

// echo answers pings with pongs on b; quiet: it says nothing.
func echo(b net.Conn, quiet bool) {
	br := bufio.NewReader(b)
	for {
		ty, p, err := readFrame(br)
		if err != nil {
			return
		}
		if ty == framePing && !quiet {
			writeFrame(b, framePong, append(p, 0, 0))
		}
	}
}

func TestKeepalive(t *testing.T) {
	ka := &tcpKeepalive{timeout: time.Millisecond, pending: map[uint64]time.Time{}}
	first := ka.newPing()
	time.Sleep(2 * time.Millisecond)
	ka.newPing() // the first, long unanswered, forgotten
	if len(ka.pending) != 1 {
		t.Fatalf("pending %d", len(ka.pending))
	}
	ka.timeout = time.Minute
	p1, p2 := ka.newPing(), ka.newPing()
	if _, _, ok := ka.acceptPong(append(p2, 0, 0)); !ok || len(ka.pending) != 0 {
		t.Fatal("a later pong: the earlier ping not forgotten")
	}
	if _, _, ok := ka.acceptPong(append(p1, 0, 0)); ok {
		t.Fatal("a pong of a ping forgotten")
	}
	if _, _, ok := ka.acceptPong([]byte{1}); ok || ka.pongPayload([]byte{1}) != nil {
		t.Fatal("a pong of nothing")
	}
	_ = first
	ka.lastPong = time.Now().Add(-time.Hour)
	callstate.NotePeerHeard() // the call's media heard since: not out
	if ka.expired(time.Now()) {
		t.Fatal("expired with the media heard")
	}
	if lossPercent(0.5, time.Time{}) != 0 || lossPercent(0.5, time.Now()) != 50 {
		t.Fatal("loss")
	}

	// as a call has it: pings answered; quick while a file goes; no
	// answer and the line closes; a line broken
	a, b := net.Pipe()
	go echo(b, false)
	go io.Copy(io.Discard, a) // the pongs read, as a call's reader does
	var fast atomic.Bool
	fast.Store(true)
	ka, stop := startTCPKeepalive(context.Background(), a, 400*time.Millisecond, time.Second, true, fast.Load)
	time.Sleep(300 * time.Millisecond)
	fast.Store(false)
	time.Sleep(700 * time.Millisecond)
	stop()
	a.Close()
	b.Close()

	a, b = net.Pipe()
	go echo(b, true)
	_, stop = startTCPKeepalive(context.Background(), a, 0, 0, true, nil) // the defaults: 2 s, 6 s
	stop()
	_, stop = startTCPKeepalive(context.Background(), a, 20*time.Millisecond, 40*time.Millisecond, true, nil)
	if !closedWithin(b, 5*time.Second) {
		t.Fatal("no answer: the line not closed")
	}
	stop()
	b.Close()
	_, stop = startTCPKeepalive(context.Background(), a, 20*time.Millisecond, time.Minute, true, nil) // a broken line
	time.Sleep(300 * time.Millisecond)
	stop()
	_, stop = startTCPKeepalive(context.Background(), a, time.Second, time.Minute, false, nil)
	stop()
}

func TestMediaAside(t *testing.T) {
	a, _ := net.Pipe()
	startMediaAside(a, "x", func() (MediaSession, error) { return nil, errors.New("no speaker") })()
	startMediaAside(a, "x", func() (MediaSession, error) { return nil, nil })()
	if Probe("h", 1, nil, time.Second) {
		t.Fatal("probed with no dialer")
	}
}

func TestAwaitAnswerEdges(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	if yes, _ := awaitAnswer(a, bufio.NewReader(a), nil, "x", "h", false, false); yes {
		t.Fatal("answered with no one to ask")
	}
	go io.Copy(io.Discard, b)
	SetGhostMemory(func(string) bool { return true }, nil)
	t.Cleanup(func() { SetGhostMemory(nil, nil) })
	wasWait, wasGrace := ringWait, ringGrace
	ringWait, ringGrace = 10*time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() { ringWait, ringGrace = wasWait, wasGrace })
	if yes, _ := awaitAnswer(a, bufio.NewReader(a), ringTest, "x", "h", false, false); yes {
		t.Fatal("answered by no one")
	}
}

// The callee's server: an accept that fails, a caller gone before its
// HELLO, a caller while busy, a call answered in ghost mode.
func TestServerEdges(t *testing.T) {
	fl := &flakyListener{conns: make(chan net.Conn, 4), closed: make(chan struct{})}
	stop := StartSignalServerTCP(fl, nil, ringTest, 0, nil, nil)
	defer stop()
	fl.fail.Store(true)
	gone, _ := net.Pipe()
	gone.Close()
	fl.conns <- noAddr{gone}

	// busy: a call there already
	release, _ := calls.acquire("201::9", nil)
	a, b := net.Pipe()
	fl.conns <- a
	fmt.Fprintf(b, "HELLO peer\tproto=%d min=%d\n", ProtocolVersion, MinProtocolVersion)
	line, _ := bufio.NewReader(b).ReadString('\n')
	release()
	if !strings.HasPrefix(line, busyReply) {
		t.Fatalf("busy: %q", line)
	}

	// answered in ghost mode
	a, b = net.Pipe()
	defer b.Close()
	fl.conns <- a
	fmt.Fprintf(b, "HELLO peer\tproto=%d min=%d\n", ProtocolVersion, MinProtocolVersion)
	br := bufio.NewReader(b)
	if l, _ := br.ReadString('\n'); !strings.HasPrefix(l, ringReply) {
		t.Fatal(l)
	}
	for end := time.Now().Add(time.Second); ; time.Sleep(5 * time.Millisecond) {
		testRing.Lock()
		ans := testRing.answer
		testRing.Unlock()
		if ans != nil {
			ans(true, true)
			break
		}
		if time.Now().After(end) {
			t.Fatal("not rung")
		}
	}
	if l, _ := br.ReadString('\n'); !strings.HasPrefix(l, "OK") || !strings.Contains(l, "ghost=1") {
		t.Fatalf("answered %q", l)
	}
	hangup(b)
}

// flakyListener gives the conns sent to it; its first Accept fails while
// fail is set.
type flakyListener struct {
	conns  chan net.Conn
	fail   atomic.Bool
	closed chan struct{}
}

func (l *flakyListener) Accept() (net.Conn, error) {
	if l.fail.CompareAndSwap(true, false) {
		return nil, errors.New("too many files")
	}
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}
func (l *flakyListener) Close() error   { close(l.closed); return nil }
func (l *flakyListener) Addr() net.Addr { return &net.TCPAddr{} }

type noAddr struct{ net.Conn }

func (noAddr) RemoteAddr() net.Addr { return nil }

func TestServiceEdges(t *testing.T) {
	deliverService([]byte{}) // not a message
	e := &RefusedError{Service: "phone", Code: 486, Reason: "busy"}
	if !strings.Contains(e.Error(), "486") || !errors.Is(e, ErrDeclined) {
		t.Fatal(e)
	}
	var buf bytes.Buffer
	a, b := net.Pipe()
	go func() { io.Copy(&buf, b) }()
	if err := WriteFrame(a, FrameService, []byte("x")); err != nil {
		t.Fatal(err)
	}
	a.Close()
	if _, _, err := ReadFrame(bufio.NewReader(strings.NewReader("\x10\x00\x01x"))); err != nil {
		t.Fatal(err)
	}
	logService(PeerInfo{Service: "phone"})
}

func TestTermSizeEdges(t *testing.T) {
	var told [][2]int
	tss := &TermSizeSync{OnPeer: func(c, r int) { told = append(told, [2]int{c, r}) }}
	(*TermSizeSync)(nil).notifyPeer(1, 1)
	tss.notifyPeer(-1, 2)
	tss.notifyPeer(0, 2)
	if len(told) != 0 {
		t.Fatal(told)
	}
	p, ok := encodeTermSizeFrame(70000, 70000)
	if c, r, _ := decodeTermSizeFrame(p); !ok || c != 0xFFFF || r != 0xFFFF {
		t.Fatal(c, r)
	}
	if _, _, ok := decodeTermSizeFrame([]byte{1}); ok {
		t.Fatal("a size of nothing")
	}
	if _, _, ok := decodeTermSizeFrame([]byte("XXXX\x00\x01\x00\x01")); ok {
		t.Fatal("a size without the magic")
	}
	if len(codec.PayloadMagic) != 4 {
		t.Skip("the magic's length changed")
	}
	startTermSizeSender(context.Background(), nil, nil, nil, nil)()

	// a size not known yet: nothing asked; then the line broken
	a, b := net.Pipe()
	sizes := make(chan TermSize)
	ctx, cancel := context.WithCancel(context.Background())
	stop := startTermSizeSender(ctx, a, sizes, nil, func() (TermSize, bool) { return TermSize{}, false })
	b.Close()
	sizes <- TermSize{Cols: 10, Rows: 5}
	cancel()
	stop()
	ended, endNow := context.WithCancel(context.Background())
	endNow() // the call over before the sender looks: it ends by the context alone
	stop = startTermSizeSender(ended, a, make(chan TermSize), nil, nil)
	time.Sleep(50 * time.Millisecond)
	stop()
	sizes2 := make(chan TermSize)
	close(sizes2)
	stop = startTermSizeSender(context.Background(), a, sizes2, nil, nil)
	time.Sleep(20 * time.Millisecond) // it sees the sizes end
	stop()
}

// writeZero writes nothing and says no error.
type writeZero struct{ net.Conn }

func (writeZero) Write([]byte) (int, error) { return 0, nil }

func TestFramesEdges(t *testing.T) {
	var fc *framedConn
	if fc.WriteFrame(1, nil) == nil {
		t.Fatal("written to no connection")
	}
	if writeFrame(nil, 1, make([]byte, 0x10000)) == nil {
		t.Fatal("a frame too large written")
	}
	if writeFrame(writeZero{}, 1, nil) != io.ErrShortWrite {
		t.Fatal("a write of nothing")
	}
	if _, _, err := readFrame(bufio.NewReader(strings.NewReader("\x01\x00\x05ab"))); err == nil {
		t.Fatal("a frame cut short read")
	}
	if hangup(nil) != nil {
		t.Fatal("hung up no line")
	}

	// the control stream: a message, pings and pongs with and without a
	// keepalive; a pong that cannot go
	a, b := net.Pipe()
	ka := &tcpKeepalive{timeout: time.Minute, pending: map[uint64]time.Time{}}
	done := make(chan struct{})
	go func() {
		serveControlFrames(bufio.NewReader(b), controlSession{conn: b, keepalive: ka, pacer: newAdaptiveFilePacer(), incoming: new(*incomingFile)})
		close(done)
	}()
	br := bufio.NewReader(a)
	writeFrame(a, frameChat, []byte("over the stream"))
	writeFrame(a, framePing, make([]byte, pingPayloadLen))
	if ty, _, err := readFrame(br); err != nil || ty != framePong {
		t.Fatal(ty, err)
	}
	ping := ka.newPing()
	writeFrame(a, framePong, append(ping, 0, 0))
	writeFrame(a, framePing, make([]byte, pingPayloadLen))
	a.Close() // the pong cannot go
	<-done

	a, b = net.Pipe()
	go serveControlFrames(bufio.NewReader(b), controlSession{conn: b})
	writeFrame(a, framePing, make([]byte, pingPayloadLen))
	writeFrame(a, framePong, make([]byte, pongPayloadLen))
	a.Close()

	// the video's control messages: given up, or the line broken
	stop := startVideoCtl(context.Background(), a)
	callstate.SendVideoCtl([]byte{1}) // the line broken: told
	time.Sleep(20 * time.Millisecond)
	stop()
	ctx, cancel := context.WithCancel(context.Background())
	stop = startVideoCtl(ctx, a)
	cancel()
	time.Sleep(20 * time.Millisecond) // it sees the call end
	stop()

	// the sound played or not: told over a broken line
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	mediactrl.SetPlaybackEnabled(false)
	stopHear := startHearSender(ctx, a)
	mediactrl.SetPlaybackEnabled(true)
	stopHear()
}

func TestPacerEdges(t *testing.T) {
	var p *adaptiveFilePacer
	if p.active() {
		t.Fatal("no pacer, active")
	}
	p.observeAt(time.Millisecond, 0, time.Now())
	q := newAdaptiveFilePacer()
	q.observe(0, 0)
	q.observe(time.Millisecond, 0) // no file going: only measured
	q.beginFile()
	q.observeAt(time.Second, 0.5, time.Now()) // severe: a pause
	q.waitAfterChunk(1)
	q.endFile()
}

func TestClientBadMediaAddress(t *testing.T) {
	stop, done, _, err := StartSignalClientTCP(context.Background(), "me", "200::1", 70000, nil,
		func(string, *net.UDPAddr, PeerInfo) (MediaSession, error) {
			t.Error("media to no address")
			return nil, nil
		},
		fakePeer(helloLine("OK", "peer")), nil)
	if err != nil {
		t.Fatal(err)
	}
	stop()
	<-done
	_ = binary.BigEndian
}
