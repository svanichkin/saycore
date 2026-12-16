package app

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/svanichkin/saycore/contacts"
	"github.com/svanichkin/saycore/network/tcp"
)

// A call made and not taken goes into the history for each device rung; a
// taken one is not written here (network/tcp tells of it); the calls
// network/tcp tells of go in, who called whom by our address.
func TestHistoryOfCalls(t *testing.T) {
	a := New(filepath.Join(t.TempDir(), "c.json"), t.TempDir(), "200::1", "Mac", 7777, nil)
	t.Cleanup(func() { tcp.SetCallLog(nil) })
	ds := []contacts.Device{{Host: "201::1"}, {Host: "202::2"}}
	fail := func(context.Context, []contacts.Device) error { return errors.New("no answer") }
	if err := a.dialNoted(context.Background(), fail, ds); err == nil {
		t.Fatal("the error lost")
	}
	ok := func(context.Context, []contacts.Device) error { return nil }
	if err := a.dialNoted(context.Background(), ok, ds[:1]); err != nil {
		t.Fatal(err)
	}
	if h := a.History(); len(h) != 2 || h[0].Answered || h[1].Answered {
		t.Fatalf("not taken, two devices: %+v", h)
	}

	a.writeCall("203::3", true, true, time.Now(), 3*time.Second)
	h := a.History()
	if len(h) != 3 || h[0].Peer != "203::3" || !h[0].Answered || h[0].Duration != 3*time.Second {
		t.Fatalf("a call that came, taken: %+v", h)
	}
	if h[0].From != "" && (h[0].From != "203::3" || h[0].To != "200::1" || h[1].From != "200::1") {
		t.Fatalf("who called whom: %+v", h)
	}

	a.store.UseHistory("/dev/null/x") // cannot be written: the call lost, logged
	a.writeCall("204::4", false, false, time.Now(), 0)
}
