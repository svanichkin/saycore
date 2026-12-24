package core

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/svanichkin/saycore/conf"
	"github.com/svanichkin/saycore/contacts"
	"github.com/svanichkin/saycore/core/callstate"
	"github.com/svanichkin/saycore/network"
	"github.com/svanichkin/saycore/network/relay"
	"github.com/svanichkin/saycore/network/tcp"
	"github.com/svanichkin/saycore/network/udp"
)

// Calls are Say's calls on a node, whoever draws them (Say's window and
// terminal, a phone's app): the media port, the calls taken (Serve), the
// calls made (Dial, Redial), a phone woken for one (Wake). What a screen
// shows of a call made comes to it as DialEvents; of a call's media, as
// OnMedia.
type Calls struct {
	t     network.Transport
	view  *tcp.TermSizeSync
	pc    net.PacketConn
	media tcp.MediaSessionFactory

	mu    sync.Mutex
	stop  func() error
	overs map[string]context.CancelFunc // the devices being told that a call is over (callOver), by host
}

// MediaHooks tell a screen of a call's media: Before, as it is about to
// begin (the peer's address: the screen's colours for it); Started, once
// it runs, with a channel closed when it ends. Either may be nil.
type MediaHooks struct {
	Before  func(peerHost string)
	Started func(peerHost string, done <-chan struct{})
}

// NewCalls binds the calls' media port on t (port: Say's, both TCP and
// UDP); view is the size this side shows the peer's video at (told to the
// peer at each call's start) and where the peer's request of ours goes.
func NewCalls(t network.Transport, port int, view *tcp.TermSizeSync, hooks MediaHooks) (*Calls, error) {
	pc, err := t.ListenUDP(port)
	if err != nil {
		return nil, fmt.Errorf("udp listen failed: %w", err)
	}
	c := &Calls{t: t, view: view, pc: pc}
	c.media = func(peerHost string, remote *net.UDPAddr, peer tcp.PeerInfo) (tcp.MediaSession, error) {
		// Every call starts with the default audio buffers (-audio
		// changes last one call). Where the peer is only matters for the
		// log: a LAN peer means multicast found a direct link.
		udp.ResetAudioSettings()
		if hooks.Before != nil {
			hooks.Before(peerHost)
		}
		if t.IsLocalPeer(peerHost) {
			log.Printf("[p2p] peer %s is in the local network (direct link)", peerHost)
		} else {
			log.Printf("[p2p] peer %s is reached over the internet", peerHost)
		}
		// We decode the peer's voice with the codec it announced (an
		// older peer announces none and expects ours). Ghost mode, ours in
		// this call: our voice masked (package ghost).
		udp.SetGhostVoice(tcp.CallGhost())
		sess, err := startSession(pc, remote, peer.AudioCodec, peer.Proto, peer.MonoView)
		if err != nil {
			return nil, err
		}
		if hooks.Started != nil {
			hooks.Started(peerHost, sess.Done())
		}
		go showPeerPath(t, peerHost, sess.Done(), pathEvery)
		// The call's ghost mode, turned in the call's menu too (ghost.go);
		// the caller asks for a direct link unless either side is in ghost
		// mode (it would show each the other's IP address); it lasts as
		// long as the call.
		return StartCallGhost(sess, t, peerHost, remote != nil, peer.Ghost), nil
	}
	return c, nil
}

// startSession starts a call's media: the microphone, the speaker (a
// test's own).
var startSession = udp.StartSession

// LocalAddr is the media port's address.
func (c *Calls) LocalAddr() net.Addr { return c.pc.LocalAddr() }

// Serve takes calls on port; nameOf names a caller by its address (nil:
// none, the name it gives); ring asks the user about a call ringing (nil:
// calls are declined).
func (c *Calls) Serve(port int, nameOf func(host string) string, ring tcp.RingHook) error {
	ln, err := c.t.ListenTCP(port)
	if err != nil {
		return fmt.Errorf("listen failed: %w", err)
	}
	stop := tcp.StartSignalServerTCP(ln, nameOf, ring, port, c.view, c.media)
	c.mu.Lock()
	c.stop = stop
	c.mu.Unlock()
	return nil
}

// Close stops taking calls and closes the media port.
func (c *Calls) Close() {
	c.mu.Lock()
	stop := c.stop
	c.stop = nil
	overs := c.overs
	c.overs = nil
	c.mu.Unlock()
	for _, cancel := range overs {
		cancel()
	}
	if stop != nil {
		_ = stop()
	}
	c.pc.Close()
}

