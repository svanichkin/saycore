package gate

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/svanichkin/saycore/network/datagram"
	"github.com/svanichkin/saycore/network/tcp"
)

// loopback is a Network on 127.0.0.1: its TCP and UDP ports differ.
type loopback struct{ tcpAddr, udpAddr net.Addr }

func (l *loopback) ListenTCP(int) (net.Listener, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err == nil {
		l.tcpAddr = ln.Addr()
	}
	return ln, err
}

func (l *loopback) ListenUDP(int) (net.PacketConn, error) {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err == nil {
		l.udpAddr = pc.LocalAddr()
	}
	return pc, err
}

func newServer(t *testing.T, mod func(*Config)) (*Server, *loopback) {
	t.Helper()
	nw := &loopback{}
	cfg := Config{Network: nw, Service: "phone", Name: "Phone", Codec: "amrnb", Card: []byte("BEGIN:VCARD")}
	if mod != nil {
		mod(&cfg)
	}
	s, err := Listen(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, nw
}

// caller is a Say client as far as the wire goes.
type caller struct {
	t    *testing.T
	conn net.Conn
	br   *bufio.Reader
	udp  net.PacketConn
	gw   net.Addr // the service's UDP
}

func dial(t *testing.T, nw *loopback, hello string) *caller {
	t.Helper()
	conn, err := net.Dial("tcp", nw.tcpAddr.String())
	if err != nil {
		t.Fatal(err)
	}
	udp, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(); udp.Close() })
	io.WriteString(conn, hello)
	return &caller{t: t, conn: conn, br: bufio.NewReader(conn), udp: udp, gw: nw.udpAddr}
}

func helloDialing(target string) string {
	return fmt.Sprintf("HELLO me\tproto=%d min=%d app=test codec=amrnb video=0 dial=", tcp.ProtocolVersion, tcp.MinProtocolVersion) + target + "\n"
}

func (c *caller) line() (string, tcp.PeerInfo) {
	c.t.Helper()
	c.conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	l, err := c.br.ReadString('\n')
	if err != nil {
		c.t.Fatalf("no handshake line: %v", err)
	}
	return tcp.ParseHandshake(l)
}

func (c *caller) frame() (byte, []byte) {
	c.t.Helper()
	c.conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	ft, p, err := tcp.ReadFrame(c.br)
	if err != nil {
		c.t.Fatalf("no frame: %v", err)
	}
	return ft, p
}

func request(t *testing.T, s *Server) *Request {
	t.Helper()
	select {
	case r := <-s.Requests():
		return r
	case <-time.After(3 * time.Second):
		t.Fatal("no request")
		return nil
	}
}

// Asked whether it is there (PING, before protocol 25), it says nothing.
func TestNoPresence(t *testing.T) {
	_, nw := newServer(t, nil)
	c := dial(t, nw, "PING\n")
	c.conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if l, err := c.br.ReadString('\n'); err != io.EOF || l != "" {
		t.Fatalf("answered %q %v", l, err)
	}
}

// A call that dials nothing is refused and told why.
func TestNothingToDial(t *testing.T) {
	_, nw := newServer(t, nil)
	c := dial(t, nw, fmt.Sprintf("HELLO me\tproto=%d min=%d app=old codec=amrnb\n", tcp.ProtocolVersion, tcp.MinProtocolVersion))
	verb, peer := c.line()
	if verb != tcp.ReplyDeclined || peer.Service != "phone" || peer.Code != 400 || peer.Reason != "nothing to dial" {
		t.Fatalf("%s %+v", verb, peer)
	}
}

func TestIncompatible(t *testing.T) {
	_, nw := newServer(t, nil)
	c := dial(t, nw, "HELLO me\tproto=18 min=14\n")
	if verb, _ := c.line(); verb != tcp.ReplyIncompatible {
		t.Fatalf("verb %s", verb)
	}
}

