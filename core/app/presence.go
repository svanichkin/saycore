package app

import (
	"context"
	"errors"
	"log"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/svanichkin/saycore/contacts"
	"github.com/svanichkin/saycore/network/relay"
	"github.com/svanichkin/saycore/network/tcp"
)

// Who is online: every device in the contacts (but this one) is asked
// whether Say runs there (tcp.Probe: PING, no call) now and then,
// while no call is on; the people with one that answers have a green dot
// in the list, and so have their devices to call; each as soon as it
// answers. A mesh peer cannot tell us it came up, so asking is the only way
// to know. Phones asleep do not answer: the relay, asked about each device
// at Say's start and again every phonesAgain, tells which it wakes, and
// those are green (a call wakes them first), at the next start at once,
// while the relay answers; one it no longer wakes (a phone's address
// changed) is not. Red is
// one asked that did not answer and is no such phone, or any while we are
// off the network ourselves (diag.go); until that is known it is grey, and
// may be called.

const (
	presenceEvery   = 30 * time.Second // between two rounds
	PresenceTimeout = 5 * time.Second  // a device that has not answered by then is not there
	presenceAtOnce  = 32               // devices asked at the same time (one not there is a few packets, and holds its place until the timeout)
	// For presenceStartup after Say starts, the rounds come every
	// presenceStartEvery: the mesh is still finding its routes, and a device
	// not reached at once turns green seconds later, not 30. Each is given
	// longer to answer then: a first connection takes some 5 s, at times 10.
	presenceStartEvery   = 5 * time.Second
	presenceStartTimeout = 10 * time.Second
	// The relay is asked once about each device (whether it is a phone it
	// wakes); after no answer, again phonesRetry later (it lets an address
	// ask once in 10 s, and the ask costs work; at Say's start the mesh may
	// have no route to it yet, and a call then must know).
	phonesRetry   = 15 * time.Second
	phonesTimeout = 20 * time.Second
	// phonesAgain: what the relay answered about a device is asked again
	// this much later, Say running on (a phone's registration gone).
	phonesAgain = time.Hour
	// wakeAsk bounds asking the relay as a call to an unknown device begins.
	wakeAsk = 8 * time.Second
)

var (
	presenceStartup = time.Minute // (a test's own: Say long started)
	which           = relay.Which // asks the relay (a test's own relay)
)

// WatchPresence asks round after round until ctx ends (probe: whether Say
// answers at host:port within wait).
func (a *App) WatchPresence(ctx context.Context, probe func(host string, port int, wait time.Duration) bool) {
	t := time.NewTimer(0) // at once: as soon as the node is up
	defer t.Stop()
	started := time.Now()
	a.mu.Lock()
	a.presenceFrom = started
	a.mu.Unlock()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-a.presenceKick: // the contacts came or changed
			t.Stop() // nothing stale is received after it (Go 1.23's timers)
		}
		if !tcp.InCall() && !a.offNetwork() {
			wait := PresenceTimeout
			if time.Since(started) < presenceStartup {
				wait = presenceStartTimeout
			}
			a.AskPresence(func(host string, port int) bool { return probe(host, port, wait) })
		}
		if time.Since(started) < presenceStartup {
			t.Reset(presenceStartEvery) // the mesh finds its routes: ask again soon
		} else {
			t.Reset(presenceEvery)
		}
	}
}

// askPresenceSoon makes watchPresence ask now: at start the first round
// came before the contacts were read, and the dots waited 30 s.
func (a *App) askPresenceSoon() {
	select {
	case a.presenceKick <- struct{}{}:
	default:
	}
}

// AskPresence asks every device once, and keeps and shows each one's answer
// as it comes, not waiting for the others; it returns when all have been
// asked (the relay goes on alongside).
func (a *App) AskPresence(probe func(host string, port int) bool) {
	sn := a.store.Snapshot()
	seen := map[string]bool{}
	var devs []contacts.Device
	for _, p := range sn.All {
		for _, d := range p.Devices {
			if d.Host == "" || d.Host == sn.Self || seen[d.Host] {
				continue
			}
			seen[d.Host] = true // its port: DefaultPort when the card names none
			devs = append(devs, d)
		}
	}
	a.mu.Lock()
	for _, m := range []map[string]bool{a.online, a.asked} { // devices no longer in the book
		for h := range m {
			if !seen[h] {
				delete(m, h)
			}
		}
	}
	a.mu.Unlock()
	a.askPhones(sn.Self, devs)
	a.checkRelaySoon()
	var wg sync.WaitGroup
	slots := make(chan struct{}, presenceAtOnce)
	for _, d := range devs {
		wg.Add(1)
		go func(d contacts.Device) {
			defer wg.Done()
			slots <- struct{}{}
			ok := probe(d.Host, d.Port)
			<-slots
			a.noteAnswer(d.Host, ok)
		}(d)
	}
	wg.Wait()
}

