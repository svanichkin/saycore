package udp

import (
	"testing"
	"time"
)

// The rate's every turn: nothing told; silence; a link over (a cut, its
// series); loss; a queue that holds it; a rise near the capacity found,
// and past it; a queue growing; the window of what went.
func TestRateCtlTurns(t *testing.T) {
	c := newRateCtl()
	start := c.rate
	c.report(time.Second, rateReport{none: true})
	if c.rate != start {
		t.Fatal("changed by nothing told")
	}
	for s := range 20 {
		c.spent(time.Duration(s)*100*time.Millisecond, 20000)
	}
	at := 10 * time.Second
	c.report(at, rateReport{none: true, silent: true})
	if c.rate >= start || c.why == "" {
		t.Fatalf("silence: %v %q", c.rate, c.why)
	}
	at += 5 * time.Second
	for s := range 10 {
		c.spent(at-time.Second+time.Duration(s)*100*time.Millisecond, 20000)
	}
	c.rate = 2000
	before := c.rate
	c.report(at, rateReport{queue: time.Second, bytes1s: 100, newestAt: at - 100*time.Millisecond})
	if c.rate >= before || c.capacity == 0 {
		t.Fatalf("over: %v", c.rate)
	}
	at += 6 * time.Second
	c.rate = 2000
	before = c.rate
	c.report(at, rateReport{loss1s: 0.3, bytes1s: 10000, newestAt: at})
	if c.rate >= before {
		t.Fatal("loss: no cut")
	}
	c.report(at+100*time.Millisecond, rateReport{loss1s: 0.3, newestAt: at}) // a cut a second at most
	at += 2 * time.Second
	before = c.rate
	c.report(at, rateReport{loss1s: 0.06, bytes1s: 10000, newestAt: at}) // held
	if c.rate != before {
		t.Fatal("light loss moved the rate")
	}

	// a rise near what the link took, smooth video's; past it, forgotten
	was := videoSmooth
	videoSmooth = true
	t.Cleanup(func() { videoSmooth = was })
	c.capacity, c.capAt, c.rate = 1000, at, 950
	c.report(at+100*time.Millisecond, rateReport{bytes1s: 125000, newestAt: at})
	for s := range 30 {
		c.spent(at+time.Duration(s)*30*time.Millisecond, 200000)
	}
	c.report(at+time.Second, rateReport{bytes1s: 125000, newestAt: at + time.Second})
	if c.capacity != 0 {
		t.Fatal("the capacity not forgotten past it")
	}

	// a queue growing: cut at once, not twice within a report or two
	at += 10 * time.Second
	c.queueing(at, 100, 200*time.Millisecond)
	cut := c.rate
	c.queueing(at+10*time.Millisecond, 10, time.Second)
	if c.rate != cut {
		t.Fatal("cut twice at once")
	}
	c.queueing(at+time.Second, 10, time.Second)
}
