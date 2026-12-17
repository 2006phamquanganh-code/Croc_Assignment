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
	"sync/atomic"
	"time"
	"unicode"

	"github.com/schollz/croc/v11/internal/cli"
	"github.com/schollz/croc/v11/src/codephrase"
	log "github.com/schollz/croc/v11/src/logger"
	"github.com/schollz/croc/v11/src/stream"
	"github.com/schollz/croc/v11/src/stream/media"
	"golang.org/x/term"
)

func streamCommand() *cli.Command {
	return &cli.Command{Name: "stream", Usage: "stream camera/audio to one viewer or broadcast to several", Description: "Stream to one viewer with chat, or use --broadcast to stream to multiple viewers. Sender quality: 480p/720p/1080p. PAKE authentication and AES-256-GCM encryption. Supports Linux and Windows. Install ffmpeg/ffplay first.", Action: streamSession, Flags: []cli.Flag{
		&cli.BoolFlag{Name: "join", Usage: "discover and watch a stream (LAN first, then TCP relay)"},
		&cli.StringFlag{Name: "connect", Usage: "viewer: direct host IPv4:TCP-port if LAN discovery is blocked"},
		&cli.StringFlag{Name: "listen", Value: "0.0.0.0:0", Usage: "sender: TCP listen address for LAN mode (UDP uses an ephemeral port)"},
		&cli.StringFlag{Name: "camera", Usage: "sender: camera device (V4L2 path on Linux or DirectShow name on Windows)"},
		&cli.BoolFlag{Name: "mic", Usage: "sender: enable microphone"},
		&cli.StringFlag{Name: "microphone", Usage: "sender: microphone source (PulseAudio on Linux or DirectShow name on Windows)"},
		&cli.BoolFlag{Name: "audio-only", Usage: "sender: microphone only, without camera"},
		&cli.BoolFlag{Name: "test-source", Usage: "sender: synthetic test video/tone; opens no camera or microphone"},
		&cli.BoolFlag{Name: "no-local", Usage: "skip LAN discovery and use the configured relay for rendezvous"},
		&cli.BoolFlag{Name: "no-nat-punch", Usage: "skip direct UDP punching after rendezvous; use UDP then TCP through the configured relay"},
		&cli.StringFlag{Name: "quality", Value: "480p", Usage: "sender: 480p, 720p (HD), or 1080p (Full HD)"},
		&cli.BoolFlag{Name: "no-chat", Usage: "disable terminal chat (legacy stream-only mode)"},
		&cli.BoolFlag{Name: "stdio", Hidden: true},
		&cli.BoolFlag{Name: "two-way", Usage: "send and receive live camera/microphone with one invitation"},
		&cli.BoolFlag{Name: "broadcast", Usage: "one presenter, multiple viewers; use on both presenter and viewers"},
		&cli.IntFlag{Name: "viewers", Value: 4, Usage: "broadcast presenter: maximum concurrent viewers (2–8)"},
		&cli.IntFlag{Name: "slot", Usage: "broadcast viewer: assigned slot number when joining via relay"},
	}}
}

