//go:build windows

package media

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

type Device struct{ ID, Name string }

func listDShowDevices(ctx context.Context) (cameras, mics []Device, err error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	path, err := FindTool("ffmpeg")
	if err != nil {
		return nil, nil, err
	}
	cmd := exec.CommandContext(ctx, path, "-hide_banner", "-list_devices", "true", "-f", "dshow", "-i", "dummy")
	cmd.WaitDelay = 2 * time.Second
	var out bytes.Buffer
	cmd.Stderr = &out
	// FFmpeg always exits non-zero after listing DirectShow devices for dummy input.
	_ = cmd.Run()
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	cameras, mics = parseDShowDevices(out.String())
	return cameras, mics, nil
}

// parseDShowDevices parses FFmpeg's DirectShow device listing across both
// newer "(video)"/"(audio)"/"(none)" output and legacy section headers.
func parseDShowDevices(output string) (cameras, mics []Device) {
	section := ""
	seenCam := map[string]bool{}
	seenMic := map[string]bool{}
	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if strings.Contains(line, "DirectShow video devices") {
			section = "video"
			continue
		}
		if strings.Contains(line, "DirectShow audio devices") {
			section = "audio"
			continue
		}
		if strings.Contains(line, "Alternative name") {
			continue
		}
		start := strings.IndexByte(line, '"')
		if start < 0 {
			continue
		}
		rest := line[start+1:]
		end := strings.IndexByte(rest, '"')
		if end <= 0 {
			continue
		}
		name := rest[:end]
		suffix := strings.ToLower(strings.TrimSpace(rest[end+1:]))
		switch {
		case strings.Contains(suffix, "(video)"):
			if !seenCam[name] {
				seenCam[name] = true
				cameras = append(cameras, Device{ID: name, Name: name})
			}
		case strings.Contains(suffix, "(audio)"):
			if !seenMic[name] {
				seenMic[name] = true
				mics = append(mics, Device{ID: name, Name: name})
			}
		case strings.Contains(suffix, "(none)"):
			// Some DirectShow/virtual webcams report "(none)" when pin types
			// are unavailable; treat them as video unless inside audio section.
			if section == "audio" {
				if !seenMic[name] {
					seenMic[name] = true
					mics = append(mics, Device{ID: name, Name: name})
				}
			} else if !seenCam[name] {
				seenCam[name] = true
				cameras = append(cameras, Device{ID: name, Name: name})
			}
		case section == "video":
			if !seenCam[name] {
				seenCam[name] = true
				cameras = append(cameras, Device{ID: name, Name: name})
			}
		case section == "audio":
			if !seenMic[name] {
				seenMic[name] = true
				mics = append(mics, Device{ID: name, Name: name})
			}
		}
	}
	return cameras, mics
}

func Cameras() ([]Device, error) {
	cameras, _, err := listDShowDevices(context.Background())
	if err != nil {
		return nil, err
	}
	if len(cameras) == 0 {
		return nil, fmt.Errorf("no DirectShow camera found; connect a camera or use --test-source")
	}
	return cameras, nil
}

func Microphones(ctx context.Context) ([]Device, error) {
	_, mics, err := listDShowDevices(ctx)
	if err != nil {
		return nil, err
	}
	if len(mics) == 0 {
		return nil, fmt.Errorf("no DirectShow microphone found; connect a microphone or disable audio")
	}
	return mics, nil
}
