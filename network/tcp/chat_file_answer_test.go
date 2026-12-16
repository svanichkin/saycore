package tcp

import (
	"bufio"
	"encoding/binary"
	"net"
	"os"
	"testing"
	"time"

	"github.com/svanichkin/saycore/core/chat"
)

// A file is offered and waits for its answer: declined, nothing comes and
// nothing is saved; taken, it comes.
func TestFileDeclined(t *testing.T) {
	dl := t.TempDir()
	downloadsIn(t, dl)
	src := writeFileOf(t, t.TempDir(), "a.txt", 3*fileChunkBytes)
	a, b := net.Pipe()
	t.Cleanup(func() { a.Close(); b.Close() })
	go serveChat(a)
	go serveChatAnswering(b, stopIncoming)
	sendFile(&framedConn{Conn: a}, src, nil, nil)
	if f := lastFile(true); f == nil || f.State != chat.FileDeclined || !f.AtPeer {
		t.Fatalf("ours: %+v", f)
	}
	if f := lastFile(false); f == nil || f.State != chat.FileDeclined || f.AtPeer {
		t.Fatalf("theirs: %+v", f)
	}
	if es, _ := os.ReadDir(dl); len(es) != 0 {
		t.Fatalf("saved: %v", es)
	}
}

// waitFile waits for the last entry of a side to be in state.
func waitFile(t *testing.T, local bool, state string) *chat.File {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		if f := lastFile(local); f != nil && f.State == state {
			return f
		}
	}
	t.Fatalf("not %s: %+v", state, lastFile(local))
	return nil
}

// The sender stops its file while it is asked about and while it goes;
// the receiver is told and keeps no part of it.
func TestFileCancelledBySender(t *testing.T) {
	dl := t.TempDir()
	downloadsIn(t, dl)
	src := writeFileOf(t, t.TempDir(), "a.txt", 40*fileChunkBytes)
	a, b := net.Pipe()
	t.Cleanup(func() { a.Close(); b.Close() })
	go serveChat(a)
	go serveChatAnswering(b, nil) // asked: no answer
	conn := &framedConn{Conn: a}
	done := make(chan struct{})
	go func() { sendFile(conn, src, nil, nil); close(done) }()
	waitFile(t, false, chat.FileOffered)
	waitFile(t, true, chat.FileAsking)
	cancelSending()
	<-done
	if f := lastFile(true); f.State != chat.FileCancelled || f.AtPeer {
		t.Fatalf("ours: %+v", f)
	}
	if f := waitFile(t, false, chat.FileCancelled); !f.AtPeer {
		t.Fatalf("theirs: %+v", f)
	}

	// while it goes (slowly: a pacer at its least)
	c, d := net.Pipe()
	t.Cleanup(func() { c.Close(); d.Close() })
	go serveChat(c)
	go serveChat(d)
	slow := newAdaptiveFilePacer()
	slow.rate = fileRateMin
	done = make(chan struct{})
	go func() { sendFile(&framedConn{Conn: c}, src, slow, nil); close(done) }()
	waitFile(t, true, chat.FileSending)
	cancelSending()
	<-done
	if f := lastFile(true); f.State != chat.FileCancelled || f.AtPeer {
		t.Fatalf("ours, going: %+v", f)
	}
	waitFile(t, false, chat.FileCancelled)
	time.Sleep(20 * time.Millisecond)
	if es, _ := os.ReadDir(dl); len(es) != 0 {
		t.Fatalf("a part left: %v", es)
	}
}

// The receiver stops a file while it comes: the sender stops sending.
func TestFileCancelledByReceiver(t *testing.T) {
	dl := t.TempDir()
	downloadsIn(t, dl)
	src := writeFileOf(t, t.TempDir(), "a.txt", 40*fileChunkBytes)
	a, b := net.Pipe()
	t.Cleanup(func() { a.Close(); b.Close() })
	go serveChat(a)
	var in *incomingFile
	go func() { // the receiver: takes it, stops it after its first chunk
		br := bufio.NewReader(b)
		for {
			ty, p, err := readFrame(br)
			if err != nil {
				endIncoming(&in)
				return
			}
			handleChatFrame(b, ty, p, &in)
			switch ty {
			case frameFileStart:
				acceptIncoming(b, &in)
			case frameFileChunk:
				stopIncoming(b, &in)
			}
		}
	}()
	slow := newAdaptiveFilePacer()
	slow.rate = fileRateMin
	sendFile(&framedConn{Conn: a}, src, slow, nil)
	if f := lastFile(true); f.State != chat.FileCancelled || !f.AtPeer {
		t.Fatalf("ours: %+v", f)
	}
	if f := lastFile(false); f.State != chat.FileCancelled || f.AtPeer {
		t.Fatalf("theirs: %+v", f)
	}
	if es, _ := os.ReadDir(dl); len(es) != 0 {
		t.Fatalf("a part left: %v", es)
	}
}

// The call ends while a file waits for its answer: the sender stops
// waiting.
func TestFileAskingCallOver(t *testing.T) {
	src := writeFileOf(t, t.TempDir(), "a.txt", 10)
	over := make(chan struct{})
	done := make(chan struct{})
	go func() { sendFile(dumb{}, src, nil, over); close(done) }()
	waitFile(t, true, chat.FileAsking)
	close(over)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("still waiting")
	}
}

// The user's answers through the chat: taken, declined, stopped either
// way; none when nothing is offered or goes.
func TestFileAnswersThroughChat(t *testing.T) {
	dl := t.TempDir()
	downloadsIn(t, dl)
	a, b := net.Pipe()
	t.Cleanup(func() { a.Close(); b.Close() })
	var in *incomingFile
	go func() {
		br := bufio.NewReader(a)
		for {
			ty, p, err := readFrame(br)
			if err != nil {
				return
			}
			handleChatFrame(a, ty, p, &in)
		}
	}()
	installChatActions(a, nil, &in, nil)
	t.Cleanup(func() { chat.SetActions(nil, nil) })
	if chat.Answer(true) || chat.CancelReceiving() || chat.CancelSending() {
		t.Fatal("an answer with nothing offered")
	}
	got := make(chan byte, 4)
	go func() {
		br := bufio.NewReader(b)
		for {
			ty, p, err := readFrame(br)
			if err != nil {
				return
			}
			if ty == frameFileResult {
				got <- p[4]
			} else {
				got <- ty
			}
		}
	}()
	offer := func(id uint32) {
		p := make([]byte, 14+5)
		binary.BigEndian.PutUint32(p, id)
		binary.BigEndian.PutUint64(p[4:], 3)
		binary.BigEndian.PutUint16(p[12:], 5)
		copy(p[14:], "a.txt")
		writeFrame(b, frameFileStart, p)
		waitFile(t, false, chat.FileOffered)
	}
	offer(1)
	if !chat.Answer(false) || <-got != fileResultDeclined {
		t.Fatal("not declined")
	}
	waitFile(t, false, chat.FileDeclined)
	offer(2)
	if !chat.Answer(true) || <-got != frameFileAccept {
		t.Fatal("not taken")
	}
	waitFile(t, false, chat.FileReceiving)
	if !chat.CancelReceiving() || <-got != fileResultCancelled {
		t.Fatal("not stopped")
	}
	waitFile(t, false, chat.FileCancelled)
	if es, _ := os.ReadDir(dl); len(es) != 0 {
		t.Fatalf("a part left: %v", es)
	}
}