func validateStreamOptions(c *cli.Context, relayCfg stream.RelayConfig) error {
	if c.Args().Present() {
		return errors.New("use stream --join and enter the invitation at the prompt, or set CROC_SECRET")
	}
	allowed := map[string]bool{
		"join": true, "connect": true, "listen": true,
		"camera": true, "mic": true, "microphone": true, "audio-only": true, "test-source": true,
		"yes": true, "no-update-check": true, "quality": true, "no-chat": true, "stdio": true, "two-way": true,
		"local": true, "no-local": true, "no-nat-punch": true, "relay": true, "pass": true, "debug": true,
		"broadcast": true, "viewers": true, "slot": true,
	}
	for _, name := range c.FlagNames() {
		if c.IsSet(name) && !allowed[name] {
			return fmt.Errorf("--%s is not supported by streaming", name)
		}
	}
	if c.Bool("join") {
		for _, name := range []string{"listen", "camera", "mic", "microphone", "audio-only", "test-source", "quality"} {
			if c.Bool("two-way") && name != "listen" {
				continue
			}
			if c.IsSet(name) {
				return fmt.Errorf("--%s is a sender option", name)
			}
		}
	} else if c.IsSet("connect") {
		return errors.New("--connect requires --join")
	}
	if c.Bool("local") && c.Bool("no-local") {
		return errors.New("--local cannot be combined with --no-local")
	}
	if c.Bool("local") && c.IsSet("relay") {
		return errors.New("--local cannot be combined with --relay")
	}
	if c.IsSet("relay") || relayCfg.Address != "" {
		if _, err := stream.ResolveRelayAddress("", relayCfg); err != nil {
			return err
		}
	}
	if c.Bool("no-local") && relayCfg.Address == "" {
		return errors.New("--no-local requires a saved private relay or --relay <host:port>")
	}
	if c.Bool("no-local") && c.IsSet("connect") {
		return errors.New("--no-local cannot be combined with --connect")
	}
	if c.Bool("audio-only") && c.IsSet("camera") {
		return errors.New("--camera cannot be used with --audio-only")
	}
	if c.Bool("test-source") && (c.IsSet("camera") || c.IsSet("microphone")) {
		return errors.New("--test-source cannot be combined with real device options")
	}
	if _, err := media.ParseQuality(c.String("quality")); err != nil {
		return err
	}
	if c.Bool("two-way") && c.Bool("no-chat") {
		return errors.New("two-way video requires the shared chat/control session; remove --no-chat")
	}
	if err := validateBroadcastOptions(c); err != nil {
		return err
	}
	return nil
}

func streamSession(c *cli.Context) error {
	relayCfg, err := streamRelayConfig(c)
	if err != nil {
		return err
	}
	if err := validateStreamOptions(c, relayCfg); err != nil {
		return err
	}
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		return errors.New("streaming currently supports Linux and Windows")
	}
	if c.Bool("two-way") && !c.Bool("stdio") && (!term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd()))) {
		return errors.New("hay chay cuoc goi trong terminal tuong tac")
	}
	if c.Bool("debug") {
		log.SetLevel("debug")
	} else {
		log.SetLevel("info")
	}
	if c.Bool("join") {
		return streamJoin(c, relayCfg)
	}
	if c.Bool("broadcast") {
		return streamBroadcast(c, relayCfg)
	}
	return streamHost(c, relayCfg)
}

func streamRelayConfig(c *cli.Context) (stream.RelayConfig, error) {
	useSaved := !c.Bool("local") && (!c.Bool("broadcast") || c.Bool("no-local"))
	settings, err := resolveMediaRelay(c, useSaved)
	if err != nil {
		return stream.RelayConfig{}, err
	}
	return stream.RelayConfig{
		Address:        settings.Address,
		Password:       settings.Password,
		OnlyLocal:      c.Bool("local") || settings.Address == "",
		DisableLocal:   c.Bool("no-local"),
		EnableFallback: !c.Bool("local") && settings.Address != "",
		SkipNATPunch:   c.Bool("no-nat-punch"),
	}, nil
}

func prepareStreamCapture(c *cli.Context) (*media.LiveCapture, stream.Profile, error) {
	path, err := media.FindTool("ffmpeg")
	if err != nil {
		return nil, stream.Profile{}, err
	}
	profile := stream.Profile{Video: !c.Bool("audio-only"), Audio: (c.Bool("two-way") && !c.IsSet("mic")) || c.Bool("mic") || c.Bool("audio-only") || c.String("microphone") != ""}
	capture := media.Capture{FFmpeg: path, Camera: c.String("camera"), Microphone: c.String("microphone"), TestSource: c.Bool("test-source")}
	if profile.Video && !capture.TestSource && capture.Camera == "" {
		devices, e := media.Cameras()
		if e != nil {
			return nil, stream.Profile{}, e
		}
		capture.Camera, e = chooseStreamDevice(c.Context, "Camera", devices)
		if e != nil {
			return nil, stream.Profile{}, e
		}
	}
	if !profile.Audio && !c.IsSet("mic") && !c.Bool("yes") {
		profile.Audio, err = streamYesNo(c.Context, "Enable microphone?", false)
		if err != nil {
			return nil, stream.Profile{}, err
		}
	}
	if profile.Audio && !capture.TestSource && capture.Microphone == "" {
		devices, e := media.Microphones(c.Context)
		if e != nil {
			return nil, stream.Profile{}, e
		}
		capture.Microphone, e = chooseStreamDevice(c.Context, "Microphone", devices)
		if e != nil {
			return nil, stream.Profile{}, e
		}
	}
	capture.Profile = profile
	capture.Quality, err = media.ParseQuality(c.String("quality"))
	if err != nil {
		return nil, stream.Profile{}, err
	}
	return media.NewLiveCapture(capture), profile, nil
}