// DialStep is where a call made is.
type DialStep int

const (
	DialCalling      DialStep = iota // a try begins (Attempt: its number)
	DialRingingThere                 // it rings at the peer's
	DialConnected                    // answered: the call is on
	DialLost                         // the call dropped (Redial: dialled again)
	DialBusy                         // the line busy (Redial: again in Retry)
	DialFailed                       // a try failed (Err; Redial: again in Retry; Dial: Retry 0, no more)
	DialIncompatible                 // the versions cannot talk (Err): no more tries
)

// DialEvent is what a screen shows of a call made.
type DialEvent struct {
	Step    DialStep
	Target  string // the peer as shown (PeerAddr)
	Attempt int
	Retry   time.Duration
	Err     error
}

// Whether a device is there shows only in a call to it, so all are called
// one way: dialled until wakeFor has passed, a try at most every wakeGap,
// and woken by the relay meanwhile (a phone takes some seconds to wake,
// start Say and find its routes). Between two tries of a call made,
// retryStep more each time; a call on the command
// line redialled after redialFirst, twice longer each time, up to
// redialMost. (The waits: a test's own, shorter.)
var (
	wakeFor     = 45 * time.Second
	wakeGap     = 3 * time.Second
	retryStep   = time.Second
	wakeRetry   = time.Second
	redialFirst = time.Second
	redialMost  = 15 * time.Second
)

const wakeTimeout = 25 * time.Second // the relay's answer, a token signed with it included

// Wake asks the relay to wake host for our call (self: our address): the
// relay not reached, again wakeRetry later, until wakeTimeout has passed or
// ctx ends. Reached, it is asked once: the push may have gone, its answer
// lost on the way. It reports whether the relay was reached.
func (c *Calls) Wake(ctx context.Context, self, host string) (reached bool) {
	ctx, cancel := context.WithTimeout(ctx, wakeTimeout)
	defer cancel()
	start := time.Now()
	for {
		err := relay.Wake(ctx, func(host string, port int) (net.Conn, error) {
			conn, err := c.t.DialTCP(host, port)
			reached = err == nil
			return conn, err
		}, self, host, network.KeyOf(host)) // who calls sealed for it, its key known (a session with it once)
		if err == nil {
			log.Printf("[relay] %s woken in %v", host, time.Since(start).Round(time.Millisecond))
			return
		}
		if errors.Is(err, relay.ErrUnavailable) {
			return
		}
		log.Printf("[relay] wake of %s: %v", host, err)
		if reached {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wakeRetry):
		}
	}
}

// errNotThere: the device was not reached for wakeFor: a call unanswered.
var errNotThere = fmt.Errorf("not there: %w", tcp.ErrNoAnswer)

// saidNo reports whether the device was there and did not take the call.
func saidNo(err error) bool { return NotTaken(err) && !errors.Is(err, errNotThere) }

// NotTaken reports whether a call was not taken there: the line busy, the
// call declined or unanswered (one not reached, too). No redial.
func NotTaken(err error) bool {
	return errors.Is(err, tcp.ErrPeerBusy) || errors.Is(err, tcp.ErrDeclined) || errors.Is(err, tcp.ErrNoAnswer)
}

// dialResult is a dial's outcome (tcp.StartSignalClientTCP's).
type dialResult struct {
	stop   func() error
	done   <-chan struct{}
	hungUp func() bool
	err    error
}

// signal is a dial and its handshake (tcp.StartSignalClientTCP over c's
// network; a test's own).
var signal = func(c *Calls, ctx context.Context, host string, port int, ringing func()) (stop func() error, done <-chan struct{}, hungUp func() bool, err error) {
	return tcp.StartSignalClientTCP(ctx, conf.HostnameOr("me"), host, port, c.view, c.media, c.t.DialTCP, ringing)
}