func TestReject(t *testing.T) {
	s, nw := newServer(t, nil)
	c := dial(t, nw, helloDialing("%2B79001234567"))
	if verb, _ := c.line(); verb != tcp.ReplyRing {
		t.Fatalf("first reply %s", verb)
	}
	r := request(t, s)
	if r.Dial != "+79001234567" || r.Caller != "127.0.0.1" || r.Codec != "amrnb" {
		t.Fatalf("request %+v", r)
	}
	r.Reject(404, "no such number")
	verb, peer := c.line()
	if verb != tcp.ReplyDeclined || peer.Code != 404 || peer.Reason != "no such number" {
		t.Fatalf("%s %+v", verb, peer)
	}
	if _, err := r.Accept(); !errors.Is(err, ErrDecided) {
		t.Fatalf("accepted after a refusal: %v", err)
	}
}

func TestDecideTimeout(t *testing.T) {
	s, nw := newServer(t, func(c *Config) { c.DecideTimeout = 200 * time.Millisecond })
	c := dial(t, nw, helloDialing("100"))
	c.line() // RING
	request(t, s)
	if verb, peer := c.line(); verb != tcp.ReplyDeclined || peer.Code != 480 {
		t.Fatalf("%s %+v", verb, peer)
	}
}

func TestCallerGivesUpWhileDeciding(t *testing.T) {
	s, nw := newServer(t, nil)
	c := dial(t, nw, helloDialing("100"))
	c.line() // RING
	r := request(t, s)
	c.conn.Close()
	time.Sleep(100 * time.Millisecond)
	if _, err := r.Accept(); err == nil {
		t.Fatal("accepted a call whose caller hung up")
	}
	if s.Active() != 0 {
		t.Fatalf("%d calls", s.Active())
	}
}

