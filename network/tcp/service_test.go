package tcp

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestServiceMessageRoundTrip(t *testing.T) {
	m := NewServiceMessage(ServiceState, "s", StateEnded, "code", "486", "reason", "Busy Here = 100%")
	got, ok := ParseServiceMessage(m.Encode())
	if !ok || got.Verb != ServiceState || got.Get("s") != StateEnded || got.Get("code") != "486" || got.Get("reason") != "Busy Here = 100%" {
		t.Fatalf("%q → %+v", m.Encode(), got)
	}
	if strings.ContainsAny(string(m.Encode()[len(ServiceState)+1:]), "\t\n") || strings.Count(string(m.Encode()), " ") != 3 {
		t.Fatalf("not one word per field: %q", m.Encode())
	}
	if _, ok := ParseServiceMessage([]byte("  ")); ok {
		t.Fatal("empty message parsed")
	}
}

// A caller's HELLO says what it dials; a service's lines say what it is,
// and a refusal why. A peer of 20 would read only the fields it knows.
func TestServiceHandshake(t *testing.T) {
	SetCallDial("+7 900 123-45-67")
	defer SetCallDial("")
	verb, peer := ParseHandshake(helloLine("HELLO", "me"))
	if verb != "HELLO" || peer.Dial != "+7 900 123-45-67" || peer.Service != "" {
		t.Fatalf("HELLO: %s %+v", verb, peer)
	}
	SetCallDial("")
	if _, peer := ParseHandshake(helloLine("HELLO", "me")); peer.Dial != "" {
		t.Fatalf("a call to a person dials %q", peer.Dial)
	}

	ok := ServiceLine("OK", "Phone gateway", "phone", "amrnb")
	verb, peer = ParseHandshake(ok)
	if verb != "OK" || peer.Name != "Phone gateway" || peer.Service != "phone" || peer.AudioCodec != "amrnb" ||
		!peer.Voice || peer.Proto != ProtocolVersion || !Compatible(peer) {
		t.Fatalf("OK: %s %+v", verb, peer)
	}

	line := ServiceLine(ReplyDeclined, "gw", "phone", "", "code=403", "reason=Not%20allowed")
	err := declined(line)
	var refused *RefusedError
	if !errors.As(err, &refused) || refused.Code != 403 || refused.Reason != "Not allowed" || refused.Service != "phone" {
		t.Fatalf("refusal: %v", err)
	}
	if !errors.Is(err, ErrDeclined) {
		t.Fatal("a refusal is not a decline")
	}
	if err := declined(helloLine(declinedReply, "a person")); err != ErrDeclined {
		t.Fatalf("a person's decline: %v", err)
	}
}

func TestPresenceAndPong(t *testing.T) {
	if r := PresenceReply("PING\n", "sipway 1"); r != fmt.Sprintf("PONG sipway_1 %d\n", ProtocolVersion) {
		t.Fatalf("presence reply %q", r)
	}
	if r := PresenceReply("HELLO x\n", "gw"); r != "" {
		t.Fatalf("HELLO taken for a probe: %q", r)
	}
	ping := []byte{1, 2, 3, 4, 5, 6, 7, 8}
	pong := Pong(ping)
	if len(pong) != pongPayloadLen || string(pong[:8]) != string(ping) || pong[8] != 0 || pong[9] != 0 {
		t.Fatalf("pong %v", pong)
	}
	if Pong(ping[:3]) != nil {
		t.Fatal("pong to a short ping")
	}
}
