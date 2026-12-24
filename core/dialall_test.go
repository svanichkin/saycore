package core

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/svanichkin/saycore/contacts"
	"github.com/svanichkin/saycore/network/tcp"
)

// fakeLine is a device as the dial sees it: it rings, then after a while
// answers or gives its reason; given up (ctx), it stops ringing.
type fakeLine struct {
	after  time.Duration
	err    error // nil: answers
	away   bool  // not there: not reached at once
	mute   bool  // on its way: no word until given up
	mu     sync.Mutex
	given  bool // its dial was given up while it rang
	hungUp bool // answered, then hung up by us
}

func fakeLines(t *testing.T, lines map[string]*fakeLine) {
	old := signal
	t.Cleanup(func() { signal = old })
	signal = func(_ *Calls, ctx context.Context, host string, _ int, ringing func()) (func() error, <-chan struct{}, func() bool, error) {
		l := lines[host]
		if l.away {
			return nil, nil, nil, errors.New("no route")
		}
		if l.mute {
			<-ctx.Done()
			return nil, nil, nil, ctx.Err()
		}
		ringing()
		select {
		case <-ctx.Done():
			l.mu.Lock()
			l.given = true
			l.mu.Unlock()
			return nil, nil, nil, ctx.Err()
		case <-time.After(l.after):
		}
		if l.err != nil {
			return nil, nil, nil, l.err
		}
		done := make(chan struct{})
		var once sync.Once
		return func() error {
			l.mu.Lock()
			l.hungUp = true
			l.mu.Unlock()
			once.Do(func() { close(done) })
			return nil
		}, done, func() bool { return false }, nil
	}
}

// The call goes to every device; the second answers first: the call is
// with it, the others stop ringing; one ringing event, one answered.
func TestDialAllFirstAnswers(t *testing.T) {
	lines := map[string]*fakeLine{
		"201::1": {after: time.Second},
		"201::2": {after: 50 * time.Millisecond},
		"201::3": {after: time.Second, err: tcp.ErrNoAnswer},
	}
	fakeLines(t, lines)
	var c Calls
	ctx, cancel := context.WithCancel(context.Background())
	var mu sync.Mutex
	var steps []DialStep
	var answered string
	go func() {
		time.Sleep(300 * time.Millisecond)
		cancel() // the call talked a while, then hung up by us
	}()
	err := c.DialAll(ctx, []contacts.Device{{Host: "201::1", Port: 7777}, {Host: "201::2", Port: 7777}, {Host: "201::3", Port: 7777}}, nil, func(e DialEvent) {
		mu.Lock()
		defer mu.Unlock()
		steps = append(steps, e.Step)
		if e.Step == DialConnected {
			answered = e.Target
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if answered != PeerAddr("201::2", 7777) {
		t.Fatalf("answered on %q", answered)
	}
	time.Sleep(50 * time.Millisecond)
	for _, h := range []string{"201::1", "201::3"} {
		l := lines[h]
		l.mu.Lock()
		if !l.given {
			t.Errorf("%s still rings", h)
		}
		l.mu.Unlock()
	}
	if !lines["201::2"].hungUp {
		t.Error("the call not hung up at its end")
	}
	n := map[DialStep]int{}
	for _, s := range steps {
		n[s]++
	}
	if n[DialCalling] != 1 || n[DialRingingThere] != 1 || n[DialConnected] != 1 {
		t.Fatalf("the screen heard %v", steps)
	}
}

// No device takes the call: why, by what matters most (declined over
// unanswered), and nothing else said.
func TestDialAllNoneAnswers(t *testing.T) {
	fakeLines(t, map[string]*fakeLine{
		"201::1": {after: 10 * time.Millisecond, err: tcp.ErrNoAnswer},
		"201::2": {after: 30 * time.Millisecond, err: tcp.ErrDeclined},
	})
	var c Calls
	err := c.DialAll(context.Background(), []contacts.Device{{Host: "201::1", Port: 7777}, {Host: "201::2", Port: 7777}}, nil, func(e DialEvent) {
		if e.Step == DialConnected || e.Step == DialFailed {
			t.Errorf("heard %v", e.Step)
		}
	})
	if !errors.Is(err, tcp.ErrDeclined) {
		t.Fatalf("got %v, want declined", err)
	}
}

// Each device's own ring is told to its wake (rang: awake, no push wanted),
// not another's; one called no more is not woken.
func TestDialAllRangToWake(t *testing.T) {
	quick(t)
	wakeFor = time.Minute
	fakeLines(t, map[string]*fakeLine{
		"201::1": {after: 50 * time.Millisecond, err: tcp.ErrDeclined},
		"201::2": {away: true},
	})
	var c Calls
	rung, over := make(chan int, 2), make(chan int, 2)
	wake := func(ctx context.Context, i int, rang <-chan struct{}) bool {
		select {
		case <-rang:
			rung <- i
		case <-ctx.Done():
			over <- i
		}
		return false
	}
	// Declined on the one: the other, not reached, is called no more.
	start := time.Now()
	err := c.DialAll(context.Background(), []contacts.Device{{Host: "201::1", Port: 7777}, {Host: "201::2", Port: 7777}}, wake, func(DialEvent) {})
	if !errors.Is(err, tcp.ErrDeclined) || time.Since(start) > 10*time.Second {
		t.Fatalf("%v after %v", err, time.Since(start))
	}
	if i, j := <-rung, <-over; i != 0 || j != 1 {
		t.Fatalf("rang %d, over %d", i, j)
	}
}

// One declined, another ringing: it rings on, and answers.
func TestDialAllRingsOn(t *testing.T) {
	fakeLines(t, map[string]*fakeLine{
		"201::1": {after: 30 * time.Millisecond, err: tcp.ErrNoAnswer},
		"201::2": {after: 200 * time.Millisecond},
	})
	var c Calls
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := c.DialAll(ctx, []contacts.Device{{Host: "201::1", Port: 7777}, {Host: "201::2", Port: 7777}}, nil, func(DialEvent) {}); err != nil {
		t.Fatal(err)
	}
}

// overLog makes callOver a list of those told, the first tries of each not
// reaching it.
func overLog(t *testing.T, misses int) (told func() []string) {
	old := callOver
	t.Cleanup(func() { callOver = old })
	var mu sync.Mutex
	var hosts []string
	tries := map[string]int{}
	callOver = func(_ *Calls, _ context.Context, _, host string, _ int) error {
		mu.Lock()
		defer mu.Unlock()
		if tries[host]++; tries[host] <= misses {
			return errors.New("no route")
		}
		hosts = append(hosts, host)
		return nil
	}
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), hosts...)
	}
}

