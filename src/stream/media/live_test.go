package media

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/schollz/croc/v11/src/stream"
)

func TestStreamQualityAndMutedDeviceArguments(t *testing.T) {
	for _, tc := range []struct {
		q    Quality
		size string
	}{{Quality480p, "640x480"}, {Quality720p, "1280x720"}, {Quality1080p, "1920x1080"}} {
		capture := Capture{Profile: stream.Profile{Video: true, Audio: true}, Quality: tc.q, TestSource: true}
		args, err := capture.arguments()
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(strings.Join(args, " "), "testsrc2=size="+tc.size) {
			t.Fatal("wrong source resolution", args)
		}
	}
	capture := Capture{Camera: "must-not-open-camera", Microphone: "must-not-open-microphone", Profile: stream.Profile{Video: true, Audio: true}, Quality: Quality720p, VideoOff: true, AudioOff: true, Discontinuity: true, TimestampOffset: 3 * time.Second}
	args, err := capture.arguments()
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(args, " ")
	for _, bad := range []string{"must-not-open", "dshow", "v4l2", "-f pulse"} {
		if strings.Contains(joined, bad) {
			t.Fatal("muted device was opened", joined)
		}
	}
	for _, required := range []string{"color=c=black:s=1280x720", "anullsrc=r=48000:cl=mono", "initial_discontinuity", "-output_ts_offset 3.000000"} {
		if !strings.Contains(joined, required) {
			t.Fatal("missing mute/clock setting", joined)
		}
	}
	if _, err := (Capture{Profile: stream.Profile{Video: true}, Quality: "1080p;unknown", TestSource: true}).arguments(); err == nil {
		t.Fatal("arbitrary encoder settings accepted")
	}
}

func TestStreamLiveCaptureSerialRestarts(t *testing.T) {
	live := NewLiveCapture(Capture{Profile: stream.Profile{Video: true, Audio: true}, Quality: Quality720p, TestSource: true})
	states := make(chan Capture, 8)
	var active, max atomic.Int64
	live.publish = func(c Capture, ctx context.Context, emit func([]byte) error) error {
		count := active.Add(1)
		defer active.Add(-1)
		if count > max.Load() {
			max.Store(count)
		}
		states <- c
		packet := make([]byte, 188)
		packet[0] = 0x47
		if err := emit(packet); err != nil {
			return err
		}
		<-ctx.Done()
		return ctx.Err()
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- live.Publish(ctx, func([]byte) error { return nil }) }()
	next := func() Capture {
		t.Helper()
		select {
		case state := <-states:
			return state
		case <-time.After(2 * time.Second):
			t.Fatal("capture restart timed out")
			return Capture{}
		}
	}
	first := next()
	if first.Quality != Quality720p {
		t.Fatal(first)
	}
	if _, ok := live.Command("/mic"); !ok {
		t.Fatal("missing microphone command")
	}
	muted := next()
	if !muted.AudioOff || muted.VideoOff {
		t.Fatal("microphone mute affected camera")
	}
	live.Command("/camera")
	off := next()
	if !off.VideoOff || !off.AudioOff {
		t.Fatal("both devices were not disabled")
	}
	live.Command("/quality 1080p")
	hd := next()
	if hd.Quality != Quality1080p || hd.TimestampOffset < first.TimestampOffset {
		t.Fatal("quality/clock did not update")
	}
	if max.Load() != 1 {
		t.Fatal("old and new captures overlapped")
	}
	before := live.Status()
	live.Command("/quality arbitrary")
	if live.Status() != before {
		t.Fatal("invalid quality changed capture state")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("capture did not stop")
	}
	if active.Load() != 0 {
		t.Fatal("capture worker remained after stop")
	}
}
