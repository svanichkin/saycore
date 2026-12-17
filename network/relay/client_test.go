//go:build nobignum

package relay

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	stdecdsa "crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/svanichkin/keyvault"
	"github.com/svanichkin/keyvault/cosign"
	"github.com/svanichkin/keyvault/ecdsa2p"
	"github.com/svanichkin/keyvault/rsa2p"

	"github.com/svanichkin/sayproto/work"
)

// parties are the relay's and Say's parts of push keys made for the test
// (as keyvault's own tests make them).
func parties(t *testing.T) (relay, say *keyvault.Party) {
	t.Helper()
	ec, _ := stdecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	rk, _ := rsa.GenerateKey(rand.Reader, 2048)
	rs, ss, err := ecdsa2p.DealFromKey(ec, 1024, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ga, gb, err := rsa2p.Split(rk)
	if err != nil {
		t.Fatal(err)
	}
	mk := func(role string) *keyvault.Party {
		return &keyvault.Party{Role: role,
			APNs:   &keyvault.APNs{KeyID: "ABC123DEFG", TeamID: "TEAM123456"},
			Google: &keyvault.Google{ClientEmail: "push@p.iam.gserviceaccount.com", PrivateKeyID: "k1", ProjectID: "p", TokenURI: "https://oauth2.googleapis.com/token"}}
	}
	relay, say = mk("relay"), mk("say")
	if err := relay.APNs.SetShard(rs); err != nil {
		t.Fatal(err)
	}
	if err := say.APNs.SetShard(ss); err != nil {
		t.Fatal(err)
	}
	relay.Google.SetShare(ga)
	say.Google.SetShare(gb)
	return relay, say
}

// seal seals what cmd/sealpart seals: the part's JSON, its key.
func seal(t *testing.T, plain []byte) (sealed, key string) {
	t.Helper()
	k := make([]byte, 32)
	nonce := make([]byte, 12)
	rand.Read(k)
	rand.Read(nonce)
	b, _ := aes.NewCipher(k)
	g, _ := cipher.NewGCM(b)
	return base64.StdEncoding.EncodeToString(g.Seal(nonce, nonce, plain, nil)), base64.StdEncoding.EncodeToString(k)
}

// relayDoing is a dial to a relay that reads what it is asked (into got)
// and then does do with the connection.
func relayDoing(got *message, do func(x *cosign.Conn)) DialFunc {
	return func(string, int) (net.Conn, error) {
		ours, its := net.Pipe()
		go func() {
			x := cosign.NewConn(its)
			defer x.Close()
			b, err := x.ReadControl(context.Background())
			if err != nil {
				return
			}
			if got != nil {
				_ = json.Unmarshal(b, got)
			}
			do(x)
		}()
		return ours, nil
	}
}

func answer(reply string) func(*cosign.Conn) {
	return func(x *cosign.Conn) { _ = x.WriteControl([]byte(reply)) }
}

func TestAsk(t *testing.T) {
	ctx := context.Background()
	var got message
	addrs, err := Which(ctx, relayDoing(&got, answer(`{"op":"ok","addrs":["201::1"]}`)), "200::1", []string{"201::1", "201::2"})
	if err != nil || len(addrs) != 1 || got.Op != "which" ||
		!work.Check("200::1", "which", got.Minute, got.Nonce, time.Now(), work.Bits) { // as the relay checks it
		t.Fatalf("which: %v %v %+v", addrs, err, got)
	}
	if addrs, err := Which(ctx, nil, "200::1", nil); addrs != nil || err != nil {
		t.Fatal("asked about none")
	}
	if err := Wake(ctx, relayDoing(&got, answer(`{"op":"ok"}`)), "200::1", "201::1", nil); err != nil || got.Op != "wake" || got.To != "201::1" || len(got.Data) != 16 {
		t.Fatalf("wake: %v %+v", err, got)
	}
	if err := Register(ctx, relayDoing(&got, answer(`{"op":"ok"}`)), "apns", "tok", true); err != nil || got.Op != "register" || !got.Sandbox {
		t.Fatalf("register: %v %+v", err, got)
	}
	if err := Unregister(ctx, relayDoing(&got, answer(`{"op":"ok"}`))); err != nil || got.Op != "unregister" {
		t.Fatalf("unregister: %v", err)
	}

	var refused Refused
	if err := Unregister(ctx, relayDoing(nil, answer(`{"op":"error","error":"too many asks"}`))); !errors.As(err, &refused) || err.Error() != "relay: too many asks" {
		t.Fatalf("refused: %v", err)
	}
	if err := Unregister(ctx, relayDoing(nil, answer(`not json`))); err == nil {
		t.Fatal("not an answer taken")
	}
	if err := Unregister(ctx, relayDoing(nil, func(*cosign.Conn) {})); err == nil {
		t.Fatal("no answer taken")
	}
	if err := Unregister(ctx, func(string, int) (net.Conn, error) { return nil, errors.New("no route") }); err == nil {
		t.Fatal("dialled no one")
	}
	closed := func(string, int) (net.Conn, error) { ours, its := net.Pipe(); its.Close(); return ours, nil }
	if err := Unregister(ctx, closed); err == nil {
		t.Fatal("written to no one")
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if err := Unregister(gone, relayDoing(nil, func(*cosign.Conn) { time.Sleep(time.Second) })); err == nil {
		t.Fatal("answered after the context ended")
	}
}

// The relay asks Say to sign a token with its part of the keys: signed,
// then the answer; without a part, or a part that does not fit, an error.
func TestAskSigned(t *testing.T) {
	relay, say := parties(t)
	defer SetPart("", "")
	sign := func(x *cosign.Conn) {
		if _, err := cosign.RelayAPNs(context.Background(), x, relay.APNs, time.Now()); err != nil {
			return
		}
		_ = x.WriteControl([]byte(`{"op":"ok"}`))
	}
	ctx := context.Background()
	if err := Unregister(ctx, relayDoing(nil, sign)); err == nil || !strings.Contains(err.Error(), "no part") {
		t.Fatalf("no part: %v", err)
	}
	b, _ := json.Marshal(say)
	s, k := seal(t, b)
	if err := SetPart(s, k); err != nil {
		t.Fatal(err)
	}
	if err := Unregister(ctx, relayDoing(nil, sign)); err != nil {
		t.Fatalf("signed: %v", err)
	}
	// A request Say may not sign (a token of no known kind): refused.
	odd := answer(`{"op":"cosign","id":1,"kind":"other","input":"x"}`)
	if err := Unregister(ctx, relayDoing(nil, odd)); err == nil || !strings.Contains(err.Error(), "signing") {
		t.Fatalf("a signing refused: %v", err)
	}
}

func TestSetPart(t *testing.T) {
	defer SetPart("", "")
	if err := SetPart("", ""); err != nil || part() != nil {
		t.Fatal("none")
	}
	s, k := seal(t, []byte(`{"role":"say"}`)) // no keys in it
	if err := SetPart(s, k); err == nil {
		t.Fatal("a part with no keys taken")
	}
	for _, c := range []struct{ s, k string }{
		{s, ""},
		{"not base64!", k},
		{s, base64.StdEncoding.EncodeToString([]byte("short"))},
		{base64.StdEncoding.EncodeToString([]byte("tiny")), k},
	} {
		if unseal(c.s, c.k) != nil {
			t.Errorf("%q %q opened", c.s, c.k)
		}
	}
}

func TestWhereAndWork(t *testing.T) {
	t.Setenv("SAY_RELAY", "200:1::1")
	if h, p := where(); h != "200:1::1" || p != defaultPort {
		t.Fatal(h, p)
	}
	t.Setenv("SAY_RELAY", "[200:1::1]:x")
	if h, p := where(); h != "[200:1::1]:x" || p != defaultPort {
		t.Fatal(h, p)
	}
}