// woken: every device was woken, unless it rang first.
func woken(_ context.Context, _ int, rang <-chan struct{}) bool {
	select {
	case <-rang:
		return false
	case <-time.After(5 * time.Millisecond):
		return true
	}
}

// A device woken that the call did not reach is told that it is over, once
// it is there: answered on another, declined there, given up by us. Those it
// reached, and the ones not woken, are not.
func TestDialAllTellsOver(t *testing.T) {
	two := []contacts.Device{{Host: "201::1", Port: 7777}, {Host: "201::2", Port: 7777}}
	for _, tc := range []struct {
		name  string
		first *fakeLine
		ds    []contacts.Device
		wake  func(context.Context, int, <-chan struct{}) bool
		told  int
	}{
		{"answered", &fakeLine{after: 30 * time.Millisecond}, two, woken, 1},
		{"declined", &fakeLine{after: 30 * time.Millisecond, err: tcp.ErrDeclined}, two, woken, 1},
		{"given up", &fakeLine{after: time.Minute}, two, woken, 1},
		{"one, given up", nil, two[1:], woken, 1},
		{"not woken", &fakeLine{after: 30 * time.Millisecond}, two, func(context.Context, int, <-chan struct{}) bool { return false }, 0},
		{"one, answered", &fakeLine{after: 30 * time.Millisecond}, two[:1], func(context.Context, int, <-chan struct{}) bool { return true }, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			quick(t)
			wakeFor = 10 * time.Second
			told := overLog(t, 2)
			fakeLines(t, map[string]*fakeLine{"201::1": tc.first, "201::2": {mute: true}})
			var c Calls
			ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
			defer cancel()
			c.DialAll(ctx, tc.ds, tc.wake, func(DialEvent) {})
			time.Sleep(100 * time.Millisecond)
			if got := told(); len(got) != tc.told || tc.told == 1 && got[0] != "201::2" {
				t.Fatalf("told %v", got)
			}
		})
	}
}

// Called again, a device is no longer told that the call before is over;
// nor once no calls are taken.
func TestCallOverEnds(t *testing.T) {
	quick(t)
	wakeFor = time.Minute
	overLog(t, 1<<30) // never there
	c, err := NewCalls(&lo{}, 0, nil, MediaHooks{})
	if err != nil {
		t.Fatal(err)
	}
	d := contacts.Device{Host: "201::2", Port: 7777}
	for _, end := range []func(){func() { c.again(d) }, c.Close} {
		ended := make(chan struct{})
		go func() { c.over("me", d); close(ended) }()
		time.Sleep(20 * time.Millisecond)
		end()
		select {
		case <-ended:
		case <-time.After(3 * time.Second):
			t.Fatal("still told")
		}
	}
}