// dial runs a dial and its handshake aside (they have their own timeouts,
// up to 10 s each, and take no context), so that ctx's end does not wait
// for them: a connection that still comes up afterwards is hung up.
func (c *Calls) dial(ctx context.Context, host string, port int, ringing func()) (dialResult, error) {
	dialed := make(chan dialResult, 1)
	signal := signal // as it is now (a test puts its own back meanwhile)
	go func() {
		stop, done, hungUp, err := signal(c, ctx, host, port, ringing)
		dialed <- dialResult{stop, done, hungUp, err}
	}()
	select {
	case <-ctx.Done():
		go func() {
			if r := <-dialed; r.err == nil {
				r.stop()
			}
		}()
		return dialResult{}, ctx.Err()
	case r := <-dialed:
		return r, nil
	}
}

// Dial makes a call (the home screen's) to one device: tried until wakeFor
// has passed while it cannot be reached, then the call until either side
// hangs up or it drops; no redial. ctx ends it at any time.
func (c *Calls) Dial(ctx context.Context, d contacts.Device, ev func(DialEvent)) error {
	target := PeerAddr(d.Host, d.Port)
	res, err := c.connect(ctx, d, ev)
	if err != nil {
		failed(err, target, ev)
		return err
	}
	return talk(ctx, res, target, ev)
}

// callOver is tcp.CallOver over c's network (a test's own).
var callOver = func(c *Calls, ctx context.Context, name, host string, port int) error {
	return tcp.CallOver(ctx, name, host, port, c.t.DialTCP)
}

// over tells d, woken for a call that did not reach it, that the call is
// over (taken or declined on another device, given up by us): its phone
// shows the call from the push on, and would ring until it gives up by
// itself. Tried until it is there, for wakeFor at most; a new call to d ends
// it (again).
func (c *Calls) over(name string, d contacts.Device) {
	ctx, cancel := context.WithTimeout(context.Background(), wakeFor)
	defer cancel()
	c.mu.Lock()
	if c.overs == nil {
		c.overs = map[string]context.CancelFunc{}
	}
	c.overs[d.Host] = cancel
	c.mu.Unlock()
	for {
		if callOver(c, ctx, name, d.Host, d.Port) == nil {
			log.Printf("[p2p] %s told that the call is over", PeerAddr(d.Host, d.Port))
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(retryStep):
		}
	}
}

// again: d is called anew, no longer told that the call before is over.
func (c *Calls) again(d contacts.Device) {
	c.mu.Lock()
	cancel := c.overs[d.Host]
	delete(c.overs, d.Host)
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// DialAll calls a person's devices at once, each woken by wake(ctx, i,
// rang) meanwhile (rang closed once its own dial rings there: it is awake,
// no push wanted; ctx ended once it is called no more; it reports whether
// the device was woken: one the call then does not reach is told that it is
// over; wake nil: none is woken here): each dialled as Dial dials one, the first to answer is the
// call and the others' dials are given up (their lines closed: it stops
// ringing there). One there that did not take it (declined, busy, rung in
// vain) ends the call for those not reached yet; the ones ringing ring on.
// The screen hears one call: calling, ringing there (the first to ring),
// answered. None answering: why, by what matters most (declined, busy,
// unanswered, the versions, not reached).
func (c *Calls) DialAll(ctx context.Context, ds []contacts.Device, wake func(ctx context.Context, i int, rang <-chan struct{}) (woken bool), ev func(DialEvent)) error {
	if len(ds) == 0 {
		return errors.New("no device to call")
	}
	name := tcp.CallName(conf.HostnameOr("me")) // as now: the call's ghost mode ends with it
	knows := make([]atomic.Bool, len(ds))       // the call reached it, or was tried for all its time
	ended := func(i int, err error) error {
		if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			knows[i].Store(true)
		}
		return err
	}
	rang := make([]chan struct{}, len(ds))
	rings := make([]func(DialEvent) DialEvent, len(ds)) // each device's events: its own ringing noted
	ctxs, cancels := make([]context.Context, len(ds)), make([]context.CancelFunc, len(ds))
	for i := range ds {
		var once sync.Once
		rang[i] = make(chan struct{})
		rings[i] = func(e DialEvent) DialEvent {
			switch e.Step {
			case DialRingingThere:
				knows[i].Store(true)
				once.Do(func() { close(rang[i]) })
			case DialConnected:
				knows[i].Store(true)
			}
			return e
		}
		ctxs[i], cancels[i] = context.WithCancel(ctx)
		c.again(ds[i])
		if wake != nil {
			go func() {
				if !wake(ctxs[i], i, rang[i]) {
					return
				}
				<-ctxs[i].Done() // called no more
				if !knows[i].Load() {
					c.over(name, ds[i])
				}
			}()
		}
	}
	defer func() {
		for _, cancel := range cancels {
			cancel()
		}
	}()
	if len(ds) == 1 {
		return ended(0, c.Dial(ctx, ds[0], func(e DialEvent) { ev(rings[0](e)) }))
	}
	first := PeerAddr(ds[0].Host, ds[0].Port)
	var calling, ringing sync.Once
	one := func(e DialEvent) { // one call to the screen, whichever device
		switch e.Step {
		case DialCalling:
			calling.Do(func() { ev(DialEvent{Step: DialCalling, Target: first, Attempt: 1}) })
		case DialRingingThere:
			ringing.Do(func() { ev(DialEvent{Step: DialRingingThere, Target: first}) })
		}
	}
	results := make(chan dialOutcome, len(ds))
	for i, d := range ds {
		go func() {
			res, err := c.connect(ctxs[i], d, func(e DialEvent) { one(rings[i](e)) })
			results <- dialOutcome{i, res, ended(i, err)}
		}()
	}
	var errs []error
	for n := 0; n < len(ds); n++ {
		r := <-results
		if r.err != nil {
			errs = append(errs, r.err)
			if saidNo(r.err) { // the call reached them: those not reached are called no more
				for j, cancel := range cancels {
					select {
					case <-rang[j]:
					default:
						cancel()
					}
				}
			}
			continue
		}
		for j, cancel := range cancels { // answered here: the others stop ringing
			if j != r.i {
				cancel()
			}
		}
		go hangUpLate(results, len(ds)-n-1)
		target := PeerAddr(ds[r.i].Host, ds[r.i].Port)
		log.Printf("[p2p] answered on %s of %d devices", target, len(ds))
		return talk(ctx, r.res, target, ev)
	}
	err := worst(errs)
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	failed(err, first, ev)
	return err
}

