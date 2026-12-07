package media

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/schollz/croc/v11/src/stream"
)

func TestCaptureArgumentsDoNotOpenDisabledDevices(t *testing.T) {
	a, e := (Capture{Camera: "/dev/video0", Microphone: "must-not-be-opened", Profile: stream.Profile{Video: true}}).arguments()
	if e != nil {
		t.Fatal(e)
	}
	args := strings.Join(a, " ")
	if strings.Contains(args, "pulse") || strings.Contains(args, "must-not-be-opened") || strings.Contains(args, "-c:a") {
		t.Fatal("disabled microphone captured", args)
	}
	a, e = (Capture{Microphone: "default", Profile: stream.Profile{Audio: true}}).arguments()
	if e != nil {
		t.Fatal(e)
	}
	if strings.Contains(strings.Join(a, " "), "v4l2") {
		t.Fatal("audio-only opens camera")
	}
	name := "camera; touch /tmp/not-a-command"
	a, e = (Capture{Camera: name, Profile: stream.Profile{Video: true}}).arguments()
	if e != nil {
		t.Fatal(e)
	}
	found := false
	for _, arg := range a {
		if arg == name || arg == "video="+name {
			found = true
		}
	}
	if !found {
		t.Fatal("device name was interpreted instead of preserved as one argument")
	}
}

func TestFFmpegSyntheticProfiles(t *testing.T) {
	if os.Getenv("CROC_STREAM_MEDIA_TEST") != "1" {
		t.Skip("set CROC_STREAM_MEDIA_TEST=1 to exercise installed FFmpeg/ffprobe")
	}
	ffmpeg, e := FindTool("ffmpeg")
	if e != nil {
		t.Fatal(e)
	}
	ffprobe, e := FindTool("ffprobe")
	if e != nil {
		t.Fatal(e)
	}
	for _, profile := range []stream.Profile{{Video: true}, {Audio: true}, {Video: true, Audio: true}} {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		path := filepath.Join(t.TempDir(), "capture.ts")
		file, e := os.Create(path)
		if e != nil {
			cancel()
			t.Fatal(e)
		}
		end := errors.New("enough test data")
		started := time.Now()
		packets := 0
		e = (Capture{FFmpeg: ffmpeg, Profile: profile, TestSource: true}).Publish(ctx, func(b []byte) error {
			if len(b) == 0 || len(b) > stream.MaxPayload || len(b)%188 != 0 {
				return errors.New("bad TS grouping")
			}
			packets++
			if _, err := file.Write(b); err != nil {
				return err
			}
			if time.Since(started) > 2*time.Second {
				return end
			}
			return nil
		})
		file.Close()
		cancel()
		if !errors.Is(e, end) || packets < 5 {
			t.Fatalf("capture: %v, %d packets", e, packets)
		}
		probeCtx, stopProbe := context.WithTimeout(context.Background(), 5*time.Second)
		output, e := exec.CommandContext(probeCtx, ffprobe, "-v", "error", "-show_entries", "stream=codec_name,width,height,sample_rate,channels", "-of", "json", path).Output()
		stopProbe()
		if e != nil {
			t.Fatal(e)
		}
		var report struct {
			Streams []struct {
				Codec      string `json:"codec_name"`
				Width      int    `json:"width"`
				Height     int    `json:"height"`
				SampleRate string `json:"sample_rate"`
				Channels   int    `json:"channels"`
			}
		}
		if e = json.Unmarshal(output, &report); e != nil {
			t.Fatal(e)
		}
		video, audio := false, false
		for _, s := range report.Streams {
			switch s.Codec {
			case "h264":
				video = true
				if s.Width != 640 || s.Height != 480 {
					t.Fatal("wrong resolution", s)
				}
			case "aac":
				audio = true
				if s.SampleRate != "48000" || s.Channels != 1 {
					t.Fatal("wrong audio profile", s)
				}
			default:
				t.Fatal("unexpected codec", s.Codec)
			}
		}
		if video != profile.Video || audio != profile.Audio {
			t.Fatalf("wrong tracks: %s", output)
		}
		decodeCtx, stopDecode := context.WithTimeout(context.Background(), 5*time.Second)
		decoded, e := exec.CommandContext(decodeCtx, ffmpeg, "-v", "error", "-i", path, "-f", "null", "-").CombinedOutput()
		stopDecode()
		if e != nil {
			t.Fatalf("decode failed: %v %s", e, decoded)
		}
	}
}

func TestFFplayCancellation(t *testing.T) {
	if os.Getenv("CROC_STREAM_MEDIA_TEST") != "1" {
		t.Skip("requires installed ffplay")
	}
	t.Setenv("SDL_VIDEODRIVER", "dummy")
	t.Setenv("SDL_AUDIODRIVER", "dummy")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- (Viewer{}).Play(ctx, stream.Profile{Video: true}, make(chan []byte), func() { close(ready) })
	}()
	select {
	case <-ready:
	case e := <-done:
		t.Fatal(e)
	case <-time.After(3 * time.Second):
		t.Fatal("player did not start")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("player did not stop")
	}
}

func TestFFplayConsumesSyntheticMedia(t *testing.T) {
	if os.Getenv("CROC_STREAM_MEDIA_TEST") != "1" {
		t.Skip("requires installed ffmpeg/ffplay")
	}
	t.Setenv("SDL_VIDEODRIVER", "dummy")
	t.Setenv("SDL_AUDIODRIVER", "dummy")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	packets := make(chan []byte, 32)
	ready := make(chan struct{})
	playerDone := make(chan error, 1)
	profile := stream.Profile{Video: true, Audio: true}
	go func() { playerDone <- (Viewer{}).Play(ctx, profile, packets, func() { close(ready) }) }()
	select {
	case <-ready:
	case e := <-playerDone:
		t.Fatal(e)
	case <-time.After(3 * time.Second):
		t.Fatal("player startup timeout")
	}
	captureDone := make(chan error, 1)
	go func() {
		captureDone <- (Capture{TestSource: true, Profile: profile}).Publish(ctx, func(b []byte) error {
			select {
			case packets <- append([]byte(nil), b...):
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()
	var earlyErr error
	select {
	case earlyErr = <-playerDone:
		playerDone <- earlyErr
		earlyErr = fmt.Errorf("player exited early: %v", earlyErr)
	case earlyErr = <-captureDone:
		captureDone <- earlyErr
		earlyErr = fmt.Errorf("capture exited early: %v", earlyErr)
	case <-time.After(3 * time.Second):
	}
	cancel()
	for _, done := range []chan error{captureDone, playerDone} {
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("child process did not stop")
		}
	}
	if earlyErr != nil {
		t.Fatal(earlyErr)
	}
}
