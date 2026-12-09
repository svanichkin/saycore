package account

import (
	"bufio"
	"errors"
	"io"
	"net"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestLineRoundTrip(t *testing.T) {
	proof := strings.Repeat("eyJhbGciOiJFUzI1NiJ9.x y=z%", 200)
	m := Request(TopUp, "method", "apple", "proof", proof)
	line := m.Line()
	if strings.Count(line, "\n") != 1 || !strings.HasSuffix(line, "\n") || !IsAccount(line) {
		t.Fatalf("not one line: %q", line[:60])
	}
	got, ok := Parse(line)
	if !ok || got.Op != TopUp || got.Get("method") != "apple" || got.Get("proof") != proof || got.Int("proto") != Proto {
		t.Fatalf("got %+v", got.Op)
	}
	if _, ok := Parse("HELLO me\n"); ok {
		t.Fatal("HELLO parsed")
	}
	if l := New(OK, "methods", "apple,ton").List("methods"); len(l) != 2 || l[1] != "ton" {
		t.Fatalf("list %v", l)
	}
}

func TestReadLineBound(t *testing.T) {
	long := strings.Repeat("a", MaxLine+10) + "\n"
	if _, err := ReadLine(bufio.NewReaderSize(strings.NewReader(long), 4096)); !errors.Is(err, ErrLong) {
		t.Fatalf("err %v", err)
	}
	l, err := ReadLine(bufio.NewReader(strings.NewReader("ACCOUNT INFO\nmore")))
	if err != nil || l != "ACCOUNT INFO\n" {
		t.Fatalf("%q %v", l, err)
	}
}

func TestToken(t *testing.T) {
	a := Token("200:1234::1")
	if a != Token("[200:1234:0::1]") {
		t.Fatal("one address, two tokens")
	}
	if a == Token("200:1234::2") {
		t.Fatal("two addresses, one token")
	}
	if !regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-8[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`).MatchString(a) {
		t.Fatalf("not a version 8 UUID: %s", a)
	}
}

// serve answers one connection with reply (or closes it on "").
func serve(t *testing.T, reply string) func() (net.Conn, error) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		ReadLine(bufio.NewReader(c))
		io.WriteString(c, reply)
		c.Close()
	}()
	return func() (net.Conn, error) { return net.Dial("tcp", ln.Addr().String()) }
}

func TestAsk(t *testing.T) {
	r, err := Ask(serve(t, New(OK, "balance", "42", "unit", "min").Line()), Request(Info), time.Second)
	if err != nil || r.Int("balance") != 42 || r.Get("unit") != "min" {
		t.Fatalf("%+v %v", r, err)
	}
	_, err = Ask(serve(t, Refusal(402, "proof not valid").Line()), Request(TopUp), time.Second)
	var e *Error
	if !errors.As(err, &e) || e.Code != 402 || e.Reason != "proof not valid" {
		t.Fatalf("refusal: %v", err)
	}
	if _, err := Ask(serve(t, ""), Request(Info), time.Second); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("a service of 21: %v", err)
	}
}
