package gate

import (
	"errors"
	"fmt"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/svanichkin/saycore/network/datagram"
	"github.com/svanichkin/saycore/network/tcp"
)

// failing is a Network whose sockets fail as told.
type failing struct {
	loopback
	udp, tcp           error
	acceptErr, readErr error // once, then as the socket is
}

func (f *failing) ListenUDP(p int) (net.PacketConn, error) {
	if f.udp != nil {
		return nil, f.udp
	}
	pc, err := f.loopback.ListenUDP(p)
	if err != nil || f.readErr == nil {
		return pc, err
	}
	return &onceErrPC{PacketConn: pc, err: f.readErr}, nil
}

func (f *failing) ListenTCP(p int) (net.Listener, error) {
	if f.tcp != nil {
		return nil, f.tcp
	}
	ln, err := f.loopback.ListenTCP(p)
	if err != nil || f.acceptErr == nil {
		return ln, err
	}
	return &onceErrLn{Listener: ln, err: f.acceptErr}, nil
}

type onceErrLn struct {
	net.Listener
	err  error
	done atomic.Bool
}

func (l *onceErrLn) Accept() (net.Conn, error) {
	if !l.done.Swap(true) {
		return nil, l.err
	}
	return l.Listener.Accept()
}

type onceErrPC struct {
	net.PacketConn
	err  error
	done atomic.Bool
}

func (p *onceErrPC) ReadFrom(b []byte) (int, net.Addr, error) {
	if !p.done.Swap(true) {
		return 0, nil, p.err
	}
	return p.PacketConn.ReadFrom(b)
}

func TestListenFails(t *testing.T) {
	if _, err := Listen(Config{}); err == nil {
		t.Fatal("no network taken")
	}
	if _, err := Listen(Config{Network: &loopback{}}); err == nil {
		t.Fatal("no service taken")
	}
	if _, err := Listen(Config{Network: &failing{udp: errors.New("busy")}, Service: "phone"}); err == nil {
		t.Fatal("no UDP taken")
	}
	if _, err := Listen(Config{Network: &failing{tcp: errors.New("busy")}, Service: "phone"}); err == nil {
		t.Fatal("no TCP taken")
	}
	s, err := Listen(Config{Network: &failing{acceptErr: errors.New("one"), readErr: errors.New("one")}, Service: "phone"})
	if err != nil {
		t.Fatal(err)
	}
	if s.cfg.Name != "phone" || s.cfg.App != "gate" {
		t.Fatalf("the defaults: %+v", s.cfg)
	}
	// An accept and a read that fail once: logged, and on (not stopped).
	for end := time.Now().Add(3 * time.Second); !s.ln.(*onceErrLn).done.Load() || !s.pc.(*onceErrPC).done.Load(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the failures not met")
		}
	}
	time.Sleep(20 * time.Millisecond)
	s.Close()
}

type addr string

func (a addr) Network() string { return "x" }
func (a addr) String() string  { return string(a) }

func TestHost(t *testing.T) {
	for a, want := range map[net.Addr]string{
		nil:                       "",
		addr("[201::1%en0]:7777"): "201::1",
		addr("201::1"):            "201::1",
		addr("name:1"):            "name",
	} {
		if got := host(a); got != want {
			t.Errorf("%v: %q", a, got)
		}
	}
}

// Lines that are no call: nothing said, another word, a hello without a
// codec (the service's own taken).
func TestNotCalls(t *testing.T) {
	s, nw := newServer(t, nil)
	c := dial(t, nw, "")
	c.conn.(*net.TCPConn).CloseWrite() // nothing: the line closed
	c = dial(t, nw, "HI there\n")
	c.conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := c.br.ReadString('\n'); err == nil {
		t.Fatal("answered another word")
	}
	dial(t, nw, fmt.Sprintf("HELLO me\tproto=%d min=%d app=test video=0 dial=100\n", tcp.ProtocolVersion, tcp.MinProtocolVersion)).line()
	if r := request(t, s); r.Codec != "amrnb" {
		t.Fatalf("codec %q", r.Codec)
	} else if err := r.Reject(0, "no"); err != nil { // no code: 403
		t.Fatal(err)
	} else if r.Reject(404, "again") != ErrDecided {
		t.Fatal("decided twice")
	}
}

