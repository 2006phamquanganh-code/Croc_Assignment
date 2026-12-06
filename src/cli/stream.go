package cli

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/schollz/croc/v11/internal/cli"
	"github.com/schollz/croc/v11/src/codephrase"
	"github.com/schollz/croc/v11/src/stream"
	"github.com/schollz/croc/v11/src/stream/media"
	"golang.org/x/term"
)

func streamCommand() *cli.Command {
	return &cli.Command{Name: "stream", Usage: "stream camera/audio directly on a Linux LAN", Description: "One sender, one viewer; PAKE authentication and encrypted UDP. Fixed 640x480/25fps; no relay required. Install ffmpeg/ffplay first.", Action: streamSession, Flags: []cli.Flag{
		&cli.BoolFlag{Name: "join", Usage: "discover and watch a LAN stream"},
		&cli.StringFlag{Name: "connect", Usage: "viewer: direct host IPv4:TCP-port if discovery is blocked"},
		&cli.StringFlag{Name: "listen", Value: "0.0.0.0:0", Usage: "sender: TCP listen address (UDP uses an ephemeral port)"},
		&cli.StringFlag{Name: "camera", Usage: "sender: V4L2 camera path; otherwise choose interactively"},
		&cli.BoolFlag{Name: "mic", Usage: "sender: enable microphone"},
		&cli.StringFlag{Name: "microphone", Usage: "sender: PulseAudio/PipeWire source name (enables audio)"},
		&cli.BoolFlag{Name: "audio-only", Usage: "sender: microphone only, without camera"},
		&cli.BoolFlag{Name: "test-source", Usage: "sender: synthetic test video/tone; opens no camera or microphone"},
	}}
}

func validateStreamOptions(c *cli.Context) error {
	if c.Args().Present() {
		return errors.New("use stream --join and enter the invitation at the prompt, or set CROC_SECRET")
	}
	allowed := map[string]bool{"join": true, "connect": true, "listen": true, "camera": true, "mic": true, "microphone": true, "audio-only": true, "test-source": true, "yes": true, "no-update-check": true}
	for _, name := range c.FlagNames() {
		if c.IsSet(name) && !allowed[name] {
			return fmt.Errorf("--%s is not supported by LAN streaming", name)
		}
	}
	if c.Bool("join") {
		for _, name := range []string{"listen", "camera", "mic", "microphone", "audio-only", "test-source"} {
			if c.IsSet(name) {
				return fmt.Errorf("--%s is a sender option", name)
			}
		}
	} else if c.IsSet("connect") {
		return errors.New("--connect requires --join")
	}
	if c.Bool("audio-only") && c.IsSet("camera") {
		return errors.New("--camera cannot be used with --audio-only")
	}
	if c.Bool("test-source") && (c.IsSet("camera") || c.IsSet("microphone")) {
		return errors.New("--test-source cannot be combined with real device options")
	}
	return nil
}

func streamSession(c *cli.Context) error {
	if err := validateStreamOptions(c); err != nil {
		return err
	}
	if runtime.GOOS != "linux" {
		return errors.New("streaming v1 currently supports Linux")
	}
	if c.Bool("join") {
		return streamJoin(c)
	}
	return streamHost(c)
}

