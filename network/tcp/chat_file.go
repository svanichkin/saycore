package tcp

import (
	"encoding/binary"
	"fmt"
	"github.com/svanichkin/saycore/core/chat"
	"io"
	"io/fs"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// fileChunkBytes is the file data per frame: the largest that fits the
// 16-bit frame length together with the chunk header (id and offset).
const fileChunkBytes = 60 * 1024

// File transfer pacing. TCP alone would fill every queue on the path and
// delay the call's audio and video, which share it; the pacer instead keeps
// the extra delay it causes small (a delay-based controller like LEDBAT,
// which background downloads use). The control connection's ping/pong is
// the probe: it travels in the same TCP stream as the file data, so its RTT
// grows as soon as the file builds a queue.
const (
	fileRateStart     = 1 << 20   // bytes/s
	fileRateMin       = 64 * 1024 // bytes/s
	fileRateIncrease  = 1.25      // per clean probe
	fileRateDecrease  = 0.7       // when the queue or media loss grows
	fileQueueTarget   = 40 * time.Millisecond
	fileQueueSevere   = 200 * time.Millisecond
	fileLossThreshold = 0.02
	fileLossSevere    = 0.05
	fileSeverePause   = 200 * time.Millisecond
	fileProbeInterval = 250 * time.Millisecond // ping interval while a file is sent
	// fileBurstCredit lets the pacer catch up after sleeping too long (the
	// Windows timer ticks every ~15.6 ms), so the average rate holds.
	fileBurstCredit = 20 * time.Millisecond
	// The base RTT is the minimum over rttBuckets of rttBucketSpan: long
	// enough that a transfer's own queue does not become the baseline.
	rttBucketSpan = 30 * time.Second
	rttBuckets    = 10
)

var nextTransferID atomic.Uint32

type adaptiveFilePacer struct {
	mu          sync.Mutex
	rate        float64 // bytes/s
	rttMin      [rttBuckets]time.Duration
	rttBucket   int
	rttBucketAt time.Time
	activeFiles int
	next        time.Time // when the next chunk may go (token bucket)
	pauseUntil  time.Time
	limited     bool      // the rate held the sender back since the last probe
	holdUntil   time.Time // after a decrease: probes still show the old queue
}

func newAdaptiveFilePacer() *adaptiveFilePacer {
	return &adaptiveFilePacer{rate: fileRateStart}
}

func (p *adaptiveFilePacer) beginFile() {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.activeFiles++
	p.limited = false
	p.mu.Unlock()
}

func (p *adaptiveFilePacer) endFile() {
	if p == nil {
		return
	}
	p.mu.Lock()
	if p.activeFiles > 0 {
		p.activeFiles--
	}
	p.mu.Unlock()
}

// active reports whether a file is being sent (the keepalive then probes
// more often).
func (p *adaptiveFilePacer) active() bool {
	if p == nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.activeFiles > 0
}

// baseRTT is the smallest RTT seen recently: the path without our queue.
func (p *adaptiveFilePacer) baseRTT() time.Duration {
	var base time.Duration
	for _, r := range p.rttMin {
		if r > 0 && (base == 0 || r < base) {
			base = r
		}
	}
	return base
}

func (p *adaptiveFilePacer) recordRTT(rtt time.Duration, now time.Time) {
	if p.rttBucketAt.IsZero() {
		p.rttBucketAt = now
	}
	for now.Sub(p.rttBucketAt) >= rttBucketSpan {
		p.rttBucket = (p.rttBucket + 1) % rttBuckets
		p.rttMin[p.rttBucket] = 0
		p.rttBucketAt = p.rttBucketAt.Add(rttBucketSpan)
	}
	if cur := p.rttMin[p.rttBucket]; cur == 0 || rtt < cur {
		p.rttMin[p.rttBucket] = rtt
	}
}

// observe adapts the rate to one probe: the control connection's RTT and
// the media loss the peer reports.
func (p *adaptiveFilePacer) observe(rtt time.Duration, loss float64) {
	p.observeAt(rtt, loss, time.Now())
}

func (p *adaptiveFilePacer) observeAt(rtt time.Duration, loss float64, now time.Time) {
	if p == nil || rtt <= 0 {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.recordRTT(rtt, now)
	if p.activeFiles == 0 {
		return
	}
	queue := rtt - p.baseRTT()
	limited := p.limited
	p.limited = false
	if now.Before(p.holdUntil) {
		// Probes sent before the last decrease still see the queue it
		// is draining: one decrease per round trip, not one per probe.
		return
	}
	switch {
	case loss >= fileLossSevere || queue > fileQueueSevere:
		p.rate *= 0.5
		p.pauseUntil = now.Add(fileSeverePause)
		p.holdUntil = now.Add(rtt + fileSeverePause)
	case loss >= fileLossThreshold || queue > fileQueueTarget:
		p.rate *= fileRateDecrease
		p.holdUntil = now.Add(rtt)
	case limited:
		// Grow only while the rate holds the sender back: a slow disk or
		// a small file must not leave a huge rate for the next burst.
		p.rate *= fileRateIncrease
	}
	p.rate = max(p.rate, fileRateMin)
}

// waitAfterChunk paces the transfer: a token bucket at the current rate.
func (p *adaptiveFilePacer) waitAfterChunk(n int) {
	if p == nil || n <= 0 {
		return
	}
	p.mu.Lock()
	now := time.Now()
	start := p.next
	if earliest := now.Add(-fileBurstCredit); start.Before(earliest) {
		start = earliest
	}
	if start.Before(p.pauseUntil) {
		start = p.pauseUntil
	}
	p.next = start.Add(time.Duration(float64(n) / p.rate * float64(time.Second)))
	wait := p.next.Sub(now)
	if wait > 0 {
		p.limited = true
	}
	p.mu.Unlock()
	if wait > time.Millisecond {
		time.Sleep(wait)
	}
}

// incomingFile is the file the peer offers (file nil: our answer awaited),
// then the one coming (its part, tmp, being written).
type incomingFile struct {
	id       uint32
	name     string
	total    int64
	received int64
	tmp      string
	file     *os.File
	began    time.Time
}

// File transfer outcome reported by the receiver in a frameFileResult:
// [id:4][status:1][utf-8 error message].
const (
	fileResultSaved     byte = 0
	fileResultFailed    byte = 1
	fileResultDeclined  byte = 2 // the file offered is not taken
	fileResultCancelled byte = 3 // the receiver stopped it while it came
	// fileAccepted is no status sent: frameFileAccept, told to the sending
	// goroutine as its results are.
	fileAccepted byte = 0xff
)

// fileResultTimeout bounds how long the sender waits for the receiver to
// confirm a file after the last chunk was written (a test's own: shorter).
var fileResultTimeout = 60 * time.Second

// openFile opens a file to send (a test's own).
var openFile = func(path string) (fs.File, error) { return os.Open(path) }

type fileResult struct {
	status byte
	msg    string
}

// pendingFileResults routes the receiver's answers (taken, saved, failed,
// declined, stopped) to the sending goroutine.
var pendingFileResults sync.Map // uint32 transfer id → chan fileResult

func encodeFileResult(id uint32, status byte, msg string) []byte {
	if len(msg) > 512 {
		msg = msg[:512]
	}
	out := make([]byte, 5+len(msg))
	binary.BigEndian.PutUint32(out[:4], id)
	out[4] = status
	copy(out[5:], msg)
	return out
}

// incomingMu guards a call's incoming file: the control stream's frames
// and the user's answers (accept, decline, stop) change it.
var incomingMu sync.Mutex

// sendCancel stops the file being offered or sent (nil: none): the user's
// CancelSending closes it.
var sendCancel struct {
	sync.Mutex
	ch chan struct{}
}

func setSendCancel(ch chan struct{}) {
	sendCancel.Lock()
	sendCancel.ch = ch
	sendCancel.Unlock()
}

func cancelSending() {
	sendCancel.Lock()
	if ch := sendCancel.ch; ch != nil {
		close(ch)
		sendCancel.ch = nil
	}
	sendCancel.Unlock()
}

// installChatActions gives the call's chat its handlers: a message, a file
// sent (waiting for the peer's answer until done: the call is over), our
// answer to a file the peer offers, a file stopped either way.
func installChatActions(conn net.Conn, pacer *adaptiveFilePacer, incoming **incomingFile, done <-chan struct{}) {
	chat.SetActions(func(text string) {
		if err := writeFrameSafe(conn, frameChat, []byte(text)); err != nil {
			chat.AddNote(chat.NoteSendFailed, err.Error())
			return
		}
	}, func(path string) { sendFile(conn, path, pacer, done) })
	chat.SetFileActions(func(accept bool) {
		if accept {
			acceptIncoming(conn, incoming)
		} else {
			stopIncoming(conn, incoming)
		}
	}, cancelSending, func() { stopIncoming(conn, incoming) })
}

// replyFile tells the sender of file id how it went here.
func replyFile(conn net.Conn, id uint32, status byte, msg string) {
	if conn == nil {
		return
	}
	if err := writeFrameSafe(conn, frameFileResult, encodeFileResult(id, status, msg)); err != nil {
		log.Printf("[file] result send failed: %v", err)
	}
}

// acceptIncoming takes the file the peer offers: its part made in the
// downloads, the sender told to send it (frameFileAccept).
func acceptIncoming(conn net.Conn, incoming **incomingFile) {
	incomingMu.Lock()
	defer incomingMu.Unlock()
	f := *incoming
	if f == nil || f.file != nil {
		return
	}
	fail := func(msg string) {
		*incoming = nil
		chat.FinishReceiving(chat.File{Name: f.name, State: chat.FileFailed, Reason: msg})
		replyFile(conn, f.id, fileResultFailed, msg)
	}
	dir, err := downloadsDir()
	if err != nil {
		fail(err.Error())
		return
	}
	// A unique name: transfer ids restart with every call, and a part
	// left by an interrupted transfer must not block the next one.
	part, err := os.CreateTemp(dir, "."+f.name+".*.part")
	if err != nil {
		fail(err.Error())
		return
	}
	f.file, f.tmp, f.began = part, part.Name(), time.Now()
	if conn != nil {
		if err := writeFrameSafe(conn, frameFileAccept, binary.BigEndian.AppendUint32(nil, f.id)); err != nil {
			closeIncoming(incoming)
			chat.FinishReceiving(chat.File{Name: f.name, State: chat.FileFailed, Reason: err.Error()})
			return
		}
	}
	chat.Receiving(f.name, 0, f.total)
}

// stopIncoming declines the file the peer offers, or stops the one coming
// (its part deleted); the sender is told.
func stopIncoming(conn net.Conn, incoming **incomingFile) {
	incomingMu.Lock()
	defer incomingMu.Unlock()
	f := *incoming
	if f == nil {
		return
	}
	status, state := fileResultDeclined, chat.FileDeclined
	if f.file != nil {
		status, state = fileResultCancelled, chat.FileCancelled
	}
	closeIncoming(incoming)
	chat.FinishReceiving(chat.File{Name: f.name, State: state, Done: f.received, Total: f.total})
	replyFile(conn, f.id, status, "")
}

// handleChatFrame processes chat and file frames. conn is used to answer
// the sender of a file (taken, saved, failed, declined, stopped).
func handleChatFrame(conn net.Conn, t byte, payload []byte, incoming **incomingFile) {
	reply := func(id uint32, status byte, msg string) { replyFile(conn, id, status, msg) }
	fail := func(id uint32, name, msg string) {
		chat.FinishReceiving(chat.File{Name: name, State: chat.FileFailed, Reason: msg})
		reply(id, fileResultFailed, msg)
	}
	switch t {
	case frameChat:
		chat.Add(string(payload), false)
		return
	case frameFileResult, frameFileAccept:
		if t == frameFileAccept && len(payload) == 4 {
			payload = append(payload, fileAccepted)
		}
		if len(payload) < 5 {
			return
		}
		id := binary.BigEndian.Uint32(payload[:4])
		if ch, ok := pendingFileResults.Load(id); ok {
			select {
			case ch.(chan fileResult) <- fileResult{status: payload[4], msg: string(payload[5:])}:
			default:
			}
		}
		return
	}
	incomingMu.Lock()
	defer incomingMu.Unlock()
	switch t {
	case frameFileStart: // an offer: our answer asked (acceptIncoming, stopIncoming)
		if len(payload) < 14 {
			return
		}
		id := binary.BigEndian.Uint32(payload[:4])
		total := int64(binary.BigEndian.Uint64(payload[4:12]))
		nameLen := int(binary.BigEndian.Uint16(payload[12:14]))
		if total < 0 || nameLen == 0 || nameLen > 255 || len(payload) != 14+nameLen {
			reply(id, fileResultFailed, "invalid file header")
			return
		}
		name := filepath.Base(strings.TrimSpace(string(payload[14:])))
		if name == "." || name == ".." || name == string(filepath.Separator) || name == "" {
			reply(id, fileResultFailed, "invalid file name")
			return
		}
		abortIncoming(incoming)
		*incoming = &incomingFile{id: id, name: name, total: total}
		chat.Offered(name, total)
	case frameFileCancel: // the sender stopped it
		f := *incoming
		if f == nil || len(payload) != 4 || binary.BigEndian.Uint32(payload) != f.id {
			return
		}
		closeIncoming(incoming)
		chat.FinishReceiving(chat.File{Name: f.name, State: chat.FileCancelled, Done: f.received, Total: f.total, AtPeer: true})
	case frameFileChunk:
		f := *incoming
		if f == nil || f.file == nil || len(payload) < 12 || binary.BigEndian.Uint32(payload[:4]) != f.id {
			return
		}
		offset := int64(binary.BigEndian.Uint64(payload[4:12]))
		chunk := payload[12:]
		if offset != f.received || f.received+int64(len(chunk)) > f.total {
			return
		}
		n, err := f.file.Write(chunk)
		f.received += int64(n)
		chat.Receiving(f.name, f.received, f.total)
		// (a file's Write says why whenever it writes less)
		if err != nil {
			closeIncoming(incoming)
			fail(f.id, f.name, err.Error())
		}
	case frameFileEnd:
		f := *incoming
		if f == nil || f.file == nil || len(payload) != 4 || binary.BigEndian.Uint32(payload) != f.id {
			return
		}
		*incoming = nil
		if err := f.file.Close(); err != nil {
			os.Remove(f.tmp)
			fail(f.id, f.name, err.Error())
			return
		}
		if f.received != f.total {
			os.Remove(f.tmp)
			fail(f.id, f.name, fmt.Sprintf("incomplete (%d of %d bytes)", f.received, f.total))
			return
		}
		dest := uniqueDownloadPath(filepath.Join(filepath.Dir(f.tmp), f.name))
		if err := os.Rename(f.tmp, dest); err != nil {
			os.Remove(f.tmp)
			fail(f.id, f.name, err.Error())
			return
		}
		chat.FinishReceiving(chat.File{Name: dest, State: chat.FileReceived, Done: f.received, Total: f.received, Took: time.Since(f.began)})
		reply(f.id, fileResultSaved, "")
	}
}

// abortIncoming drops a file offered or still being received (a new file
// replaced it, or the call ended) and says so in its chat entry.
func abortIncoming(incoming **incomingFile) {
	if *incoming == nil {
		return
	}
	chat.FinishReceiving(chat.File{Name: (*incoming).name, State: chat.FileInterrupted})
	closeIncoming(incoming)
}

// endIncoming is abortIncoming as a call ends (the user's answers may be
// at it).
func endIncoming(incoming **incomingFile) {
	incomingMu.Lock()
	abortIncoming(incoming)
	incomingMu.Unlock()
}

// closeIncoming deletes the partial file of an incoming transfer.
func closeIncoming(incoming **incomingFile) {
	if *incoming == nil {
		return
	}
	if f := (*incoming).file; f != nil {
		_ = f.Close()
		_ = os.Remove((*incoming).tmp)
	}
	*incoming = nil
}

// sendFile offers path to the peer and, once it takes it, streams it; a
// single chat entry tells how it goes and how it ended: declined, stopped
// by either side, saved (the receiver confirms) or why not. done: the
// call is over (nothing more said).
func sendFile(conn net.Conn, path string, pacer *adaptiveFilePacer, done <-chan struct{}) {
	name := filepath.Base(path)
	var size int64
	fail := func(reason string, atPeer bool) {
		chat.FinishSending(chat.File{Name: name, State: chat.FileFailed, Total: size, Reason: reason, AtPeer: atPeer})
	}
	finish := func(state string, atPeer bool, sent int64) {
		chat.FinishSending(chat.File{Name: name, State: state, Done: sent, Total: size, AtPeer: atPeer})
	}

	f, err := openFile(path)
	if err != nil {
		fail(err.Error(), false)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		fail(chat.NotRegular, false)
		return
	}
	size = info.Size()
	if len(name) > 255 {
		name = name[len(name)-255:]
	}

	id := nextTransferID.Add(1)
	results := make(chan fileResult, 1)
	pendingFileResults.Store(id, results)
	defer pendingFileResults.Delete(id)
	cancel := make(chan struct{})
	setSendCancel(cancel)
	defer setSendCancel(nil)
	stop := func(sent int64) { // we stop it: the peer told
		if err := writeFrameSafe(conn, frameFileCancel, binary.BigEndian.AppendUint32(nil, id)); err != nil {
			log.Printf("[file] cancel send failed: %v", err)
		}
		finish(chat.FileCancelled, false, sent)
	}

	start := make([]byte, 14+len(name))
	binary.BigEndian.PutUint32(start[:4], id)
	binary.BigEndian.PutUint64(start[4:12], uint64(size))
	binary.BigEndian.PutUint16(start[12:14], uint16(len(name)))
	copy(start[14:], name)
	if err := writeFrameSafe(conn, frameFileStart, start); err != nil {
		fail(err.Error(), false)
		return
	}

	// Its answer, for as long as the call lasts.
	chat.Sending(chat.File{Name: name, State: chat.FileAsking, Total: size})
	select {
	case res := <-results:
		switch res.status {
		case fileAccepted:
		case fileResultDeclined, fileResultCancelled:
			finish(chat.FileDeclined, true, 0)
			return
		default:
			fail(res.msg, true)
			return
		}
	case <-cancel:
		stop(0)
		return
	case <-done:
		return
	}

	pacer.beginFile()
	defer pacer.endFile()
	chat.Sending(chat.File{Name: name, State: chat.FileSending, Total: size})
	began := time.Now()
	buf := make([]byte, fileChunkBytes)
	var sent int64
	for {
		// The receiver reports failures (e.g. a full disk) and its stop as
		// soon as they happen; ours stops it too.
		select {
		case res := <-results:
			switch res.status {
			case fileResultCancelled:
				finish(chat.FileCancelled, true, sent)
				return
			case fileResultFailed:
				fail(res.msg, true)
				return
			}
		case <-cancel:
			stop(sent)
			return
		case <-done:
			return
		default:
		}
		n, readErr := f.Read(buf)
		if n > 0 {
			chunk := make([]byte, 12+n)
			binary.BigEndian.PutUint32(chunk[:4], id)
			binary.BigEndian.PutUint64(chunk[4:12], uint64(sent))
			copy(chunk[12:], buf[:n])
			if err := writeFrameSafe(conn, frameFileChunk, chunk); err != nil {
				fail(err.Error(), false)
				return
			}
			sent += int64(n)
			chat.Sending(chat.File{Name: name, State: chat.FileSending, Done: sent, Total: size})
			pacer.waitAfterChunk(n)
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			fail(readErr.Error(), false)
			return
		}
	}
	end := make([]byte, 4)
	binary.BigEndian.PutUint32(end, id)
	if err := writeFrameSafe(conn, frameFileEnd, end); err != nil {
		fail(err.Error(), false)
		return
	}

	setSendCancel(nil)              // all of it gone: no stopping it now
	sentAll := func(state string) { // the final chat entry: size and time
		chat.FinishSending(chat.File{Name: name, State: state, Done: size, Total: size, Took: time.Since(began)})
	}
	chat.Sending(chat.File{Name: name, State: chat.FileConfirming, Done: sent, Total: size})
	for {
		select {
		case res := <-results:
			switch res.status {
			case fileResultSaved:
				sentAll(chat.FileSent)
			case fileResultCancelled:
				finish(chat.FileCancelled, true, sent)
			default:
				fail(res.msg, true)
			}
			return
		case <-done:
			return
		case <-time.After(fileResultTimeout):
			sentAll(chat.FileUnconfirmed)
			return
		}
	}
}

var downloads atomic.Pointer[string]

// SetDownloads is the folder files received in a call's chat are saved in
// ("": the user's Downloads; a phone's app names one the user reaches).
func SetDownloads(dir string) { downloads.Store(&dir) }

// downloadsDir is where a file received is saved (SetDownloads), made.
func downloadsDir() (string, error) {
	var dir string
	if p := downloads.Load(); p != nil {
		dir = *p
	}
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, "Downloads")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

func uniqueDownloadPath(path string) string {
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return path
	}
	ext := filepath.Ext(path)
	stem := strings.TrimSuffix(path, ext)
	for i := 1; ; i++ {
		candidate := fmt.Sprintf("%s (%d)%s", stem, i, ext)
		if _, err := os.Stat(candidate); os.IsNotExist(err) {
			return candidate
		}
	}
}
