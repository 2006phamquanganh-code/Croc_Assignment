package stream_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/schollz/croc/v11/src/stream"
	"github.com/schollz/croc/v11/src/stream/media"
)

func TestFFmpegOverEncryptedUDP(t *testing.T) {
	if os.Getenv("CROC_STREAM_MEDIA_TEST") != "1" {
		t.Skip("requires installed ffmpeg/ffprobe and loopback sockets")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	host, e := stream.Listen("127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer host.Close()
	profile := stream.Profile{Video: true, Audio: true}
	hostDone := make(chan error, 1)
	go func() {
		hostDone <- host.Serve(ctx, stream.Options{Profile: profile}, (media.Capture{Profile: profile, TestSource: true}).Publish)
	}()
	path := filepath.Join(t.TempDir(), "received.ts")
	file, e := os.Create(path)
	if e != nil {
		t.Fatal(e)
	}
	packets := 0
	e = stream.Join(ctx, host.Address(), host.Code, stream.Options{}, func(ctx context.Context, p stream.Profile, input <-chan []byte, ready func()) error {
		ready()
		timer := time.NewTimer(3 * time.Second)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-timer.C:
				return nil
			case b := <-input:
				packets++
				if _, err := file.Write(b); err != nil {
					return err
				}
			}
		}
	})
	file.Close()
	if e != nil {
		t.Fatal(e)
	}
	select {
	case e = <-hostDone:
		if e != nil && !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("capture did not stop")
	}
	if packets < 20 {
		t.Fatal("not enough media received", packets)
	}
	output, e := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-count_frames", "-show_entries", "stream=codec_name,nb_read_frames", "-of", "json", path).Output()
	if e != nil {
		t.Fatal(e)
	}
	var report struct {
		Streams []struct {
			Codec  string `json:"codec_name"`
			Frames string `json:"nb_read_frames"`
		}
	}
	if e = json.Unmarshal(output, &report); e != nil {
		t.Fatal(e)
	}
	if len(report.Streams) != 2 {
		t.Fatalf("missing tracks: %s", output)
	}
	for _, s := range report.Streams {
		if s.Frames == "" || s.Frames == "N/A" || s.Frames == "0" {
			t.Fatalf("no decoded frames: %s", output)
		}
	}
}
