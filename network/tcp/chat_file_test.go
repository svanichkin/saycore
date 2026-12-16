package tcp

import (
	"bufio"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/svanichkin/saycore/core/chat"
)

// lastFile is the last file entry of the chat, ours or the peer's.
func lastFile(local bool) *chat.File {
	ms := chat.Messages()
	for i := len(ms) - 1; i >= 0; i-- {
		if ms[i].File != nil && ms[i].Local == local {
			return ms[i].File
		}
	}
	return nil
}

func lastText() string {
	ms := chat.Messages()
	for i := len(ms) - 1; i >= 0; i-- {
		if ms[i].Text != "" {
			return ms[i].Text
		}
	}
	return ""
}

// downloadsIn saves files received in dir for the test.
func downloadsIn(t *testing.T, dir string) {
	t.Helper()
	SetDownloads(dir)
	t.Cleanup(func() { SetDownloads("") })
}

// serveChat answers on conn as a peer does: each frame to handleChatFrame,
// each file offered taken.
func serveChat(conn net.Conn) { serveChatAnswering(conn, acceptIncoming) }

// serveChatAnswering is serveChat answering each file offered with answer.
func serveChatAnswering(conn net.Conn, answer func(net.Conn, **incomingFile)) {
	br := bufio.NewReader(conn)
	var in *incomingFile
	for {
		t, p, err := readFrame(br)
		if err != nil {
			endIncoming(&in)
			return
		}
		handleChatFrame(conn, t, p, &in)
		if t == frameFileStart && in != nil && answer != nil {
			answer(conn, &in)
		}
	}
}

// autoAccept takes every file offered over a line with no peer answering
// (its sender's waiting results told so), until the test ends.
func autoAccept(t *testing.T) {
	t.Helper()
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	go func() {
		told := map[any]bool{}
		for {
			select {
			case <-stop:
				return
			case <-time.After(time.Millisecond):
			}
			pendingFileResults.Range(func(k, v any) bool {
				if !told[k] {
					told[k] = true
					v.(chan fileResult) <- fileResult{status: fileAccepted}
				}
				return true
			})
		}
	}()
}

// pair is a call's control connection, both ends answering as peers do.
func pair(t *testing.T) (ours net.Conn) {
	t.Helper()
	a, b := net.Pipe()
	t.Cleanup(func() { a.Close(); b.Close() })
	go serveChat(a)
	go serveChat(b)
	return &framedConn{Conn: a}
}

func writeFileOf(t *testing.T, dir, name string, n int) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(strings.Repeat("x", n)), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestFileSent(t *testing.T) {
	dl := t.TempDir()
	downloadsIn(t, dl)
	src := writeFileOf(t, t.TempDir(), "a.txt", 2*fileChunkBytes+10)
	conn := pair(t)
	for k := range 2 { // the second time: another name
		sendFile(conn, src, nil, nil)
		if f := lastFile(true); f == nil || f.State != chat.FileSent || f.Done != int64(2*fileChunkBytes+10) {
			t.Fatalf("send %d: %+v", k, f)
		}
	}
	for _, name := range []string{"a.txt", "a (1).txt"} {
		if b, err := os.ReadFile(filepath.Join(dl, name)); err != nil || len(b) != 2*fileChunkBytes+10 {
			t.Fatalf("%s: %d %v", name, len(b), err)
		}
	}
	if f := lastFile(false); f == nil || f.State != chat.FileReceived {
		t.Fatalf("received %+v", f)
	}

	sendFile(conn, filepath.Join(dl, "none"), nil, nil)
	if f := lastFile(true); f.State != chat.FileFailed || f.AtPeer {
		t.Fatalf("a file not there: %+v", f)
	}
	sendFile(conn, dl, nil, nil)
	if f := lastFile(true); f.State != chat.FileFailed || f.Reason != chat.NotRegular {
		t.Fatalf("a folder: %+v", f)
	}

	// the peer cannot save it: told as soon as it says so
	ro := filepath.Join(t.TempDir(), "ro")
	os.Mkdir(ro, 0o500)
	t.Cleanup(func() { os.Chmod(ro, 0o700) })
	downloadsIn(t, ro)
	big := writeFileOf(t, t.TempDir(), "big.bin", 6*fileChunkBytes)
	sendFile(conn, big, newAdaptiveFilePacer(), nil)
	if f := lastFile(true); f.State != chat.FileFailed || !f.AtPeer {
		t.Fatalf("the peer's failure: %+v", f)
	}
}

