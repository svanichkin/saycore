// Package gate is the service side of Say's protocol (protocol 21): a
// program that answers Say calls for something other than a person — a
// gateway to the telephone network, a voice menu, a bridge to another
// network — with no screen, camera or sound device of its own.
//
// A caller asks for something (Request.Dial: a phone number, say); the
// service accepts or refuses, tells the caller how it goes (Call.SetState)
// and exchanges voice with it, 20 ms frames in the caller's codec (AMR-NB in
// Say today). The caller is known by its Yggdrasil address (Request.Caller),
// which the network vouches for: it is made from the caller's key.
//
//	srv, err := gate.Listen(gate.Config{Network: node, Service: "phone", Codec: "amrnb"})
//	for req := range srv.Requests() {
//		call, err := req.Accept()        // or req.Reject(403, "not allowed")
//		call.SetState(gate.Ringing, 0, "")
//		go func() { for f := range call.Voice() { … } }()  // the caller's voice
//		call.Send(frame)                 // ours, one 20 ms frame a call
//	}
//
// A service that charges for calls keeps accounts (Config.Accounts): a
// caller asks for its balance, pays (by any method the service takes, its
// proof checked by the service) and asks where to pay, each a short request
// of its own (protocol 22, package network/account).
//
// The protocol is described in docs/services.md.
package gate

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/svanichkin/saycore/network"
	"github.com/svanichkin/saycore/network/account"
	"github.com/svanichkin/saycore/network/tcp"
)

// Network is where a service listens: a Say node (network.Transport).
type Network interface {
	ListenTCP(port int) (net.Listener, error)
	ListenUDP(port int) (net.PacketConn, error)
}

type Config struct {
	Network Network
	// Port is Say's port, TCP and UDP; 0: network.DefaultListenPort.
	Port int
	// Service is what the service is, told to callers ("phone").
	Service string
	// Name is the name callers see; "" is Service.
	Name string
	// App is what presence probes are told ("sipway 1.0"); "" is "gate".
	App string
	// Codec is the codec of the voice the service sends ("amrnb").
	Codec string
	// Card, if any, is a vCard sent to callers after the answer.
	Card []byte
	// Accounts, if any, keeps the callers' accounts: balances and payments
	// (account requests, protocol 22). nil: none kept.
	Accounts Accounts
	// DecideTimeout rejects a request neither accepted nor rejected in
	// time; 0 is 20 s (a caller waits 30 s).
	DecideTimeout time.Duration
	Log           *slog.Logger
}

const (
	handshakeTimeout = 10 * time.Second
	hangupFlush      = 300 * time.Millisecond // time for the goodbye to leave
	voiceQueue       = 64                     // frames from the caller waiting to be read
	bundleWait       = 30 * time.Millisecond  // a frame waits this long for the next to share a datagram
	resyncFrames     = 10                     // our voice clock this far from the wall clock is reset
)

// lostAfter: nothing from the caller this long, the call is lost.
var lostAfter = 10 * time.Second

var (
	ErrCallerHungUp = errors.New("gate: the caller hung up")
	ErrLost         = errors.New("gate: the caller is gone")
	ErrHungUp       = errors.New("gate: hung up")
	ErrClosed       = errors.New("gate: the service stopped")
	ErrDecided      = errors.New("gate: the request was already answered")
)

// Server answers Say calls for a service.
type Server struct {
	cfg      Config
	log      *slog.Logger
	ln       net.Listener
	pc       net.PacketConn
	requests chan *Request
	closed   chan struct{}
	once     sync.Once
	wg       sync.WaitGroup

	mu    sync.Mutex
	calls map[string]*Call // by the caller's address
}

// Listen starts taking calls on the node.
func Listen(cfg Config) (*Server, error) {
	if cfg.Network == nil {
		return nil, errors.New("gate: no network")
	}
	if cfg.Port == 0 {
		cfg.Port = network.DefaultListenPort
	}
	if cfg.Service == "" {
		return nil, errors.New("gate: no service kind")
	}
	if cfg.Name == "" {
		cfg.Name = cfg.Service
	}
	if cfg.App == "" {
		cfg.App = "gate"
	}
	if cfg.DecideTimeout <= 0 {
		cfg.DecideTimeout = 20 * time.Second
	}
	log := cfg.Log
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	pc, err := cfg.Network.ListenUDP(cfg.Port)
	if err != nil {
		return nil, fmt.Errorf("gate: udp: %w", err)
	}
	ln, err := cfg.Network.ListenTCP(cfg.Port)
	if err != nil {
		pc.Close()
		return nil, fmt.Errorf("gate: tcp: %w", err)
	}
	s := &Server{
		cfg: cfg, log: log, ln: ln, pc: pc,
		requests: make(chan *Request),
		closed:   make(chan struct{}),
		calls:    map[string]*Call{},
	}
	s.wg.Go(s.acceptLoop)
	s.wg.Go(s.mediaLoop)
	return s, nil
}

