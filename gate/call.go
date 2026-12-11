package gate

import (
	"bufio"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/svanichkin/saycore/network/datagram"
	"github.com/svanichkin/saycore/network/tcp"
)

// States of a call, as the caller is told (Call.SetState).
type State string

const (
	Dialing  State = tcp.StateDialing
	Ringing  State = tcp.StateRinging
	Answered State = tcp.StateAnswered
	Held     State = tcp.StateHeld
	Ended    State = tcp.StateEnded
)

// Frame is one 20 ms voice frame from the caller.
type Frame struct {
	// Index is its place on the caller's media clock: ticks of 4 ms,
	// wrapping at 15 bits, a frame every datagram.FrameTicks. A gap is
	// silence the caller did not send (DTX) or loss.
	Index   uint16
	Payload []byte
}

// EventKind is what a caller asks for during a call.
type EventKind int

const (
	DTMF EventKind = iota // Digits: keys pressed
	Hold                  // On: hold the far end (true) or resume it
)

type Event struct {
	Kind   EventKind
	Digits string
	On     bool
}

// Call is an accepted call.
type Call struct {
	// Caller, Name, Dial, Codec: as in its Request.
	Caller, Name, Dial, Codec string

	s   *Server
	log *slog.Logger

	conn net.Conn
	br   *bufio.Reader
	wmu  sync.Mutex // frame writes

	addr  atomic.Value // net.Addr: where the caller's media comes from
	heard atomic.Int64 // unix nanoseconds of the last word from the caller

	voice  chan Frame
	events chan Event

	smu       sync.Mutex // our voice
	epoch     time.Time
	next      uint16
	clocked   bool
	pending   [][]byte
	pendFirst uint16
	flush     *time.Timer

	started    chan struct{}
	startErr   error
	done       chan struct{}
	closedConn chan struct{}
	endOnce    sync.Once
	err        error
}

func (s *Server) newCall(r *Request) *Call {
	return &Call{
		Caller: r.Caller, Name: r.Name, Dial: r.Dial, Codec: r.Codec,
		s: s, log: s.log.With("caller", r.Caller, "dial", r.Dial),
		conn: r.conn, br: r.br,
		voice:      make(chan Frame, voiceQueue),
		events:     make(chan Event, 16),
		started:    make(chan struct{}),
		done:       make(chan struct{}),
		closedConn: make(chan struct{}),
	}
}

// start answers the caller and runs the call.
func (s *Server) start(r *Request, c *Call) {
	ip := net.ParseIP(r.Caller)
	c.addr.Store(net.Addr(&net.UDPAddr{IP: ip, Port: s.cfg.Port})) // until its first datagram says otherwise
	c.heard.Store(time.Now().UnixNano())

	s.mu.Lock()
	old := s.calls[c.Caller]
	s.calls[c.Caller] = c
	s.mu.Unlock()
	if old != nil { // the caller called again: its old call is stale
		old.end(ErrLost, true)
	}

	c.writeLine(s.line("OK"))
	if len(s.cfg.Card) > 0 && len(s.cfg.Card) <= 0xFFFF && !r.Ghost {
		c.writeFrame(tcp.FrameCard, s.cfg.Card)
	}
	c.log.Info("gate: call answered")
	close(c.started)
	s.wg.Go(c.control)
	s.wg.Go(c.watch)
}

// Voice is the caller's voice, frames in the order they came. It is not
// closed: stop reading at Done.
func (c *Call) Voice() <-chan Frame { return c.voice }

// Events are the caller's keys and holds. It is not closed: stop at Done.
func (c *Call) Events() <-chan Event { return c.events }

// Done is closed when the call is over; Err says why.
func (c *Call) Done() <-chan struct{} { return c.done }

// Err is why the call ended: ErrCallerHungUp, ErrLost, ErrHungUp, ErrClosed.
func (c *Call) Err() error {
	select {
	case <-c.done:
		return c.err
	default:
		return nil
	}
}

// SetState tells the caller how the call goes. code and reason say why an
// Ended call ended (a SIP-like status, 0 and "" for a normal end). After
// Ended, Hangup.
func (c *Call) SetState(s State, code int, reason string) error {
	m := tcp.NewServiceMessage(tcp.ServiceState, "s", string(s))
	if code != 0 {
		m.Fields["code"] = strconv.Itoa(code)
	}
	if reason != "" {
		m.Fields["reason"] = reason
	}
	return c.writeFrame(tcp.FrameService, m.Encode())
}

// Hangup ends the call, telling the caller.
func (c *Call) Hangup() { c.end(ErrHungUp, true) }

// Send sends one 20 ms frame of the service's voice in the service's codec.
// Call it once every 20 ms of voice: each call is the next frame. An empty
// frame is a frame not sent (DTX silence); the caller's clock moves on.
func (c *Call) Send(frame []byte) {
	select {
	case <-c.done:
		return
	default:
	}
	c.smu.Lock()
	defer c.smu.Unlock()
	now := time.Now()
	if !c.clocked {
		c.epoch, c.clocked = now, true
	}
	// Our index follows the frames sent; if the service fell behind or ran
	// ahead of the wall clock, it starts again from the clock.
	if clock := datagram.Index(c.epoch, now); abs(datagram.Delta(clock, c.next)) > resyncFrames*datagram.FrameTicks {
		c.flushLocked()
		c.next = clock
	}
	idx := c.next
	c.next = datagram.Advance(c.next, datagram.FrameTicks)
	if len(frame) == 0 {
		c.flushLocked()
		return
	}
	// The pending frames are idx's before it (the next frame always
	// follows them: silence and a clock started again flush them).
	if len(c.pending) == 0 {
		c.pendFirst = idx
		if c.flush == nil {
			c.flush = time.AfterFunc(bundleWait, c.flushDue)
		} else {
			c.flush.Reset(bundleWait)
		}
	}
	c.pending = append(c.pending, append([]byte(nil), frame...))
	if len(c.pending) >= 2 { // two frames a datagram, as Say sends
		c.flushLocked()
	}
}

