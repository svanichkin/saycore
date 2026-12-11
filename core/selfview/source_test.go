package selfview

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/svanichkin/saycore/codec"
	"github.com/svanichkin/saycore/device"
)

// The camera as the test gives it: one that would not start (asked again),
// a frame of nothing, one too short for its size, as it is (a picture
// taken), bare (a shape chosen), covered; a call taking the camera; its
// frames ending.
func TestCameraSource(t *testing.T) {
	every, retry, start, call := checkEvery, retryAfter, startCamera, inCall
	defer func() { checkEvery, retryAfter, startCamera, inCall = every, retry, start, call }()
	checkEvery, retryAfter = time.Millisecond, time.Millisecond
	var calling atomic.Bool
	inCall = calling.Load
	feed := make(chan chan device.CameraFrame, 64)
	var tries atomic.Int32
	startCamera = func(ctx context.Context) (<-chan device.CameraFrame, error) {
		if tries.Add(1) == 1 {
			return nil, errors.New("busy")
		}
		in, out := make(chan device.CameraFrame), make(chan device.CameraFrame)
		go func() { // as a camera: its frames until stopped or ended
			defer close(out)
			for {
				select {
				case <-ctx.Done():
					return
				case f, ok := <-in:
					if !ok {
						return
					}
					select {
					case out <- f:
					case <-ctx.Done():
						return
					}
				}
			}
		}()
		feed <- in
		return out, nil
	}
	got := make(chan codec.Frame, 16)
	stop := Watch(func(f codec.Frame) {
		select {
		case got <- f:
		default:
		}
	})
	defer func() { // stopped, and the camera with it, before the next test
		stop()
		for end := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
			mu.Lock()
			r := running
			mu.Unlock()
			if !r {
				return
			}
			if time.Now().After(end) {
				t.Fatal("the camera did not stop")
			}
		}
	}()

	ch := <-feed // started the second time
	const w, h = 8, 4
	frame := device.CameraFrame{Width: w, Height: h, Data: make([]byte, 3*w*h)}
	ch <- device.CameraFrame{Width: w, Height: h}                  // nothing: skipped
	ch <- device.CameraFrame{Width: w, Height: h, Data: []byte{1}} // cut short: skipped
	ch <- device.CameraFrame{}                                     // of no size: nothing covered
	ch <- frame                                                    // covered: no face, black
	if f := <-got; f.Width != w {
		t.Fatal("covered")
	}
	SetPlain(true)                                                 // the frames before are done: told in order
	ch <- device.CameraFrame{Width: w, Height: h, Data: []byte{1}} // cut short while a picture is taken: skipped (it crashed)
	ch <- frame
	if f := <-got; f.Width != w {
		t.Fatal("as it is")
	}
	SetPlain(false)
	SetBare(true)
	ch <- frame
	if f := <-got; f.Width != w {
		t.Fatal("bare")
	}
	SetBare(false)
	close(ch) // the camera's frames end: started again
	ch = <-feed
	calling.Store(true) // a call: the camera given up, waited for
	time.Sleep(20 * time.Millisecond)
	calling.Store(false)
	ch = <-feed
	_ = ch
}

func TestNoise(t *testing.T) {
	if len(noise(8, 4)) != 32 {
		t.Fatal("no snow")
	}
}
