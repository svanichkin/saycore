// Package logs is the core's log: what is logged always (log.Printf), only
// when asked (LogV), or only in a debug build ([debug] and [trace] lines).
package logs

import (
	"io"
	"log"
	"strings"

	"github.com/svanichkin/saycore/conf"
	"github.com/svanichkin/saycore/dbg"
)

// debugLine reports whether a log line (its message, after any timestamp)
// is a debug build's: [debug] or [trace].
func debugLine(msg string) bool {
	return strings.HasPrefix(msg, "[debug]") || strings.HasPrefix(msg, "[trace]")
}

// LogV prints a formatted log message only when verbose logging is enabled.
// A release build (see package dbg) has no [debug] and [trace] lines at all.
func LogV(format string, args ...interface{}) {
	if !conf.Verbose || !dbg.On && debugLine(format) {
		return
	}
	log.Printf(format, args...)
}

// prefixLen is the length of the timestamp log.Logger puts before each
// message (log.LstdFlags | log.Lmicroseconds: "2006/01/02 15:04:05.000000 ").
const prefixLen = len("2006/01/02 15:04:05.000000 ")

// Writer is w for log.SetOutput: in a release build without the [debug] and
// [trace] lines (log.Logger writes one line per Write).
func Writer(w io.Writer) io.Writer {
	if dbg.On {
		return w
	}
	return filter{w}
}

type filter struct{ w io.Writer }

func (f filter) Write(p []byte) (int, error) {
	if msg := p[min(len(p), prefixLen):]; debugLine(string(msg[:min(len(msg), 7)])) {
		return len(p), nil
	}
	return f.w.Write(p)
}
