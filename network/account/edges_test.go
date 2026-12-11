package account

import (
	"errors"
	"net"
	"testing"
	"time"
)

// Empty fields are absent, odd words made safe, a list of none is none.
func TestLineEdges(t *testing.T) {
	m := Message{Op: "TOP UP", Fields: map[string]string{"proof": "", "a=b": "x"}}
	if line := m.Line(); line != "ACCOUNT TOP_UP a_b=x\n" {
		t.Fatalf("%q", line)
	}
	if m.List("none") != nil {
		t.Fatal("a list of none")
	}
	if _, ok := Parse("ACCOUNT   "); ok {
		t.Fatal("no op taken")
	}
	if (&Error{Code: 402, Reason: "no"}).Error() != "account: 402 no" {
		t.Fatal("the error's words")
	}
}

// Ask: no one to dial, a line not written, a read cut short, an answer
// that is not the account's.
func TestAskEdges(t *testing.T) {
	if _, err := Ask(func() (net.Conn, error) { return nil, errors.New("no route") }, Request(Info), time.Second); err == nil {
		t.Fatal("no one dialled")
	}
	closed := func() (net.Conn, error) { a, b := net.Pipe(); b.Close(); return a, nil }
	if _, err := Ask(closed, Request(Info), time.Second); err == nil {
		t.Fatal("written to no one")
	}
	silent := func() (net.Conn, error) {
		a, b := net.Pipe()
		go func() { buf := make([]byte, 256); b.Read(buf) }() // takes the line, says nothing
		return a, nil
	}
	if _, err := Ask(silent, Request(Info), 50*time.Millisecond); err == nil || errors.Is(err, ErrUnsupported) {
		t.Fatalf("a timeout: %v", err)
	}
	if _, err := Ask(serve(t, "HELLO there\n"), Request(Info), time.Second); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("another protocol: %v", err)
	}
	if r, err := Ask(serve(t, "ACCOUNT OK balance=7"), Request(Info), time.Second); err != nil || r.Int("balance") != 7 {
		t.Fatalf("a last line with no end: %+v %v", r, err)
	}
}