func streamHost(c *cli.Context, relayCfg stream.RelayConfig) error {
	live, profile, err := prepareStreamCapture(c)
	if err != nil {
		return err
	}
	joinMode := c.Command.Name
	if c.Bool("two-way") && joinMode == "stream" {
		joinMode += " --two-way"
	}
	confirmFn := func(ctx context.Context, _ stream.Profile) error {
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

	if relayCfg.DisableLocal {
		code, e := codephrase.GenerateStream()
		if e != nil {
			return e
		}
		relayAddr, e := stream.ResolveRelayAddress(code, relayCfg)
		if e != nil {
			return e
		}
		fmt.Fprintf(os.Stdout, "Stream invitation: %s\nShare this privately.\n", code)
		if relayCfg.Address != "" {
			fmt.Fprintf(os.Stdout, "Viewer: croc --relay %s %s --no-local --join\n", relayAddr, joinMode)
		} else {
			fmt.Fprintf(os.Stdout, "Viewer: croc %s --no-local --join\n", joinMode)
		}
		fmt.Fprintf(os.Stdout, "Private rendezvous: %s\nVideo H.264 / MPEG-TS; audio enabled: %t\n", relayAddr, profile.Audio)
		opts := stream.Options{
			Profile: profile,
			Relay:   relayCfg,
			Status:  func(s string) { fmt.Fprintln(os.Stdout, s) },
			Confirm: confirmFn,
		}
		fmt.Fprintln(os.Stdout, "Waiting for a viewer via TCP relay. Ctrl+C cancels.")
		return runStreamWithChat(c, opts, live, func(ctx context.Context, opts stream.Options) error {
			return stream.ServeRelay(ctx, code, opts, live.Publish)
		})
	}

	host, err := stream.Listen(c.String("listen"))
	if err != nil {
		return err
	}
	defer host.Close()
	fmt.Fprintf(os.Stdout, "Stream invitation: %s\nShare this privately. Viewer: croc %s --join\n", host.Code, joinMode)
	fmt.Fprintf(os.Stdout, "TCP listener: %s\nVideo H.264 / MPEG-TS; audio enabled: %t\n", host.Address(), profile.Audio)
	if !relayCfg.OnlyLocal {
		if relayAddr, e := stream.ResolveRelayAddress(host.Code, relayCfg); e == nil {
			fmt.Fprintf(os.Stdout, "Private relay: %s (LAN discovery, direct UDP, UDP relay, TCP relay)\n", relayAddr)
		}
	}
	listenIP, port, _ := net.SplitHostPort(host.Address())
	addresses, _ := net.InterfaceAddrs()
	for _, address := range addresses {
		if network, ok := address.(*net.IPNet); ok && network.IP.To4() != nil && !network.IP.IsLoopback() && (net.ParseIP(listenIP).IsUnspecified() || network.IP.Equal(net.ParseIP(listenIP))) {
			fmt.Fprintf(os.Stdout, "Direct connection: croc %s --join --connect %s\n", joinMode, net.JoinHostPort(network.IP.String(), port))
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
	opts := stream.Options{
		Profile: profile,
		Relay:   relayCfg,
		Status: func(s string) {
			if strings.HasPrefix(s, "Authenticated") {
				cancelDiscovery()
			}
			fmt.Fprintln(os.Stdout, s)
		},
		Confirm: confirmFn,
	}
	if relayCfg.OnlyLocal {
		fmt.Fprintln(os.Stdout, "Waiting for a viewer on LAN (UDP only). Ctrl+C cancels.")
	} else {
		fmt.Fprintln(os.Stdout, "Waiting for a viewer on LAN (UDP) or Internet (TCP relay). Ctrl+C cancels.")
	}
	return runStreamWithChat(c, opts, live, func(ctx context.Context, opts stream.Options) error {
		showStatus := opts.Status
		opts.Status = func(text string) {
			if strings.HasPrefix(text, "Authenticated") {
				cancelDiscovery()
			}
			if showStatus != nil {
				showStatus(text)
			}
		}
		if relayCfg.OnlyLocal {
			return host.Serve(ctx, opts, live.Publish)
		}
		return serveLANOrRelay(ctx, host, opts, live.Publish)
	})
}

func serveLANOrRelay(ctx context.Context, host *stream.Host, opts stream.Options, publish stream.Publisher) error {
	lanCtx, cancelLAN := context.WithCancel(ctx)
	relayCtx, cancelRelay := context.WithCancel(ctx)
	defer cancelLAN()
	defer cancelRelay()

	const (
		lan int32 = iota + 1
		relay
	)
	type outcome struct {
		source int32
		err    error
	}
	results := make(chan outcome, 2)
	var selected atomic.Int32
	withClaim := func(source int32, cancelOther context.CancelFunc) stream.Options {
		route := opts
		route.Confirm = func(ctx context.Context, profile stream.Profile) error {
			// Claim only after transport setup. A failed LAN UDP check must
			// leave the rendezvous available for the viewer's next attempt.
			if ctx.Err() != nil || !selected.CompareAndSwap(0, source) {
				return context.Canceled
			}
			cancelOther()
			if opts.Confirm != nil {
				return opts.Confirm(ctx, profile)
			}
			return nil
		}
		return route
	}

	go func() { results <- outcome{lan, host.Serve(lanCtx, withClaim(lan, cancelRelay), publish)} }()
	go func() {
		results <- outcome{relay, stream.ServeRelay(relayCtx, host.Code, withClaim(relay, cancelLAN), publish)}
	}()

	first := <-results
	if selected.Load() == first.source {
		<-results
		return first.err
	}
	if first.source == relay && selected.Load() == 0 && ctx.Err() == nil && first.err != nil {
		fmt.Fprintf(os.Stderr, "Private relay unavailable; still listening on LAN: %v\n", first.err)
	}
	second := <-results
	if selected.Load() == second.source {
		return second.err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return errors.Join(first.err, second.err)
}

func streamJoin(c *cli.Context, relayCfg stream.RelayConfig) error {
	path, err := media.FindTool("ffplay")
	if err != nil {
		return err
	}
	var live *media.LiveCapture
	var localProfile stream.Profile
	if c.Bool("two-way") {
		live, localProfile, err = prepareStreamCapture(c)
		if err != nil {
			return err
		}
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
	address := c.String("connect")
	var advertisedRoom string
	useRelay := relayCfg.DisableLocal

	if !useRelay && address == "" {
		fmt.Fprintln(os.Stdout, "Searching for streams on LAN…")
		found, e := stream.DiscoverRoom(c.Context, 2*time.Second, components.RoomName)
		if e != nil && relayCfg.OnlyLocal {
			return e
		}
		if c.Context.Err() != nil {
			return c.Context.Err()
		}
		if len(found) == 0 {
			if relayCfg.Address == "" || relayCfg.OnlyLocal {
				return errors.New("no LAN stream found; check the sender/firewall, use --connect IPv4:port, or pass --relay <host:9009>")
			}
			fmt.Fprintf(os.Stdout, "No LAN stream found; using %s for private relay rendezvous.\n", relayCfg.Address)
			useRelay = true
		} else {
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
	}
	if advertisedRoom != "" && components.RoomName != advertisedRoom {
		return errors.New("invitation does not match the selected stream; select the correct sender")
	}
	opts := stream.Options{
		Profile:   localProfile,
		Relay:     relayCfg,
		RelaySlot: c.Int("slot"),
		Status:    func(s string) { fmt.Fprintln(os.Stdout, s) },
		Confirm: func(ctx context.Context, p stream.Profile) error {
			fmt.Fprintf(os.Stdout, "Sender offers video: %t, audio: %t (chat luong do nguoi gui chon).\n", p.Video, p.Audio)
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
		},
	}
	return runStreamWithChat(c, opts, live, func(ctx context.Context, opts stream.Options) error {
		viewer := (media.Viewer{FFplay: path, Title: "Croc stream - video truc tiep"}).Play
		if useRelay {
			return stream.JoinRelay(ctx, code, opts, viewer)
		}
		err := stream.Join(ctx, address, code, opts, viewer)
		if err != nil && !relayCfg.OnlyLocal && ctx.Err() == nil && strings.Contains(err.Error(), "UDP path check failed") {
			return stream.JoinRelay(ctx, code, opts, viewer)
		}
		return err
	})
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