// dialOutcome is how the dial of a person's device i (DialAll's) ended.
type dialOutcome struct {
	i   int
	res dialResult
	err error
}

// hangUpLate hangs up those of the left dials that came up all the same,
// another having answered first.
func hangUpLate(results <-chan dialOutcome, left int) {
	for range left {
		if o := <-results; o.err == nil {
			o.res.stop()
		}
	}
}

// worst is why no device took the call: declined, busy, unanswered, the
// versions, not reached, else the last reason.
func worst(errs []error) error {
	var incompatible *tcp.IncompatibleError
	for _, want := range []func(error) bool{
		func(e error) bool { return errors.Is(e, tcp.ErrDeclined) },
		func(e error) bool { return errors.Is(e, tcp.ErrPeerBusy) },
		func(e error) bool { return saidNo(e) }, // unanswered
		func(e error) bool { return errors.As(e, &incompatible) },
		func(e error) bool { return errors.Is(e, errNotThere) },
	} {
		for _, e := range errs {
			if want(e) {
				return e
			}
		}
	}
	return errs[len(errs)-1]
}

// connect dials d until it answers, or wakeFor has passed with it not
// reached (errNotThere); not taken there (busy, declined, unanswered) or
// other versions: at once.
func (c *Calls) connect(ctx context.Context, d contacts.Device, ev func(DialEvent)) (dialResult, error) {
	began := time.Now()
	target := PeerAddr(d.Host, d.Port)
	for attempt := 1; ; attempt++ {
		// One call to the user: its tries are not shown (a mesh route is
		// often found only on the second).
		ev(DialEvent{Step: DialCalling, Target: target, Attempt: 1})
		res, err := c.dial(ctx, d.Host, d.Port, func() { ev(DialEvent{Step: DialRingingThere, Target: target}) })
		if err != nil {
			return dialResult{}, err
		}
		if res.err == nil {
			return res, nil
		}
		var incompatible *tcp.IncompatibleError
		if errors.As(res.err, &incompatible) || NotTaken(res.err) {
			return dialResult{}, res.err
		}
		log.Printf("[p2p] dial %s failed: %v", target, res.err)
		if time.Since(began) >= wakeFor {
			return dialResult{}, errNotThere
		}
		wait := min(time.Duration(attempt)*retryStep, wakeGap)
		select {
		case <-ctx.Done():
			return dialResult{}, ctx.Err()
		case <-time.After(wait):
		}
	}
}

