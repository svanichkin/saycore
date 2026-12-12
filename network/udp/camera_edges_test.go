package udp

import (
	"context"
	"errors"
	"math/rand"
	"net"
	"testing"
	"time"

	"github.com/svanichkin/saycore/device"
	"github.com/svanichkin/saycore/mediactrl"
)

// fakeCamera makes startCamera hand out the frames of feed (nil: it
// fails); a camera started ends as feed closes or its context ends, as
// device's does.
func fakeCamera(t *testing.T, feed chan device.CameraFrame) {
	t.Helper()
	was := startCamera
	startCamera = func(ctx context.Context) (<-chan device.CameraFrame, error) {
		if feed == nil {
			return nil, errors.New("no camera")
		}
		c := make(chan device.CameraFrame)
		go func() {
			defer close(c)
			for {
				select {
				case f, ok := <-feed:
					if !ok {
						return
					}
					select {
					case c <- f:
					case <-ctx.Done():
						return
					}
				case <-ctx.Done():
					return
				}
			}
		}()
		return c, nil
	}
	t.Cleanup(func() { startCamera = was })
	mediactrl.SetVideoEnabled(true)
}

func TestCameraEdges(t *testing.T) {
	// a camera that fails to start: no frames, closed at the end
	fakeCamera(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	out := cameraWhileOn(ctx)
	cancel()
	for range out {
	}

	// a camera that goes away, then one whose frame waits as the call ends
	feed := make(chan device.CameraFrame)
	fakeCamera(t, feed)
	ctx, cancel = context.WithCancel(context.Background())
	out = cameraWhileOn(ctx)
	close(feed)
	time.Sleep(20 * time.Millisecond) // it saw the camera go
	feed = make(chan device.CameraFrame)
	fakeCamera(t, feed)
	mediactrl.SetVideoEnabled(false)
	mediactrl.SetVideoEnabled(true) // started again
	feed <- device.CameraFrame{}    // into out's room
	feed <- device.CameraFrame{}    // taken, waiting for room
	time.Sleep(20 * time.Millisecond)
	cancel()
	for range out {
	}
}

func TestNetSimEdges(t *testing.T) {
	stop := make(chan struct{})
	defer close(stop)
	pc := listenUDP(t)
	c := &simPacketConn{PacketConn: pc, start: time.Now(), stop: stop, wake: make(chan struct{}, 1),
		rng: rand.New(rand.NewSource(1)), at: func(time.Duration) netSimState { return netSimState{rate: 10} }}
	for range 20 { // a slow link: its queue full, the rest dropped
		c.WriteTo(make([]byte, 100), pc.LocalAddr())
	}
	if c.due.Len() >= 20 {
		t.Fatalf("%d queued past a full link", c.due.Len())
	}

	stopped := make(chan struct{})
	close(stopped)
	if _, err := (&simPacketConn{stop: stopped}).WriteTo([]byte{1}, pc.LocalAddr()); err != net.ErrClosed {
		t.Fatal("written after the stop")
	}

	// a socket closed: the sending ends
	c.at = func(time.Duration) netSimState { return netSimState{} }
	c.due = nil
	c.WriteTo([]byte{1}, pc.LocalAddr())
	pc.Close()
	c.run()
}