// failConn fails its writes after left of them.
type failConn struct {
	net.Conn
	left int
}

func (c *failConn) Write(b []byte) (int, error) {
	if c.left == 0 {
		return 0, errors.New("broken")
	}
	c.left--
	return len(b), nil
}

// dumb takes frames and says nothing.
type dumb struct{ net.Conn }

func (dumb) Write(b []byte) (int, error) { return len(b), nil }

func TestFileSendFailures(t *testing.T) {
	autoAccept(t)
	src := writeFileOf(t, t.TempDir(), "a.txt", 10)
	for writes, what := range map[int]string{0: "the start", 2: "a chunk", 4: "the end"} {
		sendFile(&failConn{left: writes}, src, nil, nil)
		if f := lastFile(true); f.State != chat.FileFailed {
			t.Errorf("%s not written: %+v", what, f)
		}
	}

	was := fileResultTimeout
	fileResultTimeout = 10 * time.Millisecond
	t.Cleanup(func() { fileResultTimeout = was })
	sendFile(dumb{}, src, nil, nil)
	if f := lastFile(true); f.State != chat.FileUnconfirmed {
		t.Fatalf("never confirmed: %+v", f)
	}

	// the peer says no once all is there
	a, b := net.Pipe()
	defer a.Close()
	go serveChat(a)
	go func() {
		br := bufio.NewReader(b)
		for {
			ty, p, err := readFrame(br)
			if err != nil {
				return
			}
			if ty == frameFileStart {
				writeFrame(b, frameFileAccept, p[:4])
			}
			if ty == frameFileEnd {
				writeFrame(b, frameFileResult, encodeFileResult(binary.BigEndian.Uint32(p), fileResultFailed, "disk full"))
			}
		}
	}()
	sendFile(a, src, nil, nil)
	if f := lastFile(true); f.State != chat.FileFailed || f.Reason != "disk full" || !f.AtPeer {
		t.Fatalf("refused at the end: %+v", f)
	}

	// a read that fails; a name longer than a frame takes
	wasOpen := openFile
	t.Cleanup(func() { openFile = wasOpen })
	openFile = func(string) (fs.File, error) { return badFile{}, nil }
	sendFile(dumb{}, "/x/"+strings.Repeat("я", 200), nil, nil)
	if f := lastFile(true); f.State != chat.FileFailed || f.Reason != "bad disk" || len(f.Name) > 255 {
		t.Fatalf("a read failed: %+v", f)
	}
}

type badFile struct{}

func (badFile) Stat() (fs.FileInfo, error) { return badInfo{}, nil }
func (badFile) Read([]byte) (int, error)   { return 0, errors.New("bad disk") }
func (badFile) Close() error               { return nil }

type badInfo struct{ fs.FileInfo }

func (badInfo) Mode() fs.FileMode { return 0 }
func (badInfo) Size() int64       { return 5 }

