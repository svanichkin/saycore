//go:build !debug

package logs

import (
	"bytes"
	"log"
	"strings"
	"testing"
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
