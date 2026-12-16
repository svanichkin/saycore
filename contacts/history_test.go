package contacts

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A call is a file in its peer's folder, named by its minute; read back
// as written, the newest first, a second of the same minute apart.
func TestCallHistory(t *testing.T) {
	dir := t.TempDir()
	at := time.Date(2026, 12, 9, 7, 52, 30, 0, time.Local)
	in := Call{Peer: "200:ab12::1", From: "200:ab12::1", To: "201::2", At: at, Duration: 252 * time.Second, Answered: true}
	path, err := WriteCall(dir, in)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(dir, "200꞉ab12꞉꞉1", "2026-12-09 07꞉52.txt"); path != want {
		t.Fatalf("written to %s, want %s", path, want)
	}
	data, _ := os.ReadFile(path)
	if string(data) != "duration: 4:12\nstatus: answered\n" {
		t.Fatalf("the file: %q", data)
	}
	out := Call{Peer: "200:ab12::1", From: "201::2", To: "200:ab12::1", At: at.Add(10 * time.Second)}
	second, err := WriteCall(dir, out)
	if err != nil || filepath.Base(second) != "2026-12-09 07꞉52 2.txt" {
		t.Fatalf("the second of the minute: %s, %v", second, err)
	}
	if _, err := WriteCall(dir, Call{At: at}); err == nil {
		t.Fatal("a call with no address written")
	}
	_ = os.WriteFile(filepath.Join(dir, "200꞉ab12꞉꞉1", "notes.md"), nil, 0o644) // not a call
	_ = os.WriteFile(filepath.Join(dir, "loose.txt"), nil, 0o644)               // not in a peer's folder

	calls := ReadCalls(dir)
	if len(calls) != 2 {
		t.Fatalf("%d calls read: %+v", len(calls), calls)
	}
	got := calls[1]
	if got.Peer != in.Peer || !got.At.Equal(at.Truncate(time.Minute)) || got.Duration != in.Duration || !got.Answered {
		t.Fatalf("read %+v, wrote %+v", got, in)
	}
	if calls[0].Path != second || calls[0].Answered || calls[0].Duration != 0 {
		t.Fatalf("not the newest first: %+v", calls)
	}
	if _, ok := readAttr(path, attrPrefix+fromAttr); ok { // where files take attributes
		if !got.Incoming() || got.To != "201::2" || calls[0].Incoming() {
			t.Fatalf("who called whom: %+v, %+v", got, calls[0])
		}
	}
	if len(ReadCalls(filepath.Join(dir, "none"))) != 0 {
		t.Fatal("calls in no folder")
	}
}

func TestClock(t *testing.T) {
	for d, s := range map[time.Duration]string{0: "0:00", 59 * time.Second: "0:59", 252 * time.Second: "4:12", 3723 * time.Second: "1:02:03"} {
		if got := Clock(d); got != s {
			t.Errorf("Clock(%v) = %q, want %q", d, got, s)
		}
		if got := parseClock(s); got != d {
			t.Errorf("parseClock(%q) = %v, want %v", s, got, d)
		}
	}
	if parseClock("x:1") != 0 {
		t.Error("not a clock read as one")
	}
}

// The history is history in the folder of cards, unless another is chosen.
func TestHistoryDir(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(filepath.Join(dir, "config-contacts.json"), filepath.Join(dir, "cards"), "", 0, nil)
	if got := s.HistoryDir(); got != filepath.Join(dir, "cards", "history") {
		t.Fatalf("the history in %s", got)
	}
	other := filepath.Join(dir, "elsewhere")
	if err := s.UseHistory(other); err != nil {
		t.Fatal(err)
	}
	if s.HistoryDir() != other {
		t.Fatalf("the history in %s, chosen %s", s.HistoryDir(), other)
	}
	again, _ := LoadSettings(filepath.Join(dir, "config-contacts.json"))
	if again.History != other {
		t.Fatal("the folder chosen not kept")
	}
}
