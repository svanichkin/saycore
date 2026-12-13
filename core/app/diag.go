package app

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/svanichkin/saycore/network/relay"
)

// How Say is connected, as it is now: the node's peers (none: no one can be
// called, the relay neither), the relay (it answers: it can wake a phone),
// and on a phone its registration to be woken for calls. Kept all the time,
// told as it changes; the settings' diagnostics show it, and ask the relay
// again as they are opened.

const (
	relayTimeout = 25 * time.Second // the relay's answer, as a wake's (its work, a phone's seconds, included)
	relayRetry   = 30 * time.Second // it did not answer: asked again after this
	relayAgain   = 2 * time.Minute  // it answered: asked whether it still does after this
)

// SetPeers is how many peers the node has now, told as often as it is
// looked at. With none we are off the network: every device is shown not
// there, and what the devices and the relay answered before counts no more.
// Back on it, they are asked at once.
func (a *App) SetPeers(n int) {
	a.mu.Lock()
	was := a.peers
	a.peers = n
	if n == 0 && was != 0 {
		a.relay, a.relayAt = 0, time.Time{}
		a.relayCheck++ // one going on counts no more
		a.phonesAt = time.Time{}
		clear(a.online)
		clear(a.asked)
	}
	a.mu.Unlock()
	if n == was {
		return
	}
	a.changed()
	if was <= 0 {
		a.askPresenceSoon()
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
	self := a.store.Snapshot().Self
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
		if dial != nil && self != "" {
			err = relayAnswers(ctx, dial, self)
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

// checkRelaySoon asks the relay when its last answer is old (with each
// round of who is online).
func (a *App) checkRelaySoon() {
	a.mu.Lock()
	every := relayRetry
	if a.relay > 0 {
		every = relayAgain
	}
	due := a.relayDial != nil && !a.phonesAsking && time.Since(a.relayAt) >= every
	a.mu.Unlock()
	if due {
		a.CheckDiag()
	}
}

// relayAnswers asks the relay until it answers or ctx ends: a dial lost on
// the way tells nothing yet.
func relayAnswers(ctx context.Context, dial relay.DialFunc, self string) error {
	for {
		_, err := which(ctx, dial, self, []string{self})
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

// answered reports whether the relay is there: a refusal (asked a moment
// ago) is an answer too.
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
