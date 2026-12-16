package app

import (
	"log"
	"time"

	"github.com/svanichkin/saycore/contacts"
	"github.com/svanichkin/saycore/network/tcp"
)

// The history of calls (contacts.WriteCall): the calls that came in and
// those made that were taken, as network/tcp tells of them; a call made
// that was not taken, a file for each device rung.

// History is the history of calls, the newest first.
func (a *App) History() []contacts.Call { return contacts.ReadCalls(a.store.HistoryDir()) }

// listenCalls writes the calls network/tcp tells of into the history.
func (a *App) listenCalls() {
	tcp.SetCallLog(func(r tcp.CallRecord) {
		a.writeCall(r.Host, r.Incoming, r.Answered, r.At, r.Duration)
	})
}

// notTaken writes a call made to the devices ds at, not taken, into the
// history.
func (a *App) notTaken(ds []contacts.Device, at time.Time) {
	for _, d := range ds {
		a.writeCall(d.Host, false, false, at, 0)
	}
}

// writeCall writes a call with host into the history: who called whom by
// our address.
func (a *App) writeCall(host string, incoming, answered bool, at time.Time, d time.Duration) {
	self := a.store.Snapshot().Self
	c := contacts.Call{Peer: host, From: self, To: host, At: at, Duration: d, Answered: answered}
	if incoming {
		c.From, c.To = host, self
	}
	if _, err := contacts.WriteCall(a.store.HistoryDir(), c); err != nil {
		log.Printf("[history] %s: %v", host, err)
		return
	}
	a.changed()
}
