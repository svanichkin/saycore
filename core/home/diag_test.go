package home

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/svanichkin/keyvault/cosign"
)

// fakeRelay is a relay's end of a connection that answers reply.
func fakeRelay(reply string) net.Conn {
	ours, its := net.Pipe()
	go func() {
		x := cosign.NewConn(its)
		defer x.Close()
		if _, err := x.ReadControl(context.Background()); err == nil {
			x.WriteControl([]byte(reply))
		}
	}()
	return ours
}

// The relay is there when it answers, be it with a refusal, and when only a
// later dial gets through; not when none does.
func TestRelayAnswers(t *testing.T) {
	for name, c := range map[string]struct {
		lost  int // the dials lost first
		reply string
		wait  time.Duration
		ok    bool
	}{
		"answers":        {0, `{"op":"ok"}`, time.Minute, true},
		"refuses":        {0, `{"op":"error","error":"too many asks"}`, time.Minute, true},
		"the third dial": {2, `{"op":"ok"}`, time.Minute, true},
		"never reached":  {1 << 30, "", 1500 * time.Millisecond, false},
	} {
		ctx, cancel := context.WithTimeout(context.Background(), c.wait)
		dials := 0
		err := relayAnswers(ctx, func(string, int) (net.Conn, error) {
			if dials++; dials <= c.lost {
				return nil, errors.New("no route")
			}
			return fakeRelay(c.reply), nil
		}, "200::1")
		cancel()
		if (err == nil) != c.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}
