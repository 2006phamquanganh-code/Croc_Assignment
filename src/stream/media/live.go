package media

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// LiveCapture changes only local devices/encoder settings. Network keys,
// authentication, chat and the remote player survive these capture restarts.
type LiveCapture struct {
	mu             sync.Mutex
	base           Capture
	camera, mic    bool
	quality        Quality
	appliedQuality Quality
	revision       uint64
	restart        chan struct{}
	updates        chan [2]byte
	publish        func(Capture, context.Context, func([]byte) error) error
}

func NewLiveCapture(c Capture) *LiveCapture {
	if c.Quality == "" {
		c.Quality = Quality720p
	}
	return &LiveCapture{base: c, camera: c.Profile.Video, mic: c.Profile.Audio, quality: c.Quality, restart: make(chan struct{}, 1), updates: make(chan [2]byte, 16), publish: func(c Capture, ctx context.Context, emit func([]byte) error) error { return c.Publish(ctx, emit) }}
}

func (l *LiveCapture) Updates() <-chan [2]byte { return l.updates }

func (l *LiveCapture) statusLocked() string {
	state := func(on bool) string {
		if on {
			return "BAT"
		}
		return "TAT"
	}
	source := "WEBCAM THAT"
	if l.base.TestSource {
		source = "VIDEO MAU (khong phai webcam)"
	}
	text := fmt.Sprintf("%s | Camera: %s | Micro: %s | Chat luong: %s", source, state(l.camera), state(l.mic), l.quality)
	if l.appliedQuality != "" && l.appliedQuality != l.quality {
		text += " (dang gui " + string(l.appliedQuality) + ")"
	}
	return text
}

func (l *LiveCapture) Status() string { l.mu.Lock(); defer l.mu.Unlock(); return l.statusLocked() }

func (l *LiveCapture) Command(text string) (string, bool) {
	words := strings.Fields(text)
	if len(words) == 0 {
		return "", false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	switch words[0] {
	case "/status":
		return l.statusLocked(), true
	case "/devices":
		return fmt.Sprintf("Camera: %s | Micro: %s", l.base.Camera, l.base.Microphone), true
	case "/mic":
		if len(words) != 1 {
			return "Dung /mic de bat/tat micro.", true
		}
		if !l.base.Profile.Audio {
			return "Phien nay khong gui micro; tao cuoc goi moi de bat micro.", true
		}
		l.mic = !l.mic
	case "/camera", "/cam":
		if len(words) != 1 {
			return "Dung /camera de bat/tat camera.", true
		}
		if !l.base.Profile.Video {
			return "Phien nay chi gui am thanh.", true
		}
		l.camera = !l.camera
	case "/quality":
		if len(words) == 1 {
			return l.statusLocked() + ". Doi bang /quality 480p, /quality 720p hoac /quality 1080p.", true
		}
		if len(words) != 2 {
			return "Dung /quality 480p, /quality 720p hoac /quality 1080p.", true
		}
		quality, err := ParseQuality(words[1])
		if err != nil {
			return err.Error(), true
		}
		l.quality = quality
	default:
		return "", false
	}
	l.revision++
	select {
	case l.restart <- struct{}{}:
	default:
	}
	return "Dang ap dung: " + l.statusLocked(), true
}

func (l *LiveCapture) snapshot(started time.Time) (Capture, uint64, [2]byte) {
	l.mu.Lock()
	defer l.mu.Unlock()
	c := l.base
	c.VideoOff = !l.camera
	c.AudioOff = !l.mic
	c.Quality = l.quality
	c.TimestampOffset = time.Since(started)
	c.Discontinuity = true
	flags := byte(0)
	if l.camera {
		flags |= 1
	}
	if l.mic {
		flags |= 2
	}
	return c, l.revision, [2]byte{flags, l.quality.ID()}
}

func (l *LiveCapture) Publish(ctx context.Context, emit func([]byte) error) error {
	started := time.Now()
	for {
		// Coalesce rapid local changes into one device restart.
		select {
		case <-l.restart:
		default:
		}
		capture, revision, state := l.snapshot(started)
		child, cancel := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() {
			for attempt := 0; attempt < 2; attempt++ {
				first := true
				err := l.publish(capture, child, func(b []byte) error {
					if first {
						first = false
						l.mu.Lock()
						l.appliedQuality = capture.Quality
						l.mu.Unlock()
						select {
						case l.updates <- state:
						default:
						}
					}
					return emit(b)
				})
				unsupported := err != nil && (strings.Contains(err.Error(), "Could not set video options") || strings.Contains(err.Error(), "Cannot set video format") || strings.Contains(err.Error(), "Could not set framerate"))
				if attempt == 0 && first && unsupported && !capture.TestSource && !capture.VideoOff && capture.Profile.Video && child.Err() == nil {
					capture.Quality = Quality480p
					capture.DefaultCameraFormat = true
					capture.TimestampOffset = time.Since(started)
					state[1] = 1
					continue
				}
				done <- err
				return
			}
		}()
		stop := func() error {
			cancel()
			timer := time.NewTimer(4 * time.Second)
			defer timer.Stop()
			select {
			case <-done:
				return nil
			case <-timer.C:
				return errors.New("local capture did not stop in time")
			}
		}
		select {
		case <-ctx.Done():
			err := stop()
			if err != nil {
				return err
			}
			return ctx.Err()
		case <-l.restart:
			if err := stop(); err != nil {
				return err
			}
			// Flush old-camera handles before opening a new capture process.
		case err := <-done:
			cancel()
			l.mu.Lock()
			changed := l.revision != revision
			l.mu.Unlock()
			if changed {
				continue
			}
			return err
		}
	}
}
