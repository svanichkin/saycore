//go:build nobignum

package relay

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/svanichkin/keyvault/cosign"

	"github.com/svanichkin/sayproto/work"
)

const built = true // the talking is in this build

// message is the relay's (relay's server.go).
type message struct {
	Op       string   `json:"op"`
	Platform string   `json:"platform,omitempty"`
	Token    string   `json:"token,omitempty"`
	Sandbox  bool     `json:"sandbox,omitempty"`
	To       string   `json:"to,omitempty"`
	Data     string   `json:"data,omitempty"`
	Addrs    []string `json:"addrs,omitempty"`
	Minute   int64    `json:"minute,omitempty"`
	Nonce    uint64   `json:"nonce,omitempty"`
	Error    string   `json:"error,omitempty"`
}

// ask sends m to the relay (with its work, made for self: our address,
// for which and wake)
// and waits for the answer, signing on the way what the relay asks Say to.
func ask(ctx context.Context, dial DialFunc, self string, m message) (message, error) {
	host, port := where()
	if host == "" {
		return message{}, ErrUnavailable
	}
	if m.Op == "which" || m.Op == "wake" {
		m.Minute, m.Nonce = work.Find(self, m.Op, time.Now(), work.Bits) // the relay's work (sayproto)
	}
	c, err := dial(host, port)
	if err != nil {
		return message{}, fmt.Errorf("relay: %w", err)
	}
	x := cosign.NewConn(c)
	defer x.Close()
	stop := context.AfterFunc(ctx, func() { x.Close() })
	defer stop()
	b, _ := json.Marshal(m)
	if err := x.WriteControl(b); err != nil {
		return message{}, fmt.Errorf("relay: %w", err)
	}
	for {
		b, err := x.ReadControl(ctx)
		if err != nil {
			return message{}, fmt.Errorf("relay: %w", err)
		}
		if req, ok := cosign.ParseRequest(b); ok {
			p := part()
			if p == nil {
				return message{}, errors.New("relay: a token to sign, and no part of the keys in this build")
			}
			if err := cosign.SayServe(ctx, x, p, req, time.Now()); err != nil {
				return message{}, fmt.Errorf("relay: signing: %w", err)
			}
			continue
		}
		var r message
		if err := json.Unmarshal(b, &r); err != nil {
			return message{}, fmt.Errorf("relay: %w", err)
		}
		if r.Op != "ok" {
			return r, Refused(r.Error)
		}
		return r, nil
	}
}

// Which is those of addrs the relay can wake (phones registered there).
func Which(ctx context.Context, dial DialFunc, self string, addrs []string) ([]string, error) {
	if len(addrs) == 0 {
		return nil, nil
	}
	r, err := ask(ctx, dial, self, message{Op: "which", Addrs: addrs})
	return r.Addrs, err
}

// Wake asks the relay to wake to (a phone) for our call. The push carries
// who calls sealed for the phone alone (Seal, with its key: toKey); with no
// key known, a random call number only: the phone learns who calls from the
// call.
func Wake(ctx context.Context, dial DialFunc, self, to string, toKey ed25519.PublicKey) error {
	data := ""
	if toKey != nil {
		data, _ = Seal(toKey, self)
	}
	if data == "" {
		id := make([]byte, 8)
		rand.Read(id)
		data = hex.EncodeToString(id)
	}
	_, err := ask(ctx, dial, self, message{Op: "wake", To: to, Data: data})
	return err
}

// Register tells the relay where this device's pushes go (a phone's app:
// platform "apns" or "fcm", the token Apple or Google gave it; sandbox:
// APNs' development server), under our address.
func Register(ctx context.Context, dial DialFunc, platform, token string, sandbox bool) error {
	_, err := ask(ctx, dial, "", message{Op: "register", Platform: platform, Token: token, Sandbox: sandbox})
	return err
}

// Unregister: no more pushes to this device.
func Unregister(ctx context.Context, dial DialFunc) error {
	_, err := ask(ctx, dial, "", message{Op: "unregister"})
	return err
}
