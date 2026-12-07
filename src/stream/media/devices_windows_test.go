//go:build windows

package media

import "testing"

func TestParseDShowDevices(t *testing.T) {
	modern := `
[dshow @ 000001] "Integrated Camera" (video)
[dshow @ 000001]   Alternative name "@device_pnp_\\?\usb#vid_1234"
[dshow @ 000001] "OBS Virtual Camera" (none)
[dshow @ 000001]   Alternative name "@device_sw_{860BB310}"
[dshow @ 000001] "Microphone Array (Realtek(R) Audio)" (audio)
[dshow @ 000001]   Alternative name "@device_cm_{33D9A762}"
`
	cams, mics := parseDShowDevices(modern)
	if len(cams) != 2 || cams[0].ID != "Integrated Camera" || cams[1].ID != "OBS Virtual Camera" {
		t.Fatalf("unexpected cameras: %+v", cams)
	}
	if len(mics) != 1 || mics[0].ID != "Microphone Array (Realtek(R) Audio)" {
		t.Fatalf("unexpected microphones: %+v", mics)
	}

	legacy := `
[dshow @ 000002] DirectShow video devices (some may be both video and audio devices)
[dshow @ 000002]  "USB HD Webcam"
[dshow @ 000002]     Alternative name "@device_pnp_video"
[dshow @ 000002] DirectShow audio devices
[dshow @ 000002]  "Headset Microphone"
[dshow @ 000002]     Alternative name "@device_cm_audio"
`
	cams, mics = parseDShowDevices(legacy)
	if len(cams) != 1 || cams[0].Name != "USB HD Webcam" {
		t.Fatalf("unexpected legacy cameras: %+v", cams)
	}
	if len(mics) != 1 || mics[0].Name != "Headset Microphone" {
		t.Fatalf("unexpected legacy mics: %+v", mics)
	}
}
