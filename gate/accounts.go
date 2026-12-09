package gate

import (
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/svanichkin/saycore/network/account"
)

// Accounts keeps the callers' accounts (protocol 22, docs/services.md):
// what a caller has to spend and how it pays. The caller is its Yggdrasil
// address. How a payment is proved is the service's own: method is any
// name ("apple", "google", "ton"…), proof any text, as the caller's app
// sends them. Return a *Refusal to say no with a reason.
type Accounts interface {
	// Info is the caller's balance and the methods taken.
	Info(caller string) (Balance, error)
	// TopUp credits a payment the caller proves it made.
	TopUp(caller, method, proof string) (Balance, error)
	// Deposit says where and how the caller pays by method.
	Deposit(caller, method string) (Payment, error)
}

// Balance is what a caller has to spend.
type Balance struct {
	Amount  int64
	Unit    string   // what Amount counts: "min", "USD-cent"…
	Methods []string // the methods the service takes
	Added   int64    // TopUp: what this payment added
}

// Payment is how to pay by a method.
type Payment struct {
	Method string
	To     string // the address, account or wallet to pay to
	Memo   string // what the payment must carry (a comment, a tag) to be the caller's
	URI    string // the same as a payment link (ton://, bitcoin:…), for a wallet or a QR code
	Note   string // anything else to show: the rate, the minimum
}

// Refusal is an account request refused: a status (402 payment not valid,
// 404 unknown method, 409 already counted…) and why.
type Refusal struct {
	Code   int
	Reason string
}

func (r *Refusal) Error() string { return strconv.Itoa(r.Code) + " " + r.Reason }

// AccountToken is what a caller's payments carry to say they are its
// (account.Token): check it against the caller.
func AccountToken(caller string) string { return account.Token(caller) }

// serveAccount answers one account request and closes the connection.
func (s *Server) serveAccount(conn net.Conn, caller, line string) {
	defer conn.Close()
	reply := s.accountReply(caller, line)
	conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	io.WriteString(conn, reply.Line())
}

func (s *Server) accountReply(caller, line string) account.Message {
	req, ok := account.Parse(line)
	if !ok {
		return account.Refusal(400, "malformed request")
	}
	log := s.log.With("caller", caller, "op", req.Op, "method", req.Get("method"))
	a := s.cfg.Accounts
	if a == nil {
		return account.Refusal(501, "no accounts here")
	}
	var bal Balance
	var err error
	switch req.Op {
	case account.Info:
		bal, err = a.Info(caller)
	case account.TopUp:
		if req.Get("method") == "" || req.Get("proof") == "" {
			return account.Refusal(400, "method and proof needed")
		}
		bal, err = a.TopUp(caller, req.Get("method"), req.Get("proof"))
	case account.Deposit:
		if req.Get("method") == "" {
			return account.Refusal(400, "method needed")
		}
		var p Payment
		if p, err = a.Deposit(caller, req.Get("method")); err == nil {
			log.Info("gate: account deposit")
			return account.New(account.OK, "method", p.Method, "to", p.To, "memo", p.Memo, "uri", p.URI, "note", p.Note)
		}
	default:
		return account.Refusal(400, "unknown request")
	}
	if err != nil {
		var r *Refusal
		if errors.As(err, &r) {
			log.Info("gate: account refused", "code", r.Code, "reason", r.Reason)
			return account.Refusal(r.Code, r.Reason)
		}
		log.Error("gate: account", "err", err)
		return account.Refusal(500, "account error")
	}
	log.Info("gate: account", "balance", bal.Amount, "added", bal.Added)
	m := account.New(account.OK, "balance", strconv.FormatInt(bal.Amount, 10), "unit", bal.Unit,
		"methods", strings.Join(bal.Methods, ","))
	if req.Op == account.TopUp {
		m.Fields["added"] = strconv.FormatInt(bal.Added, 10)
	}
	return m
}
