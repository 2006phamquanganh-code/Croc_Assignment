//go:build linux

package media

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

type Device struct{ ID, Name string }

// Cameras filters out metadata-only V4L2 nodes using VIDIOC_QUERYCAP. Merely
// querying capabilities does not start video capture.
func Cameras() ([]Device, error) {
	paths, err := filepath.Glob("/dev/video*")
	if err != nil {
		return nil, err
	}
	var devices []Device
	var firstErr error
	for _, path := range paths {
		fd, e := unix.Open(path, unix.O_RDWR|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
		if e != nil {
			if firstErr == nil {
				firstErr = e
			}
			continue
		}
		var capability struct {
			Driver                            [16]byte
			Card                              [32]byte
			Bus                               [32]byte
			Version, Capabilities, DeviceCaps uint32
			Reserved                          [3]uint32
		}
		_, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), 0x80685600, uintptr(unsafe.Pointer(&capability)))
		unix.Close(fd)
		if errno != 0 {
			continue
		}
		caps := capability.Capabilities
		if caps&0x80000000 != 0 {
			caps = capability.DeviceCaps
		}
		if caps&1 == 0 {
			continue
		} // FFmpeg v4l2 uses single-planar video capture
		name := strings.TrimRight(string(capability.Card[:]), "\x00")
		devices = append(devices, Device{path, name})
	}
	if len(devices) == 0 {
		if firstErr != nil {
			return nil, fmt.Errorf("cannot access camera: %w", firstErr)
		}
		return nil, fmt.Errorf("no V4L2 camera found; connect a camera or use --test-source")
	}
	return devices, nil
}

func Microphones(ctx context.Context) ([]Device, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	path, err := FindTool("pactl")
	if err != nil {
		return nil, err
	}
	cmd, diagnostics := command(ctx, path, "--format=json", "list", "sources")
	// pactl is local, but cap output rather than trusting arbitrary server data.
	output := &limitedOutput{limit: 1 << 20}
	cmd.Stdout = output
	if err = cmd.Run(); err != nil {
		return nil, toolError("list microphones", err, diagnostics)
	}
	return parseMicrophones(output.data)
}

func parseMicrophones(data []byte) ([]Device, error) {
	var sources []struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Monitor     string `json:"monitor_source"`
		ActivePort  string `json:"active_port"`
		Ports       []struct {
			Name         string `json:"name"`
			Availability string `json:"availability"`
		} `json:"ports"`
	}
	if err := json.Unmarshal(data, &sources); err != nil {
		return nil, err
	}
	var devices []Device
	for _, source := range sources {
		available := true
		for _, port := range source.Ports {
			if port.Name == source.ActivePort && port.Availability == "not available" {
				available = false
			}
		}
		if available && source.Name != "" && source.Monitor == "" && !strings.HasSuffix(source.Name, ".monitor") {
			devices = append(devices, Device{source.Name, source.Description})
		}
	}
	if len(devices) == 0 {
		return nil, fmt.Errorf("no microphone found in PulseAudio/PipeWire")
	}
	return devices, nil
}

type limitedOutput struct {
	data  []byte
	limit int
}

func (w *limitedOutput) Write(p []byte) (int, error) {
	if len(w.data)+len(p) > w.limit {
		return 0, fmt.Errorf("device list is too large")
	}
	w.data = append(w.data, p...)
	return len(p), nil
}
