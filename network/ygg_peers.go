package network

// Yggdrasil's peers and the clock, logged as they change, in every build: a
// call that stops hearing its peer tells whether our side lost its links.

import (
	"encoding/hex"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"

	"github.com/yggdrasil-network/yggdrasil-go/src/core"
)

// peersEvery is how often the peers are looked at; a tick that took over
// three of them is the clock jumping.
const peersEvery = 2 * time.Second

// watchPeers logs the node's peers (peers: core.Core.GetPeers) as they
// change, at each tick: added, up, down, gone, with their latency and last
// error, and the root of the tree we are in (it changes when the network
// reorganises, and routes with it). It also logs when the clock jumps: the
// system slept or the process stalled; the peers are then called again at
// once (retry: core.Core.RetryPeersNow): their links died meanwhile (a phone
// woken by a call's push), and the core's own retry waits a while longer
// after each failure, up to a minute: the call lost.
func watchPeers(peers func() []core.PeerInfo, retry func(), ticks <-chan time.Time, stop <-chan struct{}) {
	type state struct {
		up      bool
		latency time.Duration
		err     string
		root    string
	}
	prev := map[string]state{}
	last := time.Now()
	for {
		select {
		case <-stop:
			return
		case now := <-ticks:
			if jump := now.Sub(last); jump > 3*peersEvery {
				log.Printf("[clock] %v passed in a %v tick (the system slept or the process stalled): the peers called again", jump.Round(time.Millisecond), peersEvery)
				retry()
			}
			last = now
			cur := map[string]state{}
			for _, p := range peers() {
				s := state{up: p.Up, latency: p.Latency, root: short(p.Root)}
				if p.LastError != nil {
					s.err = p.LastError.Error()
				}
				cur[p.URI] = s
			}
			var changes []string
			for uri, s := range cur {
				o, had := prev[uri]
				switch {
				case !had:
					changes = append(changes, fmt.Sprintf("+%s up=%v %v", uri, s.up, s.latency.Round(time.Millisecond)))
				case o.up != s.up:
					line := fmt.Sprintf("%s up %v→%v %v", uri, o.up, s.up, s.latency.Round(time.Millisecond))
					if !s.up && s.err != "" {
						line += " (" + s.err + ")"
					}
					changes = append(changes, line)
				case s.up && o.root != s.root:
					changes = append(changes, fmt.Sprintf("%s root %s→%s", uri, o.root, s.root))
				}
			}
			for uri, o := range prev {
				if _, ok := cur[uri]; !ok {
					line := "-" + uri
					if o.err != "" {
						line += " (" + o.err + ")"
					}
					changes = append(changes, line)
				}
			}
			if len(changes) > 0 {
				sort.Strings(changes)
				up := 0
				for _, s := range cur {
					if s.up {
						up++
					}
				}
				log.Printf("[ygg] peers %d up of %d: %s", up, len(cur), strings.Join(changes, "; "))
			}
			prev = cur
		}
	}
}

func short(key []byte) string {
	if len(key) < 4 {
		return "-"
	}
	return hex.EncodeToString(key[:4])
}
