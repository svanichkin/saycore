package api

import (
	"errors"
	"testing"
	"time"

	"github.com/svanichkin/saycore/core"
	"github.com/svanichkin/saycore/network/tcp"
)

func TestDialOf(t *testing.T) {
	for s := core.DialCalling; s <= core.DialIncompatible; s++ {
		if dialSteps[s] == "" {
			t.Errorf("step %d has no name", s)
		}
	}
	if got, want := *dialOf(core.DialEvent{Step: core.DialFailed, Target: "x", Err: errors.New("no route"), Retry: 5 * time.Second}), (Dial{Step: DialFailed, Target: "x", Retry: 5, Reason: "no route"}); got != want {
		t.Errorf("%+v, want %+v", got, want)
	}
	if d := dialOf(core.DialEvent{Step: core.DialIncompatible, Err: &tcp.IncompatibleError{Peer: tcp.PeerInfo{App: "1.0", Proto: 3}}}); d.PeerApp != "1.0" || d.PeerProto != 3 || d.OurProto != tcp.ProtocolVersion {
		t.Errorf("incompatible: %+v", d)
	}
}
