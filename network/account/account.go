// Package account is the account part of Say's service protocol
// (protocol 22, docs/services.md): a caller asks a service for its balance,
// tops it up with a proof of payment, or asks where to pay. The service
// keeps the account; the caller's Yggdrasil address is its key.
//
// How a payment is proved is the service's: a method is any name ("apple",
// "google", "ton", "btc"…) and its proof any text, passed through as is.
// Token gives the one value a payment carries to say whose it is.
//
// An account request is a connection of its own: the caller sends one line
// in place of HELLO, the service answers one line and closes.
//
//	ACCOUNT INFO proto=22
//	ACCOUNT OK balance=42 unit=min methods=apple,ton
package account

import (
	"bufio"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Proto is the protocol version accounts came in.
const Proto = 22

// Prefix starts every account line.
const Prefix = "ACCOUNT"

// Operations a caller asks for.
const (
	Info    = "INFO"    // the balance, its unit, the methods taken
	TopUp   = "TOPUP"   // method=, proof=: credit a payment made
	Deposit = "DEPOSIT" // method=: where and how to pay
)

// Replies.
const (
	OK  = "OK"  // balance=, unit=, methods=; added= (TOPUP); to=, memo=, uri=, note= (DEPOSIT)
	Err = "ERR" // code=, reason=
)

// MaxLine bounds an account line: a proof (an App Store transaction, say)
// is a few kilobytes.
const MaxLine = 64 << 10

// Message is one account line: an operation or a reply, and its fields.
type Message struct {
	Op     string
	Fields map[string]string
}

// New is op with fields given as key, value pairs.
func New(op string, kv ...string) Message {
	m := Message{Op: op, Fields: map[string]string{}}
	for i := 0; i+1 < len(kv); i += 2 {
		m.Fields[kv[i]] = kv[i+1]
	}
	return m
}

// Request is a caller's request: op and its fields, the protocol added.
func Request(op string, kv ...string) Message {
	m := New(op, kv...)
	m.Fields["proto"] = strconv.Itoa(Proto)
	return m
}

// Refusal is an ERR reply.
func Refusal(code int, reason string) Message {
	return New(Err, "code", strconv.Itoa(code), "reason", reason)
}

func (m Message) Get(key string) string { return m.Fields[key] }

// Int is the field as a number (0 if absent or not one).
func (m Message) Int(key string) int64 {
	n, _ := strconv.ParseInt(m.Fields[key], 10, 64)
	return n
}

// List is a comma-separated field.
func (m Message) List(key string) []string {
	if m.Fields[key] == "" {
		return nil
	}
	return strings.Split(m.Fields[key], ",")
}

// Line is the message on the wire: "ACCOUNT OP k=v …\n", keys sorted,
// values percent-encoded, empty ones left out.
func (m Message) Line() string {
	keys := make([]string, 0, len(m.Fields))
	for k := range m.Fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(Prefix + " " + word(m.Op))
	for _, k := range keys {
		if m.Fields[k] == "" {
			continue // empty is absent
		}
		b.WriteString(" " + word(k) + "=" + url.PathEscape(m.Fields[k]))
	}
	b.WriteByte('\n')
	return b.String()
}

func word(s string) string {
	return strings.Map(func(r rune) rune {
		if r <= ' ' || r == '=' {
			return '_'
		}
		return r
	}, s)
}

// IsAccount reports whether a connection's first line is an account line.
func IsAccount(line string) bool { return strings.HasPrefix(line, Prefix+" ") }

// Parse reads an account line.
func Parse(line string) (Message, bool) {
	rest, ok := strings.CutPrefix(strings.TrimRight(line, "\r\n"), Prefix+" ")
	if !ok {
		return Message{}, false
	}
	words := strings.Fields(rest)
	if len(words) == 0 {
		return Message{}, false
	}
	m := Message{Op: words[0], Fields: map[string]string{}}
	for _, w := range words[1:] {
		k, v, _ := strings.Cut(w, "=")
		if u, err := url.PathUnescape(v); err == nil {
			m.Fields[k] = u
		}
	}
	return m, true
}

var ErrLong = errors.New("account: line too long")

// ReadLine reads one line of at most MaxLine bytes.
func ReadLine(br *bufio.Reader) (string, error) {
	var b []byte
	for {
		chunk, err := br.ReadSlice('\n')
		b = append(b, chunk...)
		if len(b) > MaxLine {
			return "", ErrLong
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		return string(b), err
	}
}

// Error is a service's refusal of a request.
type Error struct {
	Code   int
	Reason string
}

func (e *Error) Error() string { return fmt.Sprintf("account: %d %s", e.Code, e.Reason) }

// ErrUnsupported: the service takes no account requests (before protocol
// 22, or none kept).
var ErrUnsupported = errors.New("account: the service keeps no accounts")

// Ask sends req over a fresh connection to the service (dial opens it) and
// returns its OK reply, or an *Error.
func Ask(dial func() (net.Conn, error), req Message, timeout time.Duration) (Message, error) {
	conn, err := dial()
	if err != nil {
		return Message{}, err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(timeout))
	if _, err := io.WriteString(conn, req.Line()); err != nil {
		return Message{}, err
	}
	line, err := ReadLine(bufio.NewReader(conn))
	if err != nil {
		if errors.Is(err, io.EOF) && line == "" {
			return Message{}, ErrUnsupported
		}
		if line == "" {
			return Message{}, err
		}
	}
	reply, ok := Parse(line)
	if !ok {
		return Message{}, ErrUnsupported // a service of 21: its refusal of a call
	}
	if reply.Op == Err {
		return Message{}, &Error{Code: int(reply.Int("code")), Reason: reply.Get("reason")}
	}
	return reply, nil
}

// Token is the value a payment carries to say whose it is: a UUID made from
// the account's Yggdrasil address. The app puts it in the purchase (Apple's
// appAccountToken, Google's obfuscatedAccountId, a crypto payment's
// comment); the service checks that it is the caller's.
func Token(address string) string {
	if ip := net.ParseIP(strings.Trim(address, "[]")); ip != nil {
		address = ip.String()
	}
	h := sha256.Sum256([]byte("say-account-v1 " + address))
	h[6] = h[6]&0x0f | 0x80 // UUID version 8: made by its own rule
	h[8] = h[8]&0x3f | 0x80 // RFC 9562 variant
	return fmt.Sprintf("%x-%x-%x-%x-%x", h[0:4], h[4:6], h[6:8], h[8:10], h[10:16])
}