// The caller hangs up before the service took the request; the service
// stops before taking it, and while deciding.
func TestGoneOrStopping(t *testing.T) {
	s, nw := newServer(t, nil)
	c := dial(t, nw, helloDialing("100"))
	c.line()       // RING
	c.conn.Close() // gone before anyone took it
	time.Sleep(100 * time.Millisecond)

	c = dial(t, nw, helloDialing("100"))
	c.line()
	r := request(t, s) // taken, not decided
	go s.Close()
	if l, p := c.line(); l != tcp.ReplyDeclined || p.Code != 503 {
		t.Fatalf("stopping while deciding: %q", l)
	}
	if _, err := r.Accept(); err == nil {
		t.Fatal("accepted after the service stopped")
	}

	s2, nw2 := newServer(t, nil)
	c2 := dial(t, nw2, helloDialing("100"))
	c2.line() // RING: waiting to be taken
	go s2.Close()
	if l, p := c2.line(); l != tcp.ReplyDeclined || p.Code != 503 {
		t.Fatalf("stopping before taking: %q", l)
	}
}

// Accept after the caller gave up: the call never starts.
func TestAcceptAfterGone(t *testing.T) {
	s, nw := newServer(t, nil)
	c := dial(t, nw, helloDialing("100"))
	c.line()
	r := request(t, s)
	c.conn.Close()
	<-r.gone
	time.Sleep(50 * time.Millisecond) // the handshake settled it
	if _, err := r.Accept(); err == nil {
		t.Fatal("a call with no one")
	}
	// settled while Accept's decision waited: the call told it never began
	r2 := &Request{s: s, decided: make(chan decision, 1), gone: make(chan struct{})}
	call := s.newCall(r2)
	r2.decided <- decision{call: call}
	r2.close(decision{})
	if call.startErr != ErrCallerHungUp {
		t.Fatal(call.startErr)
	}
}

// A second call from the same address takes the first's place.
func TestCalledAgain(t *testing.T) {
	s, nw := newServer(t, nil)
	_, first := accepted(t, s, nw)
	if first.Err() != nil {
		t.Fatal("over before it ended")
	}
	_, second := accepted(t, s, nw)
	<-first.Done()
	if !errors.Is(first.Err(), ErrLost) || second.Err() != nil || s.Active() != 1 {
		t.Fatalf("first %v, second %v", first.Err(), second.Err())
	}
}

// The service's voice: frames in pairs, silence flushes, a clock far off
// starts again from now, a send that cannot go logged; nothing after the end.
func TestSendEdges(t *testing.T) {
	s, nw := newServer(t, nil)
	c, call := accepted(t, s, nw)
	call.Send([]byte{1})
	call.Send(nil) // silence: the one pending goes
	call.smu.Lock()
	call.epoch = time.Now().Add(-time.Minute) // the service fell behind
	call.smu.Unlock()
	call.Send([]byte{2})
	call.flushDue()
	call.flushDue()                                                          // nothing pending: nothing
	call.addr.Store(net.Addr(&net.UDPAddr{IP: net.ParseIP("::1"), Port: 9})) // another family: refused
	call.Send([]byte{3})
	call.Send([]byte{4}) // a pair: sent, and refused by the socket
	call.Hangup()
	call.Send([]byte{5}) // over: nothing
	_ = c
}

