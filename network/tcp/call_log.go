package tcp

import (
	"sync/atomic"
	"time"
)

// CallRecord is a call as it ended, for the history: the peer's address,
// whether it called us, whether the call was taken, when it began (rang,
// or was taken) and how long it went once taken.
type CallRecord struct {
	Host     string
	Incoming bool
	Answered bool
	At       time.Time
	Duration time.Duration
}

var callLog atomic.Pointer[func(CallRecord)]

// SetCallLog tells f of every call that came in (taken, declined, missed,
// or while we were in another) and of every call we made that was taken,
// as it ends (nil: none). One we made that was not taken is the caller's
// to tell: it knows the devices it rang, and which of them did not answer
// because another did.
func SetCallLog(f func(CallRecord)) {
	if f == nil {
		callLog.Store(nil)
		return
	}
	callLog.Store(&f)
}

// logCall tells the call log of r, aside: writing it waits for nothing of
// the call's.
func logCall(r CallRecord) {
	if f := callLog.Load(); f != nil {
		go (*f)(r)
	}
}
