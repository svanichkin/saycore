package app

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/svanichkin/saycore/network/relay"
	"github.com/svanichkin/saycore/network/tcp"
)

// How Say is connected, as it is now: the node's peers (none: no one can be
// called, the relay neither), the relay (it answers: it can wake a phone),
// and on a phone its registration to be woken for calls. Kept all the time,
// told as it changes; the settings' diagnostics show it, and ask the relay
// again as they are opened. Of the people in the book nothing is asked and
// nothing known: whether one is there shows only in a call to them.

const (
	relayTimeout = 25 * time.Second // the relay's answer, as a wake's (its work, a phone's seconds, included)
	relayRetry   = 30 * time.Second // it did not answer: asked again after this
	relayAgain   = 2 * time.Minute  // it answered: asked whether it still does after this
	relayLook    = 5 * time.Second  // whether it is to be asked now, looked at this often
)

var ping = relay.Ping // asks the relay (a test's own relay)

// SetRelayDial is how the relay is reached, once the node is up.
func (a *App) SetRelayDial(dial relay.DialFunc) {
	a.mu.Lock()
	a.relayDial = dial
	a.mu.Unlock()
}

// WatchRelay asks the relay now and then whether it is there, while no call
// is on, until ctx ends.
func (a *App) WatchRelay(ctx context.Context) {
	tick := time.NewTicker(relayLook)
	defer tick.Stop()
	for {
		if !tcp.InCall() {
			a.checkRelaySoon()
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// SetPeers is how many peers the node has now, told as often as it is
// looked at. With none we are off the network: no one can be called, and
// what the relay answered before counts no more.
func (a *App) SetPeers(n int) {
	a.mu.Lock()
	was := a.peers
	a.peers = n
	if n == 0 && was != 0 {
		a.relay, a.relayAt = 0, time.Time{}
		a.relayCheck++ // one going on counts no more
	}
	a.mu.Unlock()
	if n != was {
		a.changed()
	}
}

// Peers is how many peers the node has (none: off the network).
func (a *App) Peers() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return max(a.peers, 0)
}

// cutOff: the node has no peers (a.mu held).
func (a *App) cutOff() bool { return a.peers == 0 }

// noteRelay records that the relay answered (or not).
func (a *App) noteRelay(answered bool) {
	a.mu.Lock()
	if a.cutOff() { // asked before the network was lost
		a.mu.Unlock()
		return
	}
	was := a.relay
	a.relay, a.relayAt = 1, time.Now()
	if !answered {
		a.relay = -1
	}
	news := a.relay != was
	a.mu.Unlock()
	if news {
		a.changed()
	}
}

// NotePush records the phone's registration with the relay (nil: done).
func (a *App) NotePush(err error) {
	a.mu.Lock()
	a.push = 1
	if err != nil {
		a.push = -1
	}
	a.mu.Unlock()
	a.changed()
}

// CheckDiag asks the relay again, aside; until it answers, what it said
// last stands. In a build with no relay nothing is asked.
func (a *App) CheckDiag() {
	a.mu.Lock()
	if a.cutOff() || !relay.There() {
		a.mu.Unlock()
		return
	}
	a.relayAt = time.Now()
	a.relayCheck++
	this := a.relayCheck
	dial := a.relayDial
	a.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), relayTimeout)
		defer cancel()
		start := time.Now()
		var err error = relay.ErrUnavailable
		if dial != nil {
			err = relayAnswers(ctx, dial)
		}
		if err != nil {
			log.Printf("[diag] the relay (%v): %v", time.Since(start).Round(time.Millisecond), err)
		}
		a.mu.Lock()
		last := a.relayCheck == this
		a.mu.Unlock()
		if last { // not asked again meanwhile, nor the network lost
			a.noteRelay(err == nil)
		}
	}()
}

// checkRelaySoon asks the relay when its last answer is old.
func (a *App) checkRelaySoon() {
	a.mu.Lock()
	every := relayRetry
	if a.relay > 0 {
		every = relayAgain
	}
	due := a.relayDial != nil && time.Since(a.relayAt) >= every
	a.mu.Unlock()
	if due {
		a.CheckDiag()
	}
}

// relayAnswers asks the relay until it answers or ctx ends: a dial lost on
// the way tells nothing yet.
func relayAnswers(ctx context.Context, dial relay.DialFunc) error {
	for {
		err := ping(ctx, dial)
		if answered(err) {
			return nil
		}
		if errors.Is(err, relay.ErrUnavailable) { // this build cannot ask
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(time.Second):
		}
	}
}

// answered reports whether the relay is there: a refusal (one before ping
// knows no such op) is an answer too.
func answered(err error) bool {
	var refused relay.Refused
	return err == nil || errors.As(err, &refused)
}

// Diag is how Say is connected now: the relay (1 answers, -1 not, 0 being
// asked), a phone's registration to be woken (0: not registered here, a
// computer). Peers tells the network.
func (a *App) Diag() (relay, push int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cutOff() {
		return -1, a.push
	}
	return a.relay, a.push
}
