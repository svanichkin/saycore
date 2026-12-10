package home

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"

	"github.com/svanichkin/saycore/core/menu"
	"github.com/svanichkin/saycore/lang"
	"github.com/svanichkin/saycore/network/relay"
)

// Diagnostics: the settings' lines of how Say is connected, asked again
// each time they are opened, the network (this node up) and the relay (it
// answers) at once; on a phone its registration to be woken for calls (as
// the app last told it). A line's dot: green yes, red no, grey being asked.
// The relay's shows at once what it last said (asked here before, or by
// the presence's round: which devices are phones), until it answers again.

// The checks' waits: the network's; the relay's as a wake's (its work, a
// phone's seconds, included).
const (
	diagTimeout      = 10 * time.Second
	diagRelayTimeout = 25 * time.Second
)

type diagState struct {
	mu         sync.Mutex
	net, relay int // 0 being asked, 1 yes, -1 no
	relayWas   int // what the relay last said (1 answered, -1 not, 0 not asked yet)
	push       int // 0 not registered here (a computer), 1 yes, -1 no
	check      int // the checks begun: only the last one's answers count
	netCheck   func(ctx context.Context) error
}

// SetNetCheck is how the network is checked (the node up within ctx).
func (a *App) SetNetCheck(f func(ctx context.Context) error) {
	a.diag.mu.Lock()
	a.diag.netCheck = f
	a.diag.mu.Unlock()
}

// noteRelay records that the relay answered (or not) to a question of
// presence: shown as the diagnostics open, before their own answer.
func (a *App) noteRelay(answered bool) {
	a.diag.mu.Lock()
	a.diag.relayWas = 1
	if !answered {
		a.diag.relayWas = -1
	}
	a.diag.mu.Unlock()
}

// NotePush records the phone's registration with the relay (nil: done).
func (a *App) NotePush(err error) {
	a.diag.mu.Lock()
	a.diag.push = 1
	if err != nil {
		a.diag.push = -1
	}
	a.diag.mu.Unlock()
	menu.Refresh()
}

func (a *App) diagItem() menu.Item {
	return menu.Item{Key: "diag", Text: lang.T(lang.HomeDiag), Open: a.diagMenu, Enter: a.checkDiag}
}

// checkDiag asks again, aside: the network and the relay at once (the
// relay is reached through the network, so a relay answering tells it up
// too: a network not checked yet turns green with it).
func (a *App) checkDiag() {
	a.diag.mu.Lock()
	a.diag.net, a.diag.relay = 0, a.diag.relayWas
	a.diag.check++
	this := a.diag.check
	check := a.diag.netCheck
	a.diag.mu.Unlock()
	a.mu.Lock()
	dial := a.relayDial
	a.mu.Unlock()
	self := a.store.Snapshot().Self
	set := func(v *int, err error) {
		a.diag.mu.Lock()
		if a.diag.check != this { // opened again meanwhile
			a.diag.mu.Unlock()
			return
		}
		*v = 1
		if err != nil {
			*v = -1
		}
		if v == &a.diag.relay {
			a.diag.relayWas = *v
			if err == nil && a.diag.net == 0 { // reached through the network: it is up
				a.diag.net = 1
			}
		}
		a.diag.mu.Unlock()
		menu.Refresh()
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), diagTimeout)
		defer cancel()
		var err error = context.DeadlineExceeded
		if check != nil {
			err = check(ctx)
		}
		if err != nil {
			log.Printf("[diag] the network: %v", err)
		}
		set(&a.diag.net, err)
	}()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), diagRelayTimeout)
		defer cancel()
		start := time.Now()
		var err error = relay.ErrUnavailable
		if dial != nil && self != "" {
			err = relayAnswers(ctx, dial, self)
		}
		if err != nil {
			log.Printf("[diag] the relay (%v): %v", time.Since(start).Round(time.Millisecond), err)
		}
		set(&a.diag.relay, err)
	}()
}

// relayAnswers asks the relay until it answers or ctx ends: a dial lost on
// the way tells nothing yet. A refusal (asked a moment ago, at the start or
// by these lines opened before) is an answer too.
func relayAnswers(ctx context.Context, dial relay.DialFunc, self string) error {
	for {
		_, err := relay.Which(ctx, dial, self, []string{self})
		var refused relay.Refused
		if err == nil || errors.As(err, &refused) {
			return nil
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(time.Second):
		}
		if errors.Is(err, relay.ErrUnavailable) {
			return err
		}
	}
}

// diagMenu: the lines as they are.
func (a *App) diagMenu() []menu.Item {
	a.diag.mu.Lock()
	net, rel, push := a.diag.net, a.diag.relay, a.diag.push
	a.diag.mu.Unlock()
	line := func(key string, text lang.Key, v int) menu.Item { // a dot: green yes, red no, grey being asked
		return menu.Item{Key: key, Text: lang.T(text), Online: v > 0, Offline: v < 0, Asking: v == 0}
	}
	items := []menu.Item{line("net", lang.HomeDiagNet, net), line("relay", lang.HomeDiagRelay, rel)}
	if push != 0 {
		items = append(items, line("push", lang.HomeDiagPush, push))
	}
	return append(items, menu.BackItem(), menu.CloseItem())
}