// noteAnswer keeps whether the device answered; the menu is drawn again
// when that is news.
func (a *App) noteAnswer(host string, ok bool) {
	a.mu.Lock()
	if a.cutOff() { // asked before the network was lost: our loss, not its
		a.mu.Unlock()
		return
	}
	news := !a.asked[host] || a.online[host] != ok
	if a.asked == nil {
		a.asked = map[string]bool{}
	}
	if a.online == nil {
		a.online = map[string]bool{}
	}
	a.asked[host], a.online[host] = true, ok
	a.mu.Unlock()
	if news {
		a.changed()
	}
}

// askPhones asks the relay, alongside the round, about the devices it was
// not asked about yet: which are phones it wakes. Its answer is kept and
// shown as it comes; with none, they are taken for no phones until it is
// asked again.
func (a *App) askPhones(self string, devs []contacts.Device) {
	a.mu.Lock()
	dial := a.relayDial
	var hosts []string
	for _, d := range devs {
		if !a.phoneKnownLocked(d.Host) {
			hosts = append(hosts, d.Host)
		}
	}
	starting := time.Since(a.presenceFrom) < presenceStartup
	due := dial != nil && self != "" && len(hosts) > 0 && !a.phonesAsking && time.Since(a.phonesAt) >= phonesRetry
	if due {
		a.phonesAt, a.phonesAsking = time.Now(), true
	}
	a.mu.Unlock()
	if !due {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), phonesTimeout)
		defer cancel()
		reached := false
		got, err := which(ctx, func(host string, port int) (net.Conn, error) {
			c, err := dial(host, port)
			reached = err == nil
			return c, err
		}, self, hosts)
		if !errors.Is(err, relay.ErrUnavailable) && (answered(err) || reached || !starting) {
			a.noteRelay(answered(err)) // (not reached as Say starts: no route yet, it tells nothing)
		}
		m := map[string]bool{}
		if err == nil {
			for _, h := range hosts {
				m[h] = false
			}
			for _, h := range got {
				m[h] = true
			}
		} else if !errors.Is(err, relay.ErrUnavailable) {
			log.Printf("[relay] which: %v", err)
		}
		a.notePhones(m)
		a.mu.Lock()
		a.phonesAsking = false
		if err == nil || !reached {
			a.phonesAt = time.Time{} // answered: a device added later is asked at once; not reached: it was asked nothing yet
		}
		if a.phonesTried == nil {
			a.phonesTried = map[string]bool{}
		}
		if err == nil || !starting { // as Say starts the mesh may have no route to the relay yet: that tells nothing
			for _, h := range hosts {
				a.phonesTried[h] = true
			}
		}
		a.mu.Unlock()
		a.changed()
	}()
}

// setRelayDial is how the relay is reached, once the node is up.
func (a *App) SetRelayDial(dial relay.DialFunc) {
	a.mu.Lock()
	a.relayDial = dial
	a.mu.Unlock()
}

// offNetwork reports whether the node has no peers.
func (a *App) offNetwork() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cutOff()
}

// DeviceOnline reports whether the device's Say answered last time, or it
// is a phone the relay wakes: green either way, and called. None is while
// we are off the network, nor a phone asleep while the relay does not answer.
func (a *App) DeviceOnline(host string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return !a.cutOff() && (a.online[host] || a.phones[host] && a.relay >= 0)
}

// Answered reports whether the device at host answered the last time it
// was asked (its Say running then: a phone's maybe still).
func (a *App) Answered(host string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.online[host]
}