// failed tells the screen why a call made did not come about: the versions
// cannot talk, or it could not be reached; not taken there or given up by
// us, nothing (the home screen at once).
func failed(err error, target string, ev func(DialEvent)) {
	var incompatible *tcp.IncompatibleError
	switch {
	case errors.As(err, &incompatible):
		ev(DialEvent{Step: DialIncompatible, Target: target, Err: err})
	case NotTaken(err), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
	default:
		ev(DialEvent{Step: DialFailed, Target: target, Err: err})
	}
}

// talk is a call answered, until either side hangs up, it drops or ctx
// ends.
func talk(ctx context.Context, res dialResult, target string, ev func(DialEvent)) error {
	ev(DialEvent{Step: DialConnected, Target: target})
	log.Printf("[p2p] dial established to %s", target)
	select {
	case <-ctx.Done():
	case <-res.done:
	}
	res.stop()
	log.Printf("[p2p] the call with %s is over", target)
	return nil
}

// Redial calls host (an address on the command line) and dials again
// while the line drops, until either side hangs up, the call is not taken,
// or ctx ends.
func (c *Calls) Redial(ctx context.Context, host string, port int, ev func(DialEvent)) error {
	target := PeerAddr(host, port)
	delay := redialFirst
	for attempt := 1; ; attempt++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		ev(DialEvent{Step: DialCalling, Target: target, Attempt: attempt})
		res, err := c.dial(ctx, host, port, func() { ev(DialEvent{Step: DialRingingThere, Target: target}) })
		if err != nil {
			return err
		}
		if res.err == nil {
			ev(DialEvent{Step: DialConnected, Target: target})
			log.Printf("[p2p] dial established to %s", target)
			delay, attempt = redialFirst, 0
			select {
			case <-ctx.Done():
				res.stop()
				return ctx.Err()
			case <-res.done:
				res.stop()
			}
			if res.hungUp() { // hung up, not lost: no redial
				log.Printf("[p2p] %s hung up: the call is over", target)
				return nil
			}
			log.Printf("[p2p] connection to %s lost", target)
			ev(DialEvent{Step: DialLost, Target: target})
			continue
		}
		var incompatible *tcp.IncompatibleError
		switch {
		case errors.As(res.err, &incompatible): // redialing cannot help until one side is updated
			log.Printf("[p2p] %s: %v", target, res.err)
			ev(DialEvent{Step: DialIncompatible, Target: target, Err: res.err})
			return res.err
		case errors.Is(res.err, tcp.ErrDeclined), errors.Is(res.err, tcp.ErrNoAnswer): // not taken: no redial
			log.Printf("[p2p] %s: %v", target, res.err)
			return res.err
		case errors.Is(res.err, tcp.ErrPeerBusy):
			log.Printf("[p2p] %s is busy with another call", target)
			ev(DialEvent{Step: DialBusy, Target: target, Attempt: attempt, Retry: delay})
		default:
			log.Printf("[p2p] dial failed: %v", res.err)
			ev(DialEvent{Step: DialFailed, Target: target, Attempt: attempt, Retry: delay, Err: res.err})
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
		delay = min(2*delay, redialMost)
	}
}

// PeerAddr is a peer as shown and as typed: its address, bracketed with
// the port when the port is not Say's.
func PeerAddr(host string, port int) string {
	plain := strings.Trim(strings.TrimSpace(host), "[]")
	if plain == "" {
		return "<address>"
	}
	if port > 0 && port != network.DefaultListenPort {
		if strings.Contains(plain, ":") {
			return fmt.Sprintf("[%s]:%d", plain, port)
		}
		return fmt.Sprintf("%s:%d", plain, port)
	}
	return plain
}

// pathEvery is how often the call's way is looked at (a test's own).
var pathEvery = time.Second

// showPeerPath shows next to the ping which way the call goes, P2P or
// through Yggdrasil, until the media session ends. A direct link comes and
// goes during a call, so it is looked at every second.
func showPeerPath(t network.Transport, peer string, done <-chan struct{}, every time.Duration) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	last := ""
	for {
		path := callstate.PathMesh
		if t.IsDirectPeer(peer) {
			path = callstate.PathDirect
		}
		if path != last {
			log.Printf("[p2p] the call goes %s to %s", path, peer)
			last = path
		}
		callstate.UpdatePeerPath(path)
		select {
		case <-done:
			callstate.UpdatePeerPath("")
			return
		case <-tick.C:
		}
	}
}