// The caller's control frames: a service message that is not, one of no
// verb known, keys that are not keys, and more than the events can hold.
func TestControlEdges(t *testing.T) {
	s, nw := newServer(t, nil)
	c, call := accepted(t, s, nw)
	send := func(p []byte) {
		if err := tcp.WriteFrame(c.conn, tcp.FrameService, p); err != nil {
			t.Fatal(err)
		}
	}
	send(nil) // not a message
	send(tcp.NewServiceMessage("weather").Encode())
	send(tcp.NewServiceMessage(tcp.ServiceDTMF, "d", "x").Encode())
	for range cap(call.events) + 2 {
		send(tcp.NewServiceMessage(tcp.ServiceDTMF, "d", "5").Encode())
	}
	deadline := time.After(3 * time.Second)
	for len(call.events) < cap(call.events) {
		select {
		case <-deadline:
			t.Fatal("the keys not told")
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}
}

// The shared socket: a datagram from no call, one that is no voice, and
// more voice than the service reads (the oldest goes).
func TestMediaEdges(t *testing.T) {
	s, nw := newServer(t, nil)
	stranger, _ := net.ListenPacket("udp", "127.0.0.1:0")
	defer stranger.Close()
	stranger.WriteTo([]byte{1, 2, 3}, nw.udpAddr) // no call yet
	c, call := accepted(t, s, nw)
	c.udp.WriteTo([]byte{0xff}, nw.udpAddr) // no voice
	for i := range cap(call.voice) + 4 {
		c.udp.WriteTo(datagram.AppendVoice(nil, uint16(i)*datagram.FrameTicks, [][]byte{{byte(i)}}), nw.udpAddr)
	}
	deadline := time.After(3 * time.Second)
	for len(call.voice) < cap(call.voice) {
		select {
		case <-deadline:
			t.Fatal("the voice not taken")
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}
	_ = io.EOF
}

// blockedPC fails its first read only once the server has begun to stop.
type blockedPC struct {
	net.PacketConn
	release chan struct{}
	done    atomic.Bool
}

func (p *blockedPC) ReadFrom(b []byte) (int, net.Addr, error) {
	if !p.done.Swap(true) {
		<-p.release
		return 0, nil, errors.New("late")
	}
	return p.PacketConn.ReadFrom(b)
}

type blocking struct {
	loopback
	pc *blockedPC
}

func (b *blocking) ListenUDP(p int) (net.PacketConn, error) {
	pc, err := b.loopback.ListenUDP(p)
	b.pc = &blockedPC{PacketConn: pc, release: make(chan struct{})}
	return b.pc, err
}

// A read that fails as the server stops ends the media; an accept the
// listener refuses as closed ends the calls taken.
func TestStoppingSockets(t *testing.T) {
	nw := &blocking{}
	s, err := Listen(Config{Network: nw, Service: "phone"})
	if err != nil {
		t.Fatal(err)
	}
	stopped := make(chan struct{})
	go func() { s.Close(); close(stopped) }()
	<-s.closed
	close(nw.pc.release)
	<-stopped

	s2, err := Listen(Config{Network: &failing{acceptErr: net.ErrClosed}, Service: "phone"})
	if err != nil {
		t.Fatal(err)
	}
	if _, open := <-s2.Requests(); open {
		t.Fatal("calls still taken")
	}
	s2.Close()
}

// Accept as the handshake gives the request up: the call never began, and
// Accept says why.
func TestAcceptRaces(t *testing.T) {
	s, _ := newServer(t, nil)
	mk := func() *Request {
		return &Request{s: s, decided: make(chan decision, 1), gone: make(chan struct{})}
	}
	r := mk()
	got := make(chan error, 1)
	go func() { _, err := r.Accept(); got <- err }()
	for len(r.decided) == 0 {
		time.Sleep(time.Millisecond)
	}
	r.close(decision{}) // given up: the call told it never began
	if err := <-got; !errors.Is(err, ErrCallerHungUp) {
		t.Fatal(err)
	}
}

func TestAccountEdges(t *testing.T) {
	s, _ := newServer(t, func(c *Config) { c.Accounts = &book{balance: map[string]int64{}, used: map[string]bool{}} })
	if r := s.accountReply("x", "ACCOUNT  \n"); r.Int("code") != 400 {
		t.Fatalf("%+v", r)
	}
	if r := s.accountReply("x", "ACCOUNT DEPOSIT\n"); r.Int("code") != 400 || r.Get("reason") != "method needed" {
		t.Fatalf("%+v", r)
	}
	if (&Refusal{Code: 409, Reason: "used"}).Error() != "409 used" {
		t.Fatal("the refusal's words")
	}
}