// DeviceOffline reports whether the device was asked and did not answer,
// and is no phone to wake (the relay asked about it, if there is one): it
// is not called; nor is any while we are off the network, or a phone asleep
// while the relay does not answer. One neither online nor offline is still
// being asked, and may be.
func (a *App) DeviceOffline(host string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch {
	case a.cutOff():
		return true
	case a.online[host]:
		return false
	case a.phones[host]:
		return a.relay < 0
	}
	return a.asked[host] && (a.relayDial == nil || a.phonesTried[host])
}

// ToWake reports which of the devices are phones: woken by the relay before
// they are called (and dialled while they wake), seen online or not (iOS
// stops a phone's Say soon after it leaves the screen, and it is still seen
// a while: its call never rang; one awake takes the wake's call and the
// call itself as one). The ones the
// relay was not asked about yet (Say just started, the mesh not yet routed
// to the relay) are asked now, at once; with no answer, they are woken all
// the same: a phone not woken never answers, and a computer's Say is only
// dialled longer.
func (a *App) ToWake(ctx context.Context, ds []contacts.Device) []bool {
	wake := make([]bool, len(ds))
	var ask []string
	a.mu.Lock()
	dial := a.relayDial
	for i, d := range ds {
		h := d.Host
		switch {
		case a.phones[h]: // seen there or not: a phone in the background is still seen a while, asleep
			wake[i] = true
		case a.online[h]:
		case a.phoneKnownLocked(h) || dial == nil:
			wake[i] = a.phones[h]
		default:
			ask = append(ask, h)
		}
	}
	a.mu.Unlock()
	if len(ask) == 0 {
		return wake
	}
	ctx, cancel := context.WithTimeout(ctx, wakeAsk)
	defer cancel()
	got, err := which(ctx, dial, a.store.Snapshot().Self, ask)
	if errors.Is(err, relay.ErrUnavailable) {
		return wake
	}
	phones := map[string]bool{}
	if err != nil {
		log.Printf("[relay] which %s: %v; woken all the same", strings.Join(ask, ", "), err)
	} else {
		a.noteRelay(true)
		for _, h := range ask {
			phones[h] = false
		}
		for _, h := range got {
			phones[h] = true
		}
		a.notePhones(phones)
	}
	for i, d := range ds {
		if slices.Contains(ask, d.Host) {
			wake[i] = err != nil || phones[d.Host]
		}
	}
	return wake
}

// phoneKnownLocked: the relay answered about host less than phonesAgain ago.
func (a *App) phoneKnownLocked(host string) bool {
	at, ok := a.phonesKnown[host]
	return ok && time.Since(at) < phonesAgain
}

// notePhones keeps what the relay answered: true for a phone it wakes; for
// the next start too.
func (a *App) notePhones(ph map[string]bool) (changed bool) {
	a.store.SetPhones(ph)
	a.mu.Lock()
	defer a.mu.Unlock()
	for h, phone := range ph {
		if a.phonesKnown == nil {
			a.phonesKnown = map[string]time.Time{}
		}
		a.phonesKnown[h] = time.Now()
		if phone {
			if a.phones == nil {
				a.phones = map[string]bool{}
			}
			changed = changed || !a.phones[h]
			a.phones[h] = true
		} else if a.phones[h] { // known from a start before, and no more
			changed = true
			delete(a.phones, h)
		}
	}
	return changed
}

// PersonOffline reports whether the person has devices (but this one) and
// none of them is there.
func (a *App) PersonOffline(p *contacts.Person, self string) bool {
	if p == nil {
		return false
	}
	has := false
	for _, d := range p.Devices {
		if d.Host == self {
			continue
		}
		if !a.DeviceOffline(d.Host) {
			return false
		}
		has = true
	}
	return has
}

// PersonAsking reports whether the person has devices (but this one), none
// online, and it is not known of all of them that they are not.
func (a *App) PersonAsking(p *contacts.Person, self string) bool {
	return p != nil && slices.ContainsFunc(p.Devices, func(d contacts.Device) bool { return d.Host != self }) &&
		!a.PersonOnline(p, self) && !a.PersonOffline(p, self)
}

// PersonOnline reports whether any of the person's devices (but this one)
// answered last time.
func (a *App) PersonOnline(p *contacts.Person, self string) bool {
	if p == nil {
		return false
	}
	for _, d := range p.Devices {
		if d.Host != self && a.DeviceOnline(d.Host) {
			return true
		}
	}
	return false
}
