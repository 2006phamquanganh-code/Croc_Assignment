//go:build linux

package media

import (
	"context"
	"os"
	"testing"
)

func TestMicrophoneFiltering(t *testing.T) {
	devices, err := parseMicrophones([]byte(`[
	{"name":"speaker.monitor","description":"Speaker loopback"},
	{"name":"custom-monitor","monitor_source":"speaker"},
	{"name":"headset","active_port":"mic","ports":[{"name":"mic","availability":"not available"}]},
	{"name":"digital","description":"Built-in microphone","active_port":"mic","ports":[{"name":"mic","availability":"availability unknown"}]}
	]`))
	if err != nil || len(devices) != 1 || devices[0].ID != "digital" {
		t.Fatal(devices, err)
	}
}

func TestNativeDeviceEnumeration(t *testing.T) {
	if os.Getenv("CROC_STREAM_DEVICE_TEST") != "1" {
		t.Skip("opt-in: query real Linux devices without recording")
	}
	cameras, err := Cameras()
	if err != nil {
		t.Fatal(err)
	}
	microphones, err := Microphones(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, camera := range cameras {
		t.Logf("camera: %s (%s)", camera.Name, camera.ID)
	}
	for _, mic := range microphones {
		t.Logf("microphone: %s (%s)", mic.Name, mic.ID)
	}
}
