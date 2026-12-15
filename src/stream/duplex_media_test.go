package stream_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/schollz/croc/v11/src/chat"
	"github.com/schollz/croc/v11/src/stream"
	"github.com/schollz/croc/v11/src/stream/media"
)

// Synthetic sources only. Confirms both received streams decode as H.264/AAC,
// and quality belongs to the sender independently of the other participant.
func TestDuplexFFmpegIndependentQuality(t *testing.T) {
	if os.Getenv("CROC_STREAM_MEDIA_TEST") != "1" {
		t.Skip("requires FFmpeg/ffprobe")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	host, err := stream.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	profile := stream.Profile{Video: true, Audio: true}
	ffmpeg, err := media.FindTool("ffmpeg")
	if err != nil {
		t.Fatal(err)
	}
	pubA := (media.Capture{FFmpeg: ffmpeg, Profile: profile, TestSource: true, Quality: media.Quality720p}).Publish
	pubB := (media.Capture{FFmpeg: ffmpeg, Profile: profile, TestSource: true, Quality: media.Quality480p}).Publish
	pathA, pathB := filepath.Join(t.TempDir(), "at-a.ts"), filepath.Join(t.TempDir(), "at-b.ts")
	var countA, countB atomic.Uint64
	player := func(path string, count *atomic.Uint64) stream.Player {
		return func(ctx context.Context, _ stream.Profile, input <-chan []byte, ready func()) error {
			file, err := os.Create(path)
			if err != nil {
				return err
			}
			defer file.Close()
			ready()
			for {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case packet := <-input:
					if _, err := file.Write(packet); err != nil {
						return err
					}
					count.Add(1)
				}
			}
		}
	}
	playA, playB := player(pathA, &countA), player(pathB, &countB)
	a, b := stream.NewConversation(ctx, nil), stream.NewConversation(ctx, nil)
	if err := a.EnableDuplex(stream.Duplex{Host: true, Profile: profile, Publish: pubA, Play: playA}); err != nil {
		t.Fatal(err)
	}
	if err := b.EnableDuplex(stream.Duplex{Profile: profile, Publish: pubB, Play: playB}); err != nil {
		t.Fatal(err)
	}
	cfg := stream.RelayConfig{OnlyLocal: true}
	a.Start(func(ctx context.Context) error {
		return host.Serve(ctx, stream.Options{Profile: profile, Conversation: a, Relay: cfg, MediaBytesPerSecond: 1250000}, pubA)
	})
	b.Start(func(ctx context.Context) error {
		return stream.Join(ctx, host.Address(), host.Code, stream.Options{Conversation: b, Relay: cfg}, playB)
	})
	defer func() { a.Close(); b.Close(); a.Wait(); b.Wait() }()
	connected := func(s *stream.Conversation) {
		for {
			select {
			case <-ctx.Done():
				t.Fatal("duplex startup timed out")
			case event, ok := <-s.Events():
				if !ok || event.Type == chat.Closed {
					t.Fatal("duplex startup failed", event.Err)
				}
				if event.Type == chat.Connected {
					return
				}
			}
		}
	}
	connected(a)
	connected(b)
	select {
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	case <-time.After(3 * time.Second):
	}
	if countA.Load() == 0 || countB.Load() == 0 {
		t.Fatal("missing one media direction")
	}
	a.Close()
	if err := a.Wait(); err != nil {
		t.Fatal(err)
	}
	if err := b.Wait(); err != nil {
		t.Fatal(err)
	}
	probe, err := media.FindTool("ffprobe")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path          string
		width, height int
	}{{pathA, 640, 480}, {pathB, 1280, 720}} {
		output, err := exec.CommandContext(ctx, probe, "-v", "error", "-count_frames", "-show_entries", "stream=codec_name,width,height,nb_read_frames", "-of", "json", tc.path).Output()
		if err != nil {
			t.Fatal(err)
		}
		var report struct {
			Streams []struct {
				Codec  string `json:"codec_name"`
				Width  int    `json:"width"`
				Height int    `json:"height"`
				Frames string `json:"nb_read_frames"`
			}
		}
		if err := json.Unmarshal(output, &report); err != nil {
			t.Fatal(err)
		}
		video, audio := false, false
		for _, track := range report.Streams {
			frames, _ := strconv.Atoi(track.Frames)
			if track.Codec == "h264" && track.Width == tc.width && track.Height == tc.height && frames > 0 {
				video = true
			}
			if track.Codec == "aac" && frames > 0 {
				audio = true
			}
		}
		if !video || !audio {
			t.Fatal("missing decoded H.264/AAC or wrong independent resolution", string(output))
		}
	}
}
