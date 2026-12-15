package media

import (
	"context"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strconv"
	"time"

	"github.com/schollz/croc/v11/src/stream"
)

type Capture struct {
	FFmpeg     string
	Camera     string
	Microphone string
	Profile    stream.Profile
	// TestSource produces a test pattern/tone without opening any device.
	TestSource         bool
	Quality            Quality
	VideoOff, AudioOff bool
	// Native calls keep their MPEG-TS clock across local capture restarts.
	TimestampOffset     time.Duration
	Discontinuity       bool
	DefaultCameraFormat bool
}

func (c Capture) arguments() ([]string, error) {
	if !c.Profile.Video && !c.Profile.Audio {
		return nil, errors.New("capture requires video or audio")
	}
	quality, err := settings(c.Quality)
	if err != nil {
		return nil, err
	}
	size := fmt.Sprintf("%dx%d", quality.width, quality.height)
	fps := strconv.Itoa(quality.fps)
	inputVideoOptions := func(args []string) []string {
		if c.Quality != "" && !c.DefaultCameraFormat {
			return append(args, "-video_size", size, "-framerate", fps)
		}
		return args
	}
	a := []string{"-hide_banner", "-loglevel", "warning", "-nostdin"}
	inputs := 0
	if runtime.GOOS == "windows" && c.Profile.Video && c.Profile.Audio && !c.TestSource && !c.VideoOff && !c.AudioOff {
		if c.Camera == "" {
			return nil, errors.New("no camera selected")
		}
		if c.Microphone == "" {
			return nil, errors.New("no microphone selected")
		}
		// Combined DirectShow input shares one capture clock for A/V sync on Windows.
		a = append(a, "-fflags", "nobuffer", "-f", "dshow", "-rtbufsize", "64M", "-audio_buffer_size", "40")
		a = inputVideoOptions(a)
		a = append(a, "-i", "video="+c.Camera+":audio="+c.Microphone)
		inputs++
	} else {
		if c.Profile.Video {
			if c.VideoOff {
				a = append(a, "-re", "-f", "lavfi", "-i", "color=c=black:s="+size+":r="+fps)
			} else if c.TestSource {
				a = append(a, "-re", "-f", "lavfi", "-i", "testsrc2=size="+size+":rate="+fps)
			} else {
				if c.Camera == "" {
					return nil, errors.New("no camera selected")
				}
				if runtime.GOOS == "windows" {
					a = append(a, "-fflags", "nobuffer", "-f", "dshow", "-rtbufsize", "64M")
					a = inputVideoOptions(a)
					a = append(a, "-i", "video="+c.Camera)
				} else {
					a = append(a, "-fflags", "nobuffer", "-thread_queue_size", "32", "-f", "v4l2")
					a = inputVideoOptions(a)
					a = append(a, "-i", c.Camera)
				}
			}
			inputs++
		}
		if c.Profile.Audio {
			if c.AudioOff {
				a = append(a, "-re", "-f", "lavfi", "-i", "anullsrc=r=48000:cl=mono")
			} else if c.TestSource {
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
		filter := fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=decrease:flags=lanczos,pad=%d:%d:(ow-iw)/2:(oh-ih)/2,fps=%s", quality.width, quality.height, quality.width, quality.height, fps)
		a = append(a, "-map", "0:v:0", "-vf", filter, "-c:v", "libx264", "-preset", quality.preset, "-tune", "zerolatency", "-x264-params", "sliced-threads=1:rc-lookahead=0:sync-lookahead=0", "-pix_fmt", "yuv420p", "-threads", "2")
		if quality.crf != "" {
			a = append(a, "-crf", quality.crf)
		} else {
			a = append(a, "-b:v", quality.bitrate)
		}
		a = append(a, "-maxrate", quality.maxrate, "-bufsize", quality.buffer, "-g", "15", "-keyint_min", "15", "-sc_threshold", "0", "-bf", "0")
	}
	if c.Profile.Audio {
		a = append(a, "-map", strconv.Itoa(inputs-1)+":a:0", "-c:a", "aac", "-b:a", "64k", "-ar", "48000", "-ac", "1", "-af", "aresample=async=1")
	}
	flags := "+resend_headers"
	if c.Discontinuity {
		flags += "+initial_discontinuity"
	}
	if c.TimestampOffset > 0 {
		a = append(a, "-output_ts_offset", strconv.FormatFloat(c.TimestampOffset.Seconds(), 'f', 6, 64))
	}
	a = append(a, "-max_delay", "0", "-max_interleave_delta", "50000", "-f", "mpegts", "-mpegts_flags", flags, "-muxdelay", "0", "-muxpreload", "0", "-flush_packets", "1", "pipe:1")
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
