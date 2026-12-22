package contacts

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// The history of calls is plain files, to be synced with the folder they
// are in as anything else: a folder a peer's address (its colons ꞉, as no
// system refuses), in it a file a call, named by when it began
// ("2026-12-09 07꞉52.txt", the local time; " 2" and on after it for a
// second call in the same minute). The file says how long the call went
// and whether it was answered:
//
//	duration: 4:12
//	status: answered
//
// ("not answered": nobody took it; the duration then 0:00). Who called
// whom is its attributes user.from and user.to, the two addresses (as a
// card's mark: no attribute on Plan 9 or a file system without them, the
// way of the call then not known). The folder is history in the folder of
// cards, unless another was chosen (Store.UseHistory).

// historyFolder is the history's folder in the folder of cards.
const historyFolder = "history"

// The attributes of a call's file: the address that called, and the one
// called.
const (
	fromAttr = "from"
	toAttr   = "to"
)

// colon stands for the colons of an address and a time in a file's name.
const colon = "꞉"

// Call is a call in the history.
type Call struct {
	Peer     string // the other side's address (its folder's)
	From, To string // who called whom ("": not known, no attributes)
	At       time.Time
	Duration time.Duration
	Answered bool
	Path     string    // its file (read; "" to write)
	n        int       // its number in its minute (" 2": 2)
	mod      time.Time // when its file was written: the order within a minute
}

// Incoming reports whether the peer called us.
func (c Call) Incoming() bool { return c.From != "" && c.From == c.Peer }

// historyTime is a call file's name before its extension (the minute).
const historyTime = "2006-01-02 15" + colon + "04"

// WriteCall writes a call into the history in dir; its file.
func WriteCall(dir string, c Call) (string, error) {
	if c.Peer == "" {
		return "", errors.New("a call with no address")
	}
	folder := filepath.Join(dir, strings.ReplaceAll(c.Peer, ":", colon))
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return "", err
	}
	status := "not answered"
	if c.Answered {
		status = "answered"
	}
	text := fmt.Sprintf("duration: %s\nstatus: %s\n", Clock(c.Duration), status)
	base := c.At.Local().Format(historyTime)
	for i := 1; ; i++ {
		name := base
		if i > 1 {
			name = fmt.Sprintf("%s %d", base, i)
		}
		path := filepath.Join(folder, name+".txt")
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(err, fs.ErrExist) {
			continue // a call of the same minute
		}
		if err != nil {
			return "", err
		}
		_, err = f.WriteString(text)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return "", err
		}
		// No attributes (Plan 9, a file system without them): the way of
		// the call is not known, the call is still there.
		_ = setAttr(path, fromAttr, c.From)
		_ = setAttr(path, toAttr, c.To)
		return path, nil
	}
}

// ReadCalls reads the history in dir, the newest first (none: none).
func ReadCalls(dir string) []Call {
	folders, _ := os.ReadDir(dir)
	var calls []Call
	for _, f := range folders {
		if !f.IsDir() {
			continue
		}
		peer := strings.ReplaceAll(f.Name(), colon, ":")
		files, _ := os.ReadDir(filepath.Join(dir, f.Name()))
		for _, e := range files {
			if c, ok := readCall(filepath.Join(dir, f.Name(), e.Name()), peer); ok {
				calls = append(calls, c)
			}
		}
	}
	slices.SortStableFunc(calls, func(a, b Call) int {
		if c := b.At.Compare(a.At); c != 0 {
			return c
		}
		if c := b.mod.Compare(a.mod); c != 0 {
			return c // the minute's calls with others: as they were written
		}
		return b.n - a.n // " 2" after the first of the minute
	})
	return calls
}

// readCall reads a call's file (false: not one).
func readCall(path, peer string) (Call, bool) {
	name, ok := strings.CutSuffix(filepath.Base(path), ".txt")
	if !ok {
		return Call{}, false
	}
	n := 1
	if i := strings.LastIndexByte(name, ' '); i >= len(historyTime) {
		if _, err := fmt.Sscanf(name[i+1:], "%d", &n); err != nil {
			return Call{}, false
		}
		name = name[:i] // " 2": a second of the minute
	}
	at, err := time.ParseInLocation(historyTime, name, time.Local)
	if err != nil {
		return Call{}, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return Call{}, false
	}
	c := Call{Peer: peer, At: at, Path: path, n: n}
	if fi, err := os.Stat(path); err == nil {
		c.mod = fi.ModTime()
	}
	for _, line := range strings.Split(string(data), "\n") {
		k, v, _ := strings.Cut(line, ":")
		switch v = strings.TrimSpace(v); strings.TrimSpace(k) {
		case "duration":
			c.Duration = parseClock(v)
		case "status":
			c.Answered = v == "answered"
		}
	}
	c.From, _ = getAttr(path, fromAttr)
	c.To, _ = getAttr(path, toAttr)
	return c, true
}

// Clock is a duration as a call's: "4:12", "1:02:03".
func Clock(d time.Duration) string {
	s := int(d.Round(time.Second) / time.Second)
	if s >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
	}
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

// parseClock reads Clock's (0: not one).
func parseClock(v string) time.Duration {
	var s int
	for _, p := range strings.Split(v, ":") {
		var n int
		if _, err := fmt.Sscanf(p, "%d", &n); err != nil {
			return 0
		}
		s = s*60 + n
	}
	return time.Duration(s) * time.Second
}

// HistoryDir is the folder of the history: the one chosen, else history
// in the folder of cards.
func (s *Store) HistoryDir() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.historyDirLocked()
}

func (s *Store) historyDirLocked() string {
	if s.settings.History != "" && !FolderFixed() {
		return s.settings.History
	}
	if d := fixed.Load(); d != nil { // the app's own, wherever the cards are
		return filepath.Join(*d, historyFolder)
	}
	return filepath.Join(s.dirLocked(), historyFolder)
}

// UseHistory makes dir (made if missing) the folder of the history.
func (s *Store) UseHistory(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.settings.History = dir
	if err := s.settings.Save(); err != nil {
		return err
	}
	s.publishLocked()
	return nil
}
