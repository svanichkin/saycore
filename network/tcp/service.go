package tcp

import (
	"bufio"
	"errors"
	"fmt"
	"log"
	"net"
	"net/url"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

// Services (protocol 21). A service is a Say node that answers calls for
// something other than a person: a gateway to the telephone network, say.
// Its side of the protocol is package gate; the caller's side is here. The
// full description is docs/services.md.
//
//   - The caller says what it asks for in HELLO: dial=<target> (for a phone
//     gateway, the number), set with SetCallDial before dialling.
//   - The service says what it is in RING, OK and DECLINED: svc=<kind>
//     ("phone"). Its DECLINED gives the reason too: code=<status>
//     reason=<text>. Its OK says video=0: the caller's camera stays off.
//   - Once the call is on, frame 0x14 carries the service's messages both
//     ways, one per frame (ServiceMessage): the call's state from the
//     service (STATE), digits (DTMF) and hold (HOLD) from the caller.
//   - Voice goes as in any call; a service sends no video.
//
// Values in the fields and the messages are percent-encoded (one word
// each). Unknown fields, verbs and keys are ignored, and so are the fields
// and the frame by peers of 19 and 20: they are still talked to.

const frameService byte = 0x14

// Service message verbs.
const (
	ServiceState = "STATE" // service → caller: s= (a ServiceState… value), code=, reason=
	ServiceDTMF  = "DTMF"  // caller → service: d= digits 0-9 * # A-D
	ServiceHold  = "HOLD"  // caller → service: on=1 holds the far end, on=0 resumes it
)

// Values of a STATE message's s=.
const (
	StateDialing  = "dialing"  // the service is placing the call
	StateRinging  = "ringing"  // it rings at the far end
	StateAnswered = "answered" // the far end answered
	StateHeld     = "held"     // the far end is on hold (or holds us)
	StateEnded    = "ended"    // over, code= and reason= say why; the service hangs up
)

// ServiceMessage is one message of frame 0x14: a verb and its fields.
type ServiceMessage struct {
	Verb   string
	Fields map[string]string
}

// NewServiceMessage is verb with fields given as key, value pairs.
func NewServiceMessage(verb string, kv ...string) ServiceMessage {
	m := ServiceMessage{Verb: verb, Fields: map[string]string{}}
	for i := 0; i+1 < len(kv); i += 2 {
		m.Fields[kv[i]] = kv[i+1]
	}
	return m
}

// Get is the value of key ("" if absent).
func (m ServiceMessage) Get(key string) string { return m.Fields[key] }

// Encode is the message's payload: "VERB k=v k=v", keys sorted, values
// percent-encoded.
func (m ServiceMessage) Encode() []byte {
	keys := make([]string, 0, len(m.Fields))
	for k := range m.Fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(fieldWord(m.Verb))
	for _, k := range keys {
		b.WriteString(" " + fieldWord(k) + "=" + url.PathEscape(m.Fields[k]))
	}
	return []byte(b.String())
}

// ParseServiceMessage reads a frame 0x14 payload.
func ParseServiceMessage(p []byte) (ServiceMessage, bool) {
	words := strings.Fields(string(p))
	if len(words) == 0 {
		return ServiceMessage{}, false
	}
	m := ServiceMessage{Verb: words[0], Fields: map[string]string{}}
	for _, w := range words[1:] {
		k, v, _ := strings.Cut(w, "=")
		if u, err := url.PathUnescape(v); err == nil {
			m.Fields[k] = u
		}
	}
	return m, true
}

// fieldWord keeps a verb or key to one word of no = sign.
func fieldWord(s string) string {
	return strings.ReplaceAll(helloToken(s), "=", "_")
}

// callDial: what the call being made asks a service for (SetCallDial).
var callDial atomic.Pointer[string]

// SetCallDial makes the next call ask a service for target (dial= in
// HELLO): a phone number for a phone gateway; "" asks for nothing, a call to
// a person. Set before dialling.
func SetCallDial(target string) { callDial.Store(&target) }

// CallDial is what the call being made asks a service for.
func CallDial() string {
	if p := callDial.Load(); p != nil {
		return *p
	}
	return ""
}

// serviceHandler receives the service's messages of the call there is.
var serviceHandler struct {
	sync.Mutex
	f func(ServiceMessage)
}

// SetServiceHandler is where the messages of a service in a call go (nil:
// nowhere). They come on the call's control goroutine: do not block.
func SetServiceHandler(f func(ServiceMessage)) {
	serviceHandler.Lock()
	serviceHandler.f = f
	serviceHandler.Unlock()
}

func deliverService(payload []byte) {
	m, ok := ParseServiceMessage(payload)
	if !ok {
		return
	}
	serviceHandler.Lock()
	f := serviceHandler.f
	serviceHandler.Unlock()
	if f != nil {
		f(m)
	}
}

// ErrNoCall: there is no call to send to.
var ErrNoCall = errors.New("no call")

// SendService sends m to the other side of the call there is: a service's
// DTMF or HOLD.
func SendService(m ServiceMessage) error {
	calls.mu.Lock()
	call := calls.active
	calls.mu.Unlock()
	if call == nil {
		return ErrNoCall
	}
	return writeFrameSafe(call.conn, frameService, m.Encode())
}

// RefusedError is a service's refusal of a call (DECLINED with a code). It
// is ErrDeclined too (errors.Is).
type RefusedError struct {
	Service string // what it is ("phone")
	Code    int
	Reason  string
}

func (e *RefusedError) Error() string {
	return fmt.Sprintf("the %s service refused the call: %d %s", e.Service, e.Code, e.Reason)
}

func (e *RefusedError) Unwrap() error { return ErrDeclined }

// declined is the error of a DECLINED line: a service's refusal, or the
// user's plain decline.
func declined(line string) error {
	_, rest, _ := strings.Cut(strings.TrimSpace(line), " ")
	if peer := parseHello(rest); peer.Service != "" && peer.Code != 0 {
		return &RefusedError{Service: peer.Service, Code: peer.Code, Reason: peer.Reason}
	}
	return ErrDeclined
}

// The pieces of the wire a service needs (package gate): the same framing,
// handshake and keepalive as a call's own.

// Frame types a service handles.
const (
	FrameBye     = frameBye
	FramePing    = framePing
	FramePong    = framePong
	FrameService = frameService
	FrameCard    = frameCard
)

// ReadFrame reads one control frame (see readFrame).
func ReadFrame(r *bufio.Reader) (byte, []byte, error) { return readFrame(r) }

// WriteFrame writes one control frame. Writers sharing conn must take
// turns themselves.
func WriteFrame(conn net.Conn, t byte, payload []byte) error { return writeFrame(conn, t, payload) }

// ParseHandshake reads a handshake line: its verb (HELLO, RING, OK,
// DECLINED…) and what the side that sent it announced.
func ParseHandshake(line string) (verb string, peer PeerInfo) {
	verb, rest, _ := strings.Cut(strings.TrimRight(line, "\r\n"), " ")
	return verb, parseHello(rest)
}

// Compatible reports whether a peer can be talked to.
func Compatible(peer PeerInfo) bool { return compatible(peer) }

// Handshake replies other than OK a service may send.
const (
	ReplyRing         = ringReply
	ReplyDeclined     = declinedReply
	ReplyBusy         = busyReply
	ReplyIncompatible = incompatibleReply
)

// ServiceLine is a service's handshake line: verb (RING, OK, DECLINED), its
// name, its kind (svc=), the codec its voice comes in and more fields
// ("key=value", the value percent-encoded by the caller of this).
func ServiceLine(verb, name, svc, codec string, more ...string) string {
	f := fmt.Sprintf("proto=%d min=%d svc=%s video=0", ProtocolVersion, MinProtocolVersion, url.PathEscape(svc))
	if codec != "" {
		f += " codec=" + helloToken(codec)
	}
	for _, m := range more {
		f += " " + helloToken(m)
	}
	return verb + " " + strings.ReplaceAll(name, "\t", " ") + "\t" + f + "\n"
}

// PresenceReply answers a presence probe (PING, presence.go) for app; ""
// if line is not one.
func PresenceReply(line, app string) string {
	if strings.TrimSpace(line) != pingLine {
		return ""
	}
	return fmt.Sprintf("%s %s %d\n", pongLine, helloToken(app), ProtocolVersion)
}

// Pong answers the payload of a keepalive ping, reporting no loss; nil for
// a malformed ping.
func Pong(ping []byte) []byte {
	if len(ping) != pingPayloadLen {
		return nil
	}
	return append(append(make([]byte, 0, pongPayloadLen), ping...), 0, 0)
}

func logService(peer PeerInfo) {
	if peer.Service != "" {
		log.Printf("[p2p] the peer is a %s service", peer.Service)
	}
}