// frames the receiver is given one by one: headers, chunks, ends that
// make no sense are dropped or refused.
func TestFileReceiveEdges(t *testing.T) {
	dl := t.TempDir()
	downloadsIn(t, dl)
	var in *incomingFile
	start := func(id uint32, total int64, name string) []byte {
		p := make([]byte, 14+len(name))
		binary.BigEndian.PutUint32(p, id)
		binary.BigEndian.PutUint64(p[4:], uint64(total))
		binary.BigEndian.PutUint16(p[12:], uint16(len(name)))
		copy(p[14:], name)
		return p
	}
	chunk := func(id uint32, off int64, data string) []byte {
		p := make([]byte, 12+len(data))
		binary.BigEndian.PutUint32(p, id)
		binary.BigEndian.PutUint64(p[4:], uint64(off))
		copy(p[12:], data)
		return p
	}
	end := func(id uint32) []byte { return binary.BigEndian.AppendUint32(nil, id) }
	h := func(ty byte, p []byte) { handleChatFrame(nil, ty, p, &in) }
	take := func() { acceptIncoming(nil, &in) }

	h(frameChat, []byte("hi"))
	if lastText() != "hi" {
		t.Fatal("a message not shown")
	}
	h(frameFileResult, []byte{1})
	h(frameFileResult, encodeFileResult(999, fileResultSaved, strings.Repeat("x", 600)))
	ch := make(chan fileResult) // nobody waits: dropped
	pendingFileResults.Store(uint32(998), ch)
	h(frameFileResult, encodeFileResult(998, fileResultSaved, ""))
	pendingFileResults.Delete(uint32(998))

	h(frameFileStart, []byte{1})
	h(frameFileStart, start(1, 5, ""))
	h(frameFileStart, start(1, 5, ".."))
	if in != nil {
		t.Fatal("a file begun of a bad header")
	}
	h(frameFileChunk, chunk(1, 0, "x")) // none begun
	h(frameFileEnd, end(1))

	h(frameFileStart, start(1, 5, "a.txt"))
	h(frameFileStart, start(2, 5, "b.txt")) // another: the first interrupted
	if in == nil || in.id != 2 || in.file != nil {
		t.Fatal("the second not offered")
	}
	h(frameFileChunk, chunk(2, 0, "x")) // not taken yet: dropped
	h(frameFileEnd, end(2))
	if in == nil || in.received != 0 {
		t.Fatal("a file not taken written")
	}
	take()
	take()                                   // taken already: nothing more
	h(frameFileChunk, chunk(2, 3, "xx"))     // not where it is
	h(frameFileChunk, chunk(2, 0, "xxxxxx")) // more than it said
	h(frameFileEnd, []byte{0})               // not an end
	h(frameFileEnd, end(2))                  // incomplete
	if f := lastFile(false); f.State != chat.FileFailed || !strings.Contains(f.Reason, "incomplete") {
		t.Fatalf("incomplete: %+v", f)
	}

	// the part cannot be written, closed, renamed
	h(frameFileStart, start(3, 5, "c.txt"))
	take()
	in.file.Close()
	h(frameFileChunk, chunk(3, 0, "xx"))
	if f := lastFile(false); f.State != chat.FileFailed || in != nil {
		t.Fatalf("not written: %+v", f)
	}
	h(frameFileStart, start(4, 0, "d.txt"))
	take()
	in.file.Close()
	h(frameFileEnd, end(4))
	if f := lastFile(false); f.State != chat.FileFailed {
		t.Fatalf("not closed: %+v", f)
	}
	h(frameFileStart, start(5, 0, "e.txt"))
	take()
	os.Remove(in.tmp)
	os.Mkdir(filepath.Join(dl, "e.txt"), 0o700) // not where it goes either
	os.WriteFile(filepath.Join(dl, "e.txt", "x"), nil, 0o600)
	os.Remove(filepath.Join(dl, "e.txt", "x"))
	h(frameFileEnd, end(5))
	if f := lastFile(false); f.State != chat.FileFailed {
		t.Fatalf("not renamed: %+v", f)
	}

	// nowhere to save: the folder a file, or not writable, or no home
	file := filepath.Join(dl, "file")
	os.WriteFile(file, nil, 0o600)
	SetDownloads(filepath.Join(file, "sub"))
	h(frameFileStart, start(6, 1, "f.txt"))
	take()
	ro := filepath.Join(t.TempDir(), "ro")
	os.Mkdir(ro, 0o500)
	t.Cleanup(func() { os.Chmod(ro, 0o700) })
	SetDownloads(ro)
	h(frameFileStart, start(7, 1, "g.txt"))
	take()
	SetDownloads("")
	t.Setenv("HOME", "")
	h(frameFileStart, start(8, 1, "h.txt"))
	take()
	if in != nil {
		t.Fatal("begun with nowhere to save")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	if dir, err := downloadsDir(); err != nil || dir != filepath.Join(home, "Downloads") {
		t.Fatal(dir, err)
	}

	// told back over a broken line: logged
	broken, other := net.Pipe()
	other.Close()
	handleChatFrame(broken, frameFileStart, start(9, 0, ""), &in)
}

// The call's chat actions: a message to the peer, a file; a message that
// cannot go is noted.
func TestChatActions(t *testing.T) {
	a, b := net.Pipe()
	got := make(chan string, 1)
	go func() {
		br := bufio.NewReader(b)
		if ty, p, err := readFrame(br); err == nil && ty == frameChat {
			got <- string(p)
		}
		io.Copy(io.Discard, b)
	}()
	var in *incomingFile
	installChatActions(a, nil, &in, nil)
	defer chat.SetActions(nil, nil)
	chat.SendText("hello")
	if <-got != "hello" {
		t.Fatal("not sent")
	}
	chat.SendFile(filepath.Join(t.TempDir(), "none"))
	a.Close()
	b.Close()
	chat.SendText("lost")
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		noted := false
		for _, m := range chat.Messages() {
			noted = noted || m.Note != nil && m.Note.Kind == chat.NoteSendFailed
		}
		if noted {
			break
		}
		if time.Now().After(end) {
			t.Fatal("a lost message not noted")
		}
	}
}
