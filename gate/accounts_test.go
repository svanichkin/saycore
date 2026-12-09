package gate

import (
	"errors"
	"net"
	"testing"
	"time"

	"github.com/svanichkin/saycore/network/account"
)

// book is an Accounts of one method, "voucher": a proof is a voucher code
// worth 10, good once.
type book struct {
	balance map[string]int64
	used    map[string]bool
}

func (b *book) Info(caller string) (Balance, error) {
	return Balance{Amount: b.balance[caller], Unit: "min", Methods: []string{"voucher"}}, nil
}

func (b *book) TopUp(caller, method, proof string) (Balance, error) {
	if method != "voucher" {
		return Balance{}, &Refusal{404, "unknown method"}
	}
	if b.used[proof] {
		return Balance{}, &Refusal{409, "already counted"}
	}
	b.used[proof] = true
	b.balance[caller] += 10
	bal, _ := b.Info(caller)
	bal.Added = 10
	return bal, nil
}

func (b *book) Deposit(caller, method string) (Payment, error) {
	if method != "voucher" {
		return Payment{}, errors.New("database down")
	}
	return Payment{Method: method, To: "the shop", Memo: AccountToken(caller), URI: "https://example.org/buy"}, nil
}

func TestAccounts(t *testing.T) {
	b := &book{balance: map[string]int64{}, used: map[string]bool{}}
	_, nw := newServer(t, func(c *Config) { c.Accounts = b })
	dial := func() (net.Conn, error) { return net.Dial("tcp", nw.tcpAddr.String()) }
	ask := func(op string, kv ...string) (account.Message, error) {
		return account.Ask(dial, account.Request(op, kv...), 2*time.Second)
	}

	r, err := ask(account.Info)
	if err != nil || r.Int("balance") != 0 || r.Get("unit") != "min" || r.Get("methods") != "voucher" {
		t.Fatalf("info: %+v %v", r, err)
	}
	r, err = ask(account.TopUp, "method", "voucher", "proof", "CODE-1")
	if err != nil || r.Int("balance") != 10 || r.Int("added") != 10 {
		t.Fatalf("top up: %+v %v", r, err)
	}
	var e *account.Error
	if _, err = ask(account.TopUp, "method", "voucher", "proof", "CODE-1"); !errors.As(err, &e) || e.Code != 409 {
		t.Fatalf("the same voucher twice: %v", err)
	}
	if _, err = ask(account.TopUp, "method", "voucher"); !errors.As(err, &e) || e.Code != 400 {
		t.Fatalf("no proof: %v", err)
	}
	r, err = ask(account.Deposit, "method", "voucher")
	if err != nil || r.Get("to") != "the shop" || r.Get("memo") != account.Token("127.0.0.1") || r.Get("uri") == "" {
		t.Fatalf("deposit: %+v %v", r, err)
	}
	if _, err = ask(account.Deposit, "method", "other"); !errors.As(err, &e) || e.Code != 500 || e.Reason != "account error" {
		t.Fatalf("an internal error shown as is: %v", err)
	}
	if _, err = ask("STEAL"); !errors.As(err, &e) || e.Code != 400 {
		t.Fatalf("unknown op: %v", err)
	}
}

func TestNoAccounts(t *testing.T) {
	_, nw := newServer(t, nil)
	dial := func() (net.Conn, error) { return net.Dial("tcp", nw.tcpAddr.String()) }
	_, err := account.Ask(dial, account.Request(account.Info), 2*time.Second)
	var e *account.Error
	if !errors.As(err, &e) || e.Code != 501 {
		t.Fatalf("err %v", err)
	}
}
