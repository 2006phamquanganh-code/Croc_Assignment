package media

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"testing"
	"time"

	"github.com/schollz/croc/v11/src/stream"
)

func TestStreamFullHDAndMutedOutput(t *testing.T) {
	if os.Getenv("CROC_STREAM_MEDIA_TEST") != "1" {
		t.Skip("requires installed FFmpeg/ffprobe")
	}
	for _, muted := range []bool{false, true} {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		path := filepath.Join(t.TempDir(), "fullhd.ts")
		file, err := os.Create(path)
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		end := errors.New("enough samples")
		started := time.Now()
		capture := Capture{Profile: stream.Profile{Video: true, Audio: true}, Quality: Quality1080p, TestSource: !muted, VideoOff: muted, AudioOff: muted, Camera: "must-not-open", Microphone: "must-not-open"}
		err = capture.Publish(ctx, func(b []byte) error {
			if _, err := file.Write(b); err != nil {
				return err
			}
			if time.Since(started) > 1500*time.Millisecond {
				return end
			}
			return nil
		})
		file.Close()
		if !errors.Is(err, end) {
			cancel()
			t.Fatal(err)
		}
		probe, err := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-show_entries", "stream=codec_name,width,height", "-of", "json", path).Output()
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		var report struct {
			Streams []struct {
				Codec  string `json:"codec_name"`
				Width  int    `json:"width"`
				Height int    `json:"height"`
			}
		}
		if err := json.Unmarshal(probe, &report); err != nil {
			cancel()
			t.Fatal(err)
		}
		if len(report.Streams) != 2 {
			cancel()
			t.Fatal("missing tracks")
		}
		for _, track := range report.Streams {
			if track.Codec == "h264" && (track.Width != 1920 || track.Height != 1080) {
				cancel()
				t.Fatal("Full HD output not delivered")
			}
		}
		if muted {
			pixels, err := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-i", path, "-an", "-frames:v", "1", "-pix_fmt", "rgb24", "-f", "rawvideo", "pipe:1").Output()
			if err != nil {
				cancel()
				t.Fatal(err)
			}
			if len(pixels) != 1920*1080*3 {
				cancel()
				t.Fatal("black video did not decode")
			}
			for i := 0; i < len(pixels); i += 997 {
				if pixels[i] > 3 {
					cancel()
					t.Fatal("muted camera did not produce black output")
				}
			}
			volume, err := exec.CommandContext(ctx, "ffmpeg", "-hide_banner", "-i", path, "-vn", "-af", "volumedetect", "-f", "null", "-").CombinedOutput()
			if err != nil {
				cancel()
				t.Fatal(err)
			}
			match := regexp.MustCompile(`max_volume:\s*(-?[0-9.]+) dB`).FindSubmatch(volume)
			if len(match) != 2 {
				cancel()
				t.Fatal("could not inspect muted audio")
			}
			db, _ := strconv.ParseFloat(string(match[1]), 64)
			if db > -80 {
				cancel()
				t.Fatal("muted microphone output was not silent")
			}
		}
		cancel()
	}
}