func streamHost(c *cli.Context) error {
	path, err := media.FindTool("ffmpeg")
	if err != nil {
		return err
	}
	profile := stream.Profile{Video: !c.Bool("audio-only"), Audio: c.Bool("mic") || c.Bool("audio-only") || c.String("microphone") != ""}
	capture := media.Capture{FFmpeg: path, Camera: c.String("camera"), Microphone: c.String("microphone"), TestSource: c.Bool("test-source")}
	if profile.Video && !capture.TestSource && capture.Camera == "" {
		devices, e := media.Cameras()
		if e != nil {
			return e
		}
		capture.Camera, e = chooseStreamDevice(c.Context, "Camera", devices)
		if e != nil {
			return e
		}
	}
	if !profile.Audio && !c.IsSet("mic") && !c.Bool("yes") {
		profile.Audio, err = streamYesNo(c.Context, "Enable microphone?", false)
		if err != nil {
			return err
		}
	}
	if profile.Audio && !capture.TestSource && capture.Microphone == "" {
		devices, e := media.Microphones(c.Context)
		if e != nil {
			return e
		}
		capture.Microphone, e = chooseStreamDevice(c.Context, "Microphone", devices)
		if e != nil {
			return e
		}
	}
	capture.Profile = profile
	host, err := stream.Listen(c.String("listen"))
	if err != nil {
		return err
	}
	defer host.Close()
	fmt.Fprintf(os.Stdout, "Stream invitation: %s\nShare this privately. Viewer: croc stream --join\n", host.Code)
	fmt.Fprintf(os.Stdout, "TCP listener: %s\nFixed quality: H.264 640x480/25fps, 1 Mbit/s; audio enabled: %t\n", host.Address(), profile.Audio)
	listenIP, port, _ := net.SplitHostPort(host.Address())
	addresses, _ := net.InterfaceAddrs()
	for _, address := range addresses {
		if network, ok := address.(*net.IPNet); ok && network.IP.To4() != nil && !network.IP.IsLoopback() && (net.ParseIP(listenIP).IsUnspecified() || network.IP.Equal(net.ParseIP(listenIP))) {
			fmt.Fprintf(os.Stdout, "Direct connection: croc stream --join --connect %s\n", net.JoinHostPort(network.IP.String(), port))
		}
	}
	discoveryCtx, cancelDiscovery := context.WithCancel(c.Context)
	discoveryDone := make(chan struct{})
	go func() {
		defer close(discoveryDone)
		if net.ParseIP(listenIP).IsLoopback() {
			return
		}
		if e := stream.Advertise(discoveryCtx, host.Address(), host.Room); e != nil && discoveryCtx.Err() == nil {
			fmt.Fprintf(os.Stderr, "LAN discovery unavailable (%s); use --connect.\n", safeStreamLabel(e.Error()))
		}
	}()
	defer func() { cancelDiscovery(); <-discoveryDone }()
	opts := stream.Options{Profile: profile, Status: func(s string) {
		if s == "Authenticated" {
			cancelDiscovery()
		}
		fmt.Fprintln(os.Stdout, s)
	}}
	opts.Confirm = func(ctx context.Context, _ stream.Profile) error {
		if c.Bool("yes") {
			return nil
		}
		ok, e := streamYesNo(ctx, "Viewer ready. Start capture?", false)
		if e != nil {
			return e
		}
		if !ok {
			return errors.New("capture canceled")
		}
		return nil
	}
	fmt.Fprintln(os.Stdout, "Waiting for a viewer on LAN. Ctrl+C cancels.")
	return host.Serve(c.Context, opts, capture.Publish)
}

func streamJoin(c *cli.Context) error {
	path, err := media.FindTool("ffplay")
	if err != nil {
		return err
	}
	address := c.String("connect")
	var advertisedRoom string
	if address == "" {
		fmt.Fprintln(os.Stdout, "Searching for streams on LAN…")
		found, e := stream.Discover(c.Context, 3*time.Second)
		if e != nil {
			return e
		}
		if c.Context.Err() != nil {
			return c.Context.Err()
		}
		if len(found) == 0 {
			return errors.New("no LAN stream found; check the sender/firewall or use --connect IPv4:port")
		}
		for i, candidate := range found {
			fmt.Fprintf(os.Stdout, "%d. %s (session %s)\n", i+1, candidate.Address, candidate.Room[:8])
		}
		index := 0
		if len(found) > 1 {
			index, e = streamChoice(c.Context, "Choose sender", len(found))
			if e != nil {
				return e
			}
		}
		address, advertisedRoom = found[index].Address, found[index].Room
	}
	code := strings.TrimSpace(os.Getenv("CROC_SECRET"))
	if code == "" {
		code, err = streamLine(c.Context, "Stream invitation (hidden): ", true)
		if err != nil {
			return err
		}
	}
	components, err := codephrase.ParseStream(code)
	if err != nil {
		return err
	}
	if advertisedRoom != "" && components.RoomName != advertisedRoom {
		return errors.New("invitation does not match the selected stream; select the correct sender")
	}
	opts := stream.Options{Status: func(s string) { fmt.Fprintln(os.Stdout, s) }, Confirm: func(ctx context.Context, p stream.Profile) error {
		fmt.Fprintf(os.Stdout, "Sender offers video: %t, audio: %t (fixed v1 quality).\n", p.Video, p.Audio)
		if c.Bool("yes") {
			return nil
		}
		ok, e := streamYesNo(ctx, "Open player?", true)
		if e != nil {
			return e
		}
		if !ok {
			return errors.New("viewing canceled")
		}
		return nil
	}}
	return stream.Join(c.Context, address, code, opts, (media.Viewer{FFplay: path}).Play)
}

