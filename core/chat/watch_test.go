package chat

import "testing"

// Watchers hear the changes and a call's chat beginning and ending until
// they stop; lines and notes, sent with a call, not without.
func TestWatchAndSend(t *testing.T) {
	SetActions(nil, nil)
	defer SetActions(nil, nil)
	changes, calls := 0, []bool{}
	stopW := Watch(func() { changes++ })
	stopC := WatchCall(func(on bool) { calls = append(calls, on) })
	if Connected() || SendText("no one") || SendFile("/tmp/x") {
		t.Fatal("sent with no call")
	}
	Add("   ", false) // nothing to say: nothing
	sent := make(chan string, 2)
	SetActions(func(s string) { sent <- s }, func(string) {})
	if !Connected() || !SendText("hi") || <-sent != "hi" {
		t.Fatal("not sent")
	}
	AddNote(NoteCodecs, "opus", "amrnb")
	ms := Messages()
	if len(ms) != 2 || ms[0].Text != "hi" || !ms[0].Local || ms[1].Note.Kind != NoteCodecs {
		t.Fatalf("%+v", ms)
	}
	stopW()
	stopC()
	n := changes
	SetActions(nil, nil)
	if changes != n || len(calls) != 1 || !calls[0] {
		t.Fatalf("heard after stopping: %d %v", changes, calls)
	}
}
