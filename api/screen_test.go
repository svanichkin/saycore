package api

import (
	"testing"

	"github.com/svanichkin/saycore/core/screen"
)

type window struct{ phone }

// A window set before the node is up stays the calls' screen as Listen comes
// after it; nil is the app's own views.
func TestListenKeepsTheScreen(t *testing.T) {
	defer SetScreen(nil)
	SetScreen(window{})
	_ = Listen(nil) // no node here: an error, after the screen is settled
	if _, ok := screen.Get().(window); !ok {
		t.Fatalf("the calls' screen: %T", screen.Get())
	}
	SetScreen(nil)
	if _, ok := screen.Get().(phone); !ok {
		t.Fatalf("none set: %T", screen.Get())
	}
}
