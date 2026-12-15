// Package media connects the LAN stream protocol to local FFmpeg tools.
package media

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode"
)

// tailWriter keeps diagnostics bounded, even during a long capture failure.
type tailWriter struct {
	mu   sync.Mutex
	data []byte
}

func (w *tailWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := len(p)
	if len(p) > 4096 {
		p = p[len(p)-4096:]
	}
	w.data = append(w.data, p...)
	if len(w.data) > 4096 {
		w.data = w.data[len(w.data)-4096:]
	}
	return n, nil
}
func (w *tailWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || !unicode.IsControl(r) && !unicode.Is(unicode.Cf, r) {
			return r
		}
		return -1
	}, string(w.data))
}

func command(ctx context.Context, path string, args ...string) (*exec.Cmd, *tailWriter) {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.WaitDelay = 2 * time.Second
	diagnostics := &tailWriter{}
	cmd.Stderr = diagnostics
	return cmd, diagnostics
}

func toolError(name string, err error, diagnostics *tailWriter) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w\n%s", name, err, diagnostics.String())
}

func FindTool(name string) (string, error) {
	path, err := exec.LookPath(name)
	if err != nil {
		if name == "pactl" {
			return "", fmt.Errorf("pactl is required to list microphones; install pulseaudio-utils: %w", err)
		}
		return "", fmt.Errorf("%s is required for streaming; install FFmpeg first: %w", name, err)
	}
	return resolveSimpleShim(path, name), nil
}

// Scoop's simple shim launches another process. Resolve only path-only shims
// so cancellation/reaping targets the actual capture process, not its wrapper.
func resolveSimpleShim(path, name string) string {
	if runtime.GOOS != "windows" || !strings.EqualFold(filepath.Ext(path), ".exe") {
		return path
	}
	data, err := os.ReadFile(strings.TrimSuffix(path, filepath.Ext(path)) + ".shim")
	if err != nil || len(data) > 4096 {
		return path
	}
	var target string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if !strings.HasPrefix(line, "path = ") || target != "" {
			return path
		}
		target = strings.Trim(strings.TrimSpace(strings.TrimPrefix(line, "path = ")), "\"")
	}
	if !filepath.IsAbs(target) || !strings.EqualFold(filepath.Base(target), name+".exe") {
		return path
	}
	info, err := os.Stat(target)
	if err != nil || !info.Mode().IsRegular() {
		return path
	}
	return target
}
