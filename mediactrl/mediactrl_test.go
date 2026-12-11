package mediactrl

import "testing"

// Every switch turns, is told to the listeners (one that panics too), and
// is set back; setting it as it is tells no one.
func TestSwitches(t *testing.T) {
	var told []State
	stop := Subscribe(func(s State) { told = append(told, s) })
	defer stop()
	stopPanic := Subscribe(func(State) { panic("a listener's own") })
	defer stopPanic()
	Subscribe(nil)() // none: nothing

	for _, sw := range []struct {
		get    func() bool
		set    func(bool)
		toggle func() bool
	}{
		{CaptureEnabled, SetCaptureEnabled, ToggleCapture},
		{PlaybackEnabled, SetPlaybackEnabled, TogglePlayback},
		{VideoEnabled, SetVideoEnabled, ToggleVideo},
		{PeerVideoShown, func(on bool) {
			if PeerVideoShown() != on {
				TogglePeerVideo()
			}
		}, TogglePeerVideo},
	} {
		was := sw.get()
		if sw.toggle() == was || sw.get() == was {
			t.Fatal("not turned")
		}
		sw.set(was)
		sw.set(was) // as it is: no one told
		if sw.get() != was {
			t.Fatal("not set back")
		}
	}
	if len(told) != 8 {
		t.Fatalf("told %d times", len(told))
	}
	if s := StateSnapshot(); !s.CaptureEnabled || !s.PlaybackEnabled || !s.VideoEnabled {
		t.Fatalf("%+v", s)
	}
}
