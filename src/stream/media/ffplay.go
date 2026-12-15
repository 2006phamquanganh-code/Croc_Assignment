package media

import (
	"context"
	"fmt"

	"github.com/schollz/croc/v11/src/stream"
)

type Viewer struct {
	FFplay string
	Title  string
}

func (v Viewer) Play(ctx context.Context, profile stream.Profile, packets <-chan []byte, ready func()) error {
	path := v.FFplay
	var err error
	if path == "" {
		path, err = FindTool("ffplay")
		if err != nil {
			return err
		}
	}
	title := v.Title
	if title == "" {
		title = "Croc stream"
	}
	args := []string{
		"-hide_banner", "-loglevel", "warning", "-nostats",
		"-window_title", title,
		"-autoexit",
		"-fflags", "nobuffer+discardcorrupt",
		"-flags", "low_delay",
		"-max_delay", "0",
		"-framedrop", "-noinfbuf",
		"-probesize", "32768",
		"-analyzeduration", "200000",
		"-f", "mpegts", "-i", "pipe:0",
	}
	if !profile.Audio {
		args = append(args[:len(args)-4], append([]string{"-sync", "ext"}, args[len(args)-4:]...)...)
	}
	if !profile.Video {
		args = append(args, "-showmode", "waves")
	}
	childCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd, diagnostics := command(childCtx, path, args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		stdin.Close()
		return err
	}
	done := make(chan struct{})
	var processErr error
	go func() { defer close(done); processErr = cmd.Wait() }()
	defer func() { cancel(); stdin.Close(); <-done }()
	ready() // pipe exists before READY; no UDP bind race with the child player
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-done:
			return toolError("ffplay", processErr, diagnostics)
		case packet, ok := <-packets:
			if !ok {
				return nil
			}
			if _, err = stdin.Write(packet); err != nil {
				select {
				case <-done:
					return toolError("ffplay", processErr, diagnostics)
				default:
				}
				return fmt.Errorf("ffplay input: %w", err)
			}
		}
	}
}
