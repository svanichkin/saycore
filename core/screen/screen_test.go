package screen

import (
	"context"
	"testing"

	"github.com/svanichkin/saycore/codec"
)

type window struct{ none }

func (window) Pixels() bool { return true }

// None set: one that shows nothing; set, it; nil: none again.
func TestSet(t *testing.T) {
	defer Set(nil)
	Set(nil)
	if IsSet() {
		t.Fatal("set")
	}
	n := Get()
	if _, ok := n.(none); !ok || n.Pixels() || n.Mono() || n.SetLocal(nil) || n.SetRemote(nil) {
		t.Fatalf("none: %T", n)
	}
	if _, _, ok := n.SelfSlot(); ok {
		t.Fatal("a slot")
	}
	if _, _, ok := n.View(); ok {
		t.Fatal("a view")
	}
	n.ClearFrames()
	n.ClearLocal()
	n.Redraw()
	n.Start(context.Background())
	Set(window{})
	if !IsSet() || !Get().Pixels() {
		t.Fatal("the window not set")
	}
}

// The peer's frames to each watcher until it stops; none watching: nothing.
func TestWatchRemote(t *testing.T) {
	TellRemote(nil) // no one watching
	var a, b int
	stopA := WatchRemote(func(*codec.TextFrame) { a++ })
	stopB := WatchRemote(func(*codec.TextFrame) { b++ })
	TellRemote(&codec.TextFrame{})
	stopA()
	TellRemote(&codec.TextFrame{})
	stopB()
	TellRemote(&codec.TextFrame{})
	if a != 1 || b != 2 {
		t.Fatalf("a %d, b %d", a, b)
	}
}

// A watcher stopped while the frames are being told is not told: two that
// stop each other, whichever is told first, the other is not.
func TestWatchRemoteStoppedMeanwhile(t *testing.T) {
	var stopA, stopB func()
	told := 0
	stopA = WatchRemote(func(*codec.TextFrame) { told++; stopB() })
	stopB = WatchRemote(func(*codec.TextFrame) { told++; stopA() })
	TellRemote(&codec.TextFrame{})
	if told != 1 {
		t.Fatalf("told %d", told)
	}
}
