package chat

import (
	"testing"
	"time"
)

func TestTransferRateFollowsTheLastSeconds(t *testing.T) {
	var r transferRate
	start := time.Now()
	var speed float64
	// 1 MB/s for 3 s, then 4 MB/s for 3 s, a chunk every 50 ms.
	sent := int64(0)
	for i := 1; i <= 120; i++ {
		rate := int64(1 << 20)
		if i > 60 {
			rate = 4 << 20
		}
		sent += rate / 20
		speed = r.observe(sent, start.Add(time.Duration(i)*50*time.Millisecond))
		if i == 60 && (speed < 0.9*(1<<20) || speed > 1.1*(1<<20)) {
			t.Fatalf("after 3 s at 1 MB/s: %.0f B/s", speed)
		}
	}
	if speed < 3.6*(1<<20) || speed > 4.4*(1<<20) {
		t.Fatalf("after 3 s at 4 MB/s: %.0f B/s", speed)
	}
	// A new transfer starts over.
	if got := r.observe(0, start.Add(10*time.Second)); got != 0 {
		t.Fatalf("new transfer: %.0f B/s, want 0", got)
	}
}

// lastMessages returns the chat entries' texts and sides.
func lastMessages() []Message {
	state.RLock()
	defer state.RUnlock()
	return append([]Message(nil), state.messages...)
}

func TestSentFileShowsProgressInItsChatEntry(t *testing.T) {
	SetActions(func(string) {}, func(string) {})
	defer SetActions(nil, nil)
	state.Lock()
	state.messages = nil
	state.Unlock()
	if !SendFile("/tmp/report.pdf") {
		t.Fatal("first file refused")
	}

	Sending(File{Name: "/tmp/report.pdf", State: FileSending, Total: 10 << 20})
	Sending(File{Name: "/tmp/report.pdf", State: FileSending, Done: 3 << 20, Total: 10 << 20})
	m := lastMessages()
	if len(m) != 1 || !m[0].Local || m[0].File == nil || m[0].File.Name != "report.pdf" || m[0].File.State != FileSending || m[0].File.Done != 3<<20 {
		t.Fatalf("entries %+v", m)
	}
	// A second file waits.
	if SendFile("/tmp/other.bin") {
		t.Fatal("a second file started while one is being sent")
	}
	Sending(File{Name: "report.pdf", State: FileConfirming})
	FinishSending(File{Name: "report.pdf", State: FileSent, Total: 10 << 20})
	m = lastMessages()
	if m[0].File.State != FileSent || len(m) != 2 || m[1].File == nil || m[1].File.State != FileWaiting {
		t.Fatalf("entries after the send: %+v", m)
	}
	if !SendFile("/tmp/other.bin") {
		t.Fatal("next file refused after the first one finished")
	}
	FinishSending(File{State: FileSent})
}

func TestReceivedFileShowsProgressInItsChatEntry(t *testing.T) {
	SetActions(func(string) {}, func(string) {})
	defer SetActions(nil, nil)
	state.Lock()
	state.messages = nil
	state.Unlock()

	Receiving("photo.jpg", 0, 4<<20)
	Add("hello", false) // the chat goes on meanwhile
	Receiving("photo.jpg", 1<<20, 4<<20)
	m := lastMessages()
	if len(m) != 2 || m[0].Local || m[0].File == nil || m[0].File.State != FileReceiving || m[0].File.Done != 1<<20 {
		t.Fatalf("entries %+v", m)
	}
	FinishReceiving(File{Name: "photo.jpg", State: FileReceived, Total: 4 << 20})
	m = lastMessages()
	if len(m) != 2 || m[0].File.State != FileReceived {
		t.Fatalf("entries after the receive: %+v", m)
	}
}

func TestLiveEntryFollowsHistoryTrim(t *testing.T) {
	SetActions(func(string) {}, func(string) {})
	defer SetActions(nil, nil)
	state.Lock()
	state.messages = nil
	state.Unlock()
	Receiving("big.iso", 0, 1<<30)
	for i := 0; i < historyLimit+20; i++ {
		Add("x", true)
	}
	Receiving("big.iso", 1<<29, 1<<30)
	m := lastMessages()
	found := 0
	for _, e := range m {
		if e.File != nil && e.File.Name == "big.iso" {
			found++
		}
	}
	if found != 1 || len(m) > historyLimit {
		t.Fatalf("%d progress entries in %d messages", found, len(m))
	}
	FinishReceiving(File{State: FileReceived})
}

// Nothing of a conversation is kept: a call's chat is gone as the call
// ends, and the next one begins empty (another peer sees none of it).
func TestEachCallItsOwnChat(t *testing.T) {
	SetActions(func(string) {}, func(string) {})
	Add("to Bob", true)
	if ms := Messages(); len(ms) != 1 || ms[0].Text != "to Bob" {
		t.Fatalf("in the call: %+v", ms)
	}
	SetActions(nil, nil)
	if ms := Messages(); len(ms) != 0 {
		t.Fatalf("kept after the call: %+v", ms)
	}
	SetActions(func(string) {}, func(string) {})
	defer SetActions(nil, nil)
	if ms := Messages(); len(ms) != 0 {
		t.Fatalf("the next call shows the one before: %+v", ms)
	}
}
