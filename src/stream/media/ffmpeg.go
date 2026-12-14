package media

import (
	"context"
	"errors"
	"io"
	"runtime"
	"strconv"

	"github.com/schollz/croc/v11/src/stream"
)

type Capture struct {
	FFmpeg     string
	Camera     string
	Microphone string
	Profile    stream.Profile
	// TestSource produces a test pattern/tone without opening any device.
	TestSource bool
}

func (c Capture) arguments() ([]string, error) {
	if !c.Profile.Video && !c.Profile.Audio {
		return nil, errors.New("capture requires video or audio")
	}
	a := []string{"-hide_banner", "-loglevel", "warning", "-nostdin"}
	inputs := 0
	if runtime.GOOS == "windows" && c.Profile.Video && c.Profile.Audio && !c.TestSource {
		if c.Camera == "" {
			return nil, errors.New("no camera selected")
		}
		if c.Microphone == "" {
			return nil, errors.New("no microphone selected")
		}
		// Combined DirectShow input shares one capture clock for A/V sync on Windows.
		// -audio_buffer_size 40 reduces Windows DirectShow's default 500ms audio capture delay.
		a = append(a, "-fflags", "nobuffer", "-f", "dshow", "-rtbufsize", "32M", "-audio_buffer_size", "40", "-i", "video="+c.Camera+":audio="+c.Microphone)
		inputs++
	} else {
		if c.Profile.Video {
			if c.TestSource {
				a = append(a, "-re", "-f", "lavfi", "-i", "testsrc2=size=640x480:rate=25")
			} else {
				if c.Camera == "" {
					return nil, errors.New("no camera selected")
				}
				if runtime.GOOS == "windows" {
					a = append(a, "-fflags", "nobuffer", "-f", "dshow", "-rtbufsize", "32M", "-i", "video="+c.Camera)
				} else {
					a = append(a, "-fflags", "nobuffer", "-thread_queue_size", "32", "-f", "v4l2", "-i", c.Camera)
				}
			}
			inputs++
		}
		if c.Profile.Audio {
			if c.TestSource {
				a = append(a, "-re", "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000")
			} else {
				if c.Microphone == "" {
					return nil, errors.New("no microphone selected")
				}
				if runtime.GOOS == "windows" {
					a = append(a, "-fflags", "nobuffer", "-f", "dshow", "-rtbufsize", "16M", "-audio_buffer_size", "40", "-i", "audio="+c.Microphone)
				} else {
					a = append(a, "-fflags", "nobuffer", "-thread_queue_size", "32", "-f", "pulse", "-i", c.Microphone)
				}
			}
			inputs++
		}
	}
	if c.Profile.Video {
		a = append(a, "-map", "0:v:0", "-vf", "scale=640:480:force_original_aspect_ratio=decrease,pad=640:480:(ow-iw)/2:(oh-ih)/2,fps=25", "-c:v", "libx264", "-preset", "ultrafast", "-tune", "zerolatency", "-x264-params", "sliced-threads=1:rc-lookahead=0:sync-lookahead=0", "-pix_fmt", "yuv420p", "-threads", "0", "-b:v", "700k", "-maxrate", "700k", "-bufsize", "280k", "-g", "15", "-keyint_min", "15", "-sc_threshold", "0", "-bf", "0")
	}
	if c.Profile.Audio {
		a = append(a, "-map", strconv.Itoa(inputs-1)+":a:0", "-c:a", "aac", "-b:a", "64k", "-ar", "48000", "-ac", "1", "-af", "aresample=async=1")
	}
	a = append(a, "-max_delay", "0", "-max_interleave_delta", "50000", "-f", "mpegts", "-mpegts_flags", "+resend_headers", "-muxdelay", "0", "-muxpreload", "0", "-flush_packets", "1", "pipe:1")
	return a, nil
}

// Publish uses a private pipe: unencrypted media never binds a LAN socket.
// Croc groups six TS packets into each independently encrypted UDP datagram.
func (c Capture) Publish(ctx context.Context, emit func([]byte) error) error {
	args, err := c.arguments()
	if err != nil {
		return err
	}
	path := c.FFmpeg
	if path == "" {
		path, err = FindTool("ffmpeg")
		if err != nil {
			return err
		}
	}
	childCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd, diagnostics := command(childCtx, path, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	defer stdout.Close()
	var transferErr error
	buf := make([]byte, stream.MaxPayload)
	for {
		n, e := io.ReadFull(stdout, buf)
		if n > 0 {
			if transferErr = emit(buf[:n]); transferErr != nil {
				break
			}
		}
		if e != nil {
			if e != io.EOF && e != io.ErrUnexpectedEOF {
				transferErr = e
			}
			break
		}
	}
	if transferErr != nil {
		cancel()
	}
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if transferErr != nil {
		return transferErr
	}
	return toolError("ffmpeg capture", waitErr, diagnostics)
}