func chooseStreamDevice(ctx context.Context, label string, devices []media.Device) (string, error) {
	for i, d := range devices {
		fmt.Fprintf(os.Stdout, "%d. %s (%s)\n", i+1, safeStreamLabel(d.Name), safeStreamLabel(d.ID))
	}
	index, err := streamChoice(ctx, "Choose "+label, len(devices))
	if err != nil {
		return "", err
	}
	return devices[index].ID, nil
}
func streamChoice(ctx context.Context, label string, count int) (int, error) {
	for {
		line, err := streamLine(ctx, label+" [1]: ", false)
		if err != nil {
			return 0, err
		}
		if line == "" {
			return 0, nil
		}
		n, e := strconv.Atoi(line)
		if e == nil && n >= 1 && n <= count {
			return n - 1, nil
		}
		fmt.Fprintf(os.Stdout, "Enter a number from 1 to %d.\n", count)
	}
}
func streamYesNo(ctx context.Context, label string, defaultYes bool) (bool, error) {
	suffix := " [y/N]: "
	if defaultYes {
		suffix = " [Y/n]: "
	}
	for {
		line, err := streamLine(ctx, label+suffix, false)
		if err != nil {
			return false, err
		}
		switch strings.ToLower(line) {
		case "":
			return defaultYes, nil
		case "y", "yes":
			return true, nil
		case "n", "no":
			return false, nil
		}
		fmt.Fprintln(os.Stdout, "Enter y or n.")
	}
}

func safeStreamLabel(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s)
}

// Raw mode is scoped to each prompt. Input polling observes cancellation and
// restores the terminal even while waiting for a hidden invitation.
func streamLine(ctx context.Context, label string, hidden bool) (string, error) {
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return "", errors.New("interactive input requires a terminal; for scripted use supply device flags, CROC_SECRET, and --yes")
	}
	fmt.Fprint(os.Stdout, label)
	state, err := term.MakeRaw(int(os.Stdin.Fd()))
	if err != nil {
		return "", err
	}
	defer term.Restore(int(os.Stdin.Fd()), state)
	input := chatInput{file: os.Stdin}
	line := make([]byte, 0, 128)
	for {
		data, e := input.read(ctx)
		if e != nil {
			return "", e
		}
		for _, b := range data {
			switch b {
			case 3, 4:
				fmt.Fprint(os.Stdout, "\r\n")
				return "", context.Canceled
			case '\r', '\n':
				fmt.Fprint(os.Stdout, "\r\n")
				return strings.TrimSpace(string(line)), nil
			case 8, 127:
				if len(line) > 0 {
					line = line[:len(line)-1]
					if !hidden {
						fmt.Fprint(os.Stdout, "\b \b")
					}
				}
			default:
				if b >= 32 && b < 127 && len(line) < 512 {
					line = append(line, b)
					if !hidden {
						fmt.Fprintf(os.Stdout, "%c", b)
					}
				}
			}
		}
	}
}
