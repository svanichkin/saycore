package tcp

import (
	"testing"
	"time"
)

// The call log hears of a call aside; with none set, nothing.
func TestCallLog(t *testing.T) {
	got := make(chan CallRecord, 1)
	SetCallLog(func(r CallRecord) { got <- r })
	t.Cleanup(func() { SetCallLog(nil) })
	logCall(CallRecord{Host: "200::1", Incoming: true})
	select {
	case r := <-got:
		if r.Host != "200::1" || !r.Incoming {
			t.Fatalf("heard %+v", r)
		}
	case <-time.After(time.Second):
		t.Fatal("not heard")
	}
	SetCallLog(nil)
	logCall(CallRecord{Host: "200::2"})
}