// Requests are the calls asking for the service. Every one must be
// accepted or rejected. It is closed when the server stops.
func (s *Server) Requests() <-chan *Request { return s.requests }

// Active is the number of calls on.
func (s *Server) Active() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.calls)
}

// Close stops taking calls and hangs up the ones there are.
func (s *Server) Close() error {
	s.once.Do(func() {
		close(s.closed)
		s.ln.Close()
		s.mu.Lock()
		calls := make([]*Call, 0, len(s.calls))
		for _, c := range s.calls {
			calls = append(calls, c)
		}
		s.mu.Unlock()
		for _, c := range calls {
			c.end(ErrClosed, true)
		}
		for _, c := range calls {
			<-c.closedConn
		}
		s.pc.Close()
	})
	s.wg.Wait()
	return nil
}

func (s *Server) acceptLoop() {
	var handlers sync.WaitGroup
	defer func() {
		handlers.Wait()
		close(s.requests)
	}()
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			select {
			case <-s.closed:
				return
			default:
			}
			if errors.Is(err, net.ErrClosed) {
				return
			}
			s.log.Error("gate: accept", "err", err)
			continue
		}
		if tc, ok := conn.(*net.TCPConn); ok {
			tc.SetNoDelay(true)
		}
		handlers.Go(func() { s.handshake(conn) })
	}
}

// host is the address part of a net.Addr, the same form for TCP and UDP.
func host(a net.Addr) string {
	if a == nil {
		return ""
	}
	h, _, err := net.SplitHostPort(a.String())
	if err != nil {
		h = a.String()
	}
	h, _, _ = strings.Cut(strings.Trim(h, "[]"), "%")
	if ip := net.ParseIP(h); ip != nil {
		return ip.String()
	}
	return h
}

func (s *Server) line(verb string, more ...string) string {
	return tcp.ServiceLine(verb, s.cfg.Name, s.cfg.Service, s.cfg.Codec, more...)
}

func (s *Server) refuse(conn net.Conn, code int, reason string) {
	conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	io.WriteString(conn, s.line(tcp.ReplyDeclined, fmt.Sprintf("code=%d", code), "reason="+escape(reason)))
}