func (c *Call) flushDue() {
	c.smu.Lock()
	c.flushLocked()
	c.smu.Unlock()
}

func (c *Call) flushLocked() {
	if len(c.pending) == 0 {
		return
	}
	if c.flush != nil {
		c.flush.Stop()
	}
	d := datagram.AppendVoice(nil, c.pendFirst, c.pending)
	c.pending = c.pending[:0]
	if _, err := c.s.pc.WriteTo(d, c.addr.Load().(net.Addr)); err != nil && !errors.Is(err, net.ErrClosed) {
		c.log.Debug("gate: voice send", "err", err)
	}
}

func abs(v int32) int32 {
	if v < 0 {
		return -v
	}
	return v
}

func (c *Call) writeLine(s string) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	c.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err := c.conn.Write([]byte(s))
	return err
}

func (c *Call) writeFrame(t byte, p []byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	c.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	return tcp.WriteFrame(c.conn, t, p)
}

// end ends the call once; bye tells the caller.
func (c *Call) end(why error, bye bool) {
	c.endOnce.Do(func() {
		c.err = why
		close(c.done)
		c.s.mu.Lock()
		if c.s.calls[c.Caller] == c {
			delete(c.s.calls, c.Caller)
		}
		c.s.mu.Unlock()
		c.smu.Lock()
		if c.flush != nil {
			c.flush.Stop()
		}
		c.pending = nil
		c.smu.Unlock()
		c.log.Info("gate: call over", "why", why)
		if !bye {
			c.conn.Close()
			close(c.closedConn)
			return
		}
		c.wmu.Lock()
		c.conn.SetWriteDeadline(time.Now().Add(hangupFlush))
		sent := tcp.WriteFrame(c.conn, tcp.FrameBye, nil) == nil
		c.wmu.Unlock()
		go func() { // the goodbye leaves before the line closes
			if sent {
				time.Sleep(hangupFlush)
			}
			c.conn.Close()
			close(c.closedConn)
		}()
	})
}

// control reads the caller's control frames until the line closes.
func (c *Call) control() {
	for {
		t, p, err := tcp.ReadFrame(c.br)
		if err != nil {
			c.end(ErrLost, false)
			return
		}
		c.heard.Store(time.Now().UnixNano())
		switch t {
		case tcp.FrameBye:
			c.end(ErrCallerHungUp, false)
			return
		case tcp.FramePing:
			if pong := tcp.Pong(p); pong != nil {
				c.writeFrame(tcp.FramePong, pong)
			}
		case tcp.FrameService:
			m, ok := tcp.ParseServiceMessage(p)
			if !ok {
				continue
			}
			var ev Event
			switch m.Verb {
			case tcp.ServiceDTMF:
				d := m.Get("d")
				if d == "" || strings.Trim(d, "0123456789*#ABCD") != "" {
					continue
				}
				ev = Event{Kind: DTMF, Digits: d}
			case tcp.ServiceHold:
				ev = Event{Kind: Hold, On: m.Get("on") == "1"}
			default:
				continue
			}
			select {
			case c.events <- ev:
			default:
				c.log.Info("gate: event dropped", "event", fmt.Sprint(ev))
			}
		}
	}
}

// watch ends a call the caller went silent on: no frame (its keepalive
// pings come every 2 s) and no voice for lostAfter.
func (c *Call) watch() {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-c.done:
			return
		case <-t.C:
			if time.Since(time.Unix(0, c.heard.Load())) > lostAfter {
				c.end(ErrLost, true)
				return
			}
		}
	}
}

// mediaLoop hands every call its caller's voice; the shared socket's
// datagrams are told apart by the address they come from.
func (s *Server) mediaLoop() {
	buf := make([]byte, 65535)
	for {
		n, from, err := s.pc.ReadFrom(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			select {
			case <-s.closed:
				return
			default:
			}
			continue
		}
		s.mu.Lock()
		c := s.calls[host(from)]
		s.mu.Unlock()
		if c == nil {
			continue
		}
		if cur := c.addr.Load().(net.Addr); cur.String() != from.String() {
			c.addr.Store(from) // a new one from every ReadFrom: kept as is
		}
		c.heard.Store(time.Now().UnixNano())
		first, frames, ok := datagram.Voice(buf[:n])
		if !ok {
			continue
		}
		for k, f := range frames {
			fr := Frame{Index: datagram.Advance(first, int32(k)*datagram.FrameTicks), Payload: append([]byte(nil), f...)}
			select {
			case c.voice <- fr:
			default: // the service is behind: the oldest frame goes
				select {
				case <-c.voice:
				default:
				}
				select {
				case c.voice <- fr:
				default:
				}
			}
		}
	}
}
