//go:build !debug

package logs

import (
	"bytes"
	"log"
	"os"
	"strings"
	"testing"

	"github.com/svanichkin/saycore/conf"
)

// A release build writes no [debug] or [trace] lines, even with -log
// debug; other lines are written.
func TestReleaseBuildHasNoDebugLines(t *testing.T) {
	var out bytes.Buffer
	l := log.New(Writer(&out), "", log.LstdFlags|log.Lmicroseconds)
	l.Printf("[debug] screen 96x45: call")
	l.Printf("[trace] voice #5 playing")
	l.Printf("[p2p] connected")
	if s := out.String(); strings.Contains(s, "[debug]") || strings.Contains(s, "[trace]") || !strings.Contains(s, "[p2p] connected") {
		t.Fatalf("written: %q", s)
	}
}

// Verbose lines only when asked, [debug] and [trace] never in a release.
func TestLogV(t *testing.T) {
	var out bytes.Buffer
	log.SetOutput(&out)
	defer log.SetOutput(os.Stderr)
	defer func() { conf.Verbose = false }()
	LogV("[p2p] quiet")
	conf.Verbose = true
	LogV("[p2p] said %d", 1)
	LogV("[debug] not in a release")
	if s := out.String(); strings.Contains(s, "quiet") || !strings.Contains(s, "said 1") || strings.Contains(s, "[debug]") {
		t.Fatalf("logged %q", s)
	}
}