// handshake takes one connection from its first line to the call or its refusal.
func (s *Server) handshake(conn net.Conn) {
	br := bufio.NewReader(conn)
	conn.SetDeadline(time.Now().Add(handshakeTimeout))
	first, err := account.ReadLine(br)
	if err != nil {
		conn.Close()
		return
	}
	if r := tcp.PresenceReply(first, s.cfg.App); r != "" {
		io.WriteString(conn, r)
		conn.Close()
		return
	}
	caller := host(conn.RemoteAddr())
	if account.IsAccount(first) {
		s.serveAccount(conn, caller, first)
		return
	}
	verb, peer := tcp.ParseHandshake(first)
	log := s.log.With("caller", caller)
	if verb != "HELLO" {
		log.Info("gate: not a call", "line", strings.TrimSpace(first))
		conn.Close()
		return
	}
	if !tcp.Compatible(peer) {
		log.Info("gate: refused: protocol", "proto", peer.Proto)
		io.WriteString(conn, s.line(tcp.ReplyIncompatible))
		conn.Close()
		return
	}
	if peer.Dial == "" {
		log.Info("gate: refused: nothing to dial", "proto", peer.Proto)
		s.refuse(conn, 400, "nothing to dial")
		conn.Close()
		return
	}
	conn.SetDeadline(time.Time{})

	req := &Request{
		Caller: caller, Name: peer.Name, Dial: peer.Dial, Codec: peer.AudioCodec,
		App: peer.App, Ghost: peer.Ghost,
		s: s, conn: conn, br: br,
		decided: make(chan decision, 1),
		gone:    make(chan struct{}),
	}
	if req.Codec == "" {
		req.Codec = s.cfg.Codec
	}
	log.Info("gate: request", "dial", req.Dial, "name", req.Name, "codec", req.Codec, "proto", peer.Proto)
	io.WriteString(conn, s.line(tcp.ReplyRing)) // the caller now waits up to 30 s

	watching := make(chan struct{})
	var stopping atomic.Bool
	go func() { // the caller hanging up while the service decides
		defer close(watching)
		if _, err := br.Peek(1); err != nil && !stopping.Load() {
			close(req.gone)
		}
	}()
	stopWatch := func() {
		stopping.Store(true)
		conn.SetReadDeadline(time.Now())
		<-watching
		conn.SetReadDeadline(time.Time{})
	}

	select {
	case s.requests <- req:
	case <-req.gone:
		stopWatch()
		conn.Close()
		return
	case <-s.closed:
		stopWatch()
		s.refuse(conn, 503, "service stopping")
		conn.Close()
		return
	}
	timer := time.NewTimer(s.cfg.DecideTimeout)
	defer timer.Stop()
	var d decision
	select {
	case d = <-req.decided:
	case <-req.gone:
		d = decision{code: -1}
	case <-timer.C:
		d = decision{code: 480, reason: "no decision"}
	case <-s.closed:
		d = decision{code: 503, reason: "service stopping"}
	}
	stopWatch()
	req.close(d)
	switch {
	case d.code < 0: // the caller hung up
		log.Info("gate: caller gave up", "dial", req.Dial)
		conn.Close()
	case d.code > 0:
		log.Info("gate: refused", "dial", req.Dial, "code", d.code, "reason", d.reason)
		s.refuse(conn, d.code, d.reason)
		conn.Close()
	default:
		s.start(req, d.call)
	}
}

func escape(s string) string {
	r := strings.NewReplacer("%", "%25", " ", "%20", "\t", "%09", "\n", "%0A", "\r", "%0D")
	return r.Replace(s)
}

// Request is a call asking for the service.
type Request struct {
	// Caller is the caller's Yggdrasil address: who calls, vouched for by
	// the network.
	Caller string
	// Name is the name the caller gives ("ghost" in ghost mode).
	Name string
	// Dial is what it asks for: a phone number for a phone gateway.
	Dial string
	// Codec is the codec its voice comes in ("amrnb").
	Codec string
	// App is its Say's version.
	App string
	// Ghost: the caller is in ghost mode.
	Ghost bool

	s       *Server
	conn    net.Conn
	br      *bufio.Reader
	mu      sync.Mutex
	done    bool
	decided chan decision
	gone    chan struct{}
}

type decision struct {
	code   int // 0: accepted
	reason string
	call   *Call
}

// Accept answers the call. The caller is connected; tell it what happens
// next with Call.SetState.
func (r *Request) Accept() (*Call, error) {
	c := r.s.newCall(r)
	if !r.decide(decision{call: c}) {
		return nil, ErrDecided
	}
	// The handshake has it now: it starts the call, or gives up (the
	// caller gone, no decision in time, the service stopping) and says so
	// (close): either way started is closed. A call begun with its caller
	// just gone ends by itself on the dead line.
	<-c.started
	if c.startErr != nil {
		return nil, c.startErr
	}
	return c, nil
}

// Reject refuses the call; the caller is told code and reason (a SIP-like
// status: 403 forbidden, 404 no such number, 486 busy…).
func (r *Request) Reject(code int, reason string) error {
	if code <= 0 {
		code = 403
	}
	if !r.decide(decision{code: code, reason: reason}) {
		return ErrDecided
	}
	return nil
}

func (r *Request) decide(d decision) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.done {
		return false
	}
	r.done = true
	r.decided <- d
	return true
}

// close settles a request the handshake gave up on.
func (r *Request) close(d decision) {
	r.mu.Lock()
	r.done = true
	r.mu.Unlock()
	if d.call == nil {
		// Accept may wait for a call the handshake never starts.
		select {
		case dd := <-r.decided:
			if dd.call != nil {
				dd.call.startErr = ErrCallerHungUp
				close(dd.call.started)
			}
		default:
		}
	}
}