// The whole call: answer, state, voice both ways, keys, hold, keepalive,
// the caller hanging up.
func TestCall(t *testing.T) {
	s, nw := newServer(t, nil)
	c := dial(t, nw, helloDialing("100"))
	c.line() // RING
	r := request(t, s)
	call, err := r.Accept()
	if err != nil {
		t.Fatal(err)
	}
	verb, peer := c.line()
	if verb != "OK" || peer.Service != "phone" || peer.Name != "Phone" || !peer.Voice || peer.AudioCodec != "amrnb" {
		t.Fatalf("answer %s %+v", verb, peer)
	}
	if ft, p := c.frame(); ft != tcp.FrameCard || string(p) != "BEGIN:VCARD" {
		t.Fatalf("card: %#x %q", ft, p)
	}

	call.SetState(Ringing, 0, "")
	call.SetState(Ended, 486, "Busy Here")
	for _, want := range []string{"s=ringing", "code=486 reason=Busy%20Here s=ended"} {
		ft, p := c.frame()
		if ft != tcp.FrameService || string(p) != "STATE "+want {
			t.Fatalf("state frame %#x %q, want %q", ft, p, want)
		}
	}

	// The caller's voice: a bundle of two, and one riding a video datagram.
	c.udp.WriteTo(datagram.AppendVoice(nil, 100, [][]byte{{1}, {2, 2}}), c.gw)
	h := datagram.Header(datagram.KindVideo, 3)
	c.udp.WriteTo(append(datagram.AppendVideoHead(h[:], 1, 110, [][]byte{{3}}), 0xEE), c.gw)
	for _, want := range []Frame{{100, []byte{1}}, {105, []byte{2, 2}}, {110, []byte{3}}} {
		select {
		case f := <-call.Voice():
			if f.Index != want.Index || string(f.Payload) != string(want.Payload) {
				t.Fatalf("frame %+v, want %+v", f, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("frame %+v did not come", want)
		}
	}

	// Ours: two frames share a datagram, a third goes alone after the
	// wait, a DTX gap moves the clock on.
	call.Send([]byte{7})
	call.Send([]byte{8})
	call.Send([]byte{9})
	call.Send(nil)
	call.Send([]byte{10})
	buf := make([]byte, 1500)
	var got []Frame
	for len(got) < 4 {
		c.udp.SetReadDeadline(time.Now().Add(2 * time.Second))
		n, _, err := c.udp.ReadFrom(buf)
		if err != nil {
			t.Fatalf("our voice: %v (got %v)", err, got)
		}
		first, frames, ok := datagram.Voice(buf[:n])
		if !ok {
			t.Fatal("malformed voice datagram")
		}
		for k, f := range frames {
			got = append(got, Frame{datagram.Advance(first, int32(k)*datagram.FrameTicks), append([]byte(nil), f...)})
		}
	}
	for k, f := range got {
		gap := datagram.Delta(f.Index, got[0].Index)
		want := int32(k) * datagram.FrameTicks
		if k == 3 {
			want = 4 * datagram.FrameTicks // the DTX frame between
		}
		if gap != want || f.Payload[0] != byte(7+k) {
			t.Fatalf("frame %d: %+v at +%d, want +%d", k, f, gap, want)
		}
	}

	// Keys and hold.
	tcp.WriteFrame(c.conn, tcp.FrameService, tcp.NewServiceMessage(tcp.ServiceDTMF, "d", "12#").Encode())
	tcp.WriteFrame(c.conn, tcp.FrameService, tcp.NewServiceMessage(tcp.ServiceDTMF, "d", "x").Encode()) // not a key
	tcp.WriteFrame(c.conn, tcp.FrameService, tcp.NewServiceMessage(tcp.ServiceHold, "on", "1").Encode())
	for _, want := range []Event{{Kind: DTMF, Digits: "12#"}, {Kind: Hold, On: true}} {
		select {
		case ev := <-call.Events():
			if ev != want {
				t.Fatalf("event %+v, want %+v", ev, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("event %+v did not come", want)
		}
	}

	// Keepalive.
	tcp.WriteFrame(c.conn, tcp.FramePing, []byte{0, 0, 0, 0, 0, 0, 0, 42})
	if ft, p := c.frame(); ft != tcp.FramePong || len(p) != 10 || p[7] != 42 {
		t.Fatalf("pong %#x %v", ft, p)
	}

	tcp.WriteFrame(c.conn, tcp.FrameBye, nil)
	select {
	case <-call.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("the call did not end")
	}
	if !errors.Is(call.Err(), ErrCallerHungUp) || s.Active() != 0 {
		t.Fatalf("err %v, %d active", call.Err(), s.Active())
	}
}

func accepted(t *testing.T, s *Server, nw *loopback) (*caller, *Call) {
	t.Helper()
	c := dial(t, nw, helloDialing("100"))
	c.line() // RING
	call, err := request(t, s).Accept()
	if err != nil {
		t.Fatal(err)
	}
	c.line()  // OK
	c.frame() // card
	return c, call
}

func TestServiceHangsUp(t *testing.T) {
	s, nw := newServer(t, nil)
	c, call := accepted(t, s, nw)
	call.Hangup()
	if ft, _ := c.frame(); ft != tcp.FrameBye {
		t.Fatalf("frame %#x, want bye", ft)
	}
	if !errors.Is(call.Err(), ErrHungUp) {
		t.Fatalf("err %v", call.Err())
	}
}

func TestLostCaller(t *testing.T) {
	old := lostAfter
	lostAfter = 1500 * time.Millisecond
	defer func() { lostAfter = old }()
	s, nw := newServer(t, nil)
	_, call := accepted(t, s, nw)
	select {
	case <-call.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("a silent caller kept the call")
	}
	if !errors.Is(call.Err(), ErrLost) {
		t.Fatalf("err %v", call.Err())
	}
}

func TestCloseHangsUp(t *testing.T) {
	s, nw := newServer(t, nil)
	c, call := accepted(t, s, nw)
	s.Close()
	if ft, _ := c.frame(); ft != tcp.FrameBye {
		t.Fatalf("frame %#x, want bye", ft)
	}
	if !errors.Is(call.Err(), ErrClosed) {
		t.Fatalf("err %v", call.Err())
	}
	if _, open := <-s.Requests(); open {
		t.Fatal("requests still open")
	}
	if !strings.Contains(ErrClosed.Error(), "stopped") {
		t.Fatal(ErrClosed)
	}
}
