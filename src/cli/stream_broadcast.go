package cli

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"

	"github.com/schollz/croc/v11/internal/cli"
	"github.com/schollz/croc/v11/src/codephrase"
	"github.com/schollz/croc/v11/src/stream"
	"github.com/schollz/croc/v11/src/stream/media"
	"golang.org/x/term"
)

func validateBroadcastOptions(c *cli.Context) error {
	if !c.Bool("broadcast") {
		if c.IsSet("viewers") || c.IsSet("slot") {
			return errors.New("--viewers and --slot require --broadcast")
		}
		return nil
	}
	if c.Command.Name == "call" || c.Bool("two-way") {
		return errors.New("broadcast is one-way media; use stream --broadcast")
	}
	if c.IsSet("relay") && !c.Bool("no-local") {
		return errors.New("broadcast with --relay requires --no-local")
	}
	if c.Bool("join") {
		if c.IsSet("viewers") {
			return errors.New("--viewers is a broadcast presenter option")
		}
		if c.Bool("no-local") {
			if c.Int("slot") < 1 || c.Int("slot") > stream.MaxBroadcastViewers {
				return fmt.Errorf("relay broadcast requires --slot between 1 and %d", stream.MaxBroadcastViewers)
			}
		} else if c.IsSet("slot") {
			return errors.New("--slot is only used for broadcast viewers via relay")
		}
		return nil
	}
	if c.IsSet("slot") {
		return errors.New("--slot requires --join")
	}
	if c.Int("viewers") < 2 || c.Int("viewers") > stream.MaxBroadcastViewers {
		return fmt.Errorf("--viewers must be between 2 and %d", stream.MaxBroadcastViewers)
	}
	return nil
}

func streamBroadcast(c *cli.Context, relayCfg stream.RelayConfig) error {
	live, profile, err := prepareStreamCapture(c)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(c.Context)
	defer cancel()
	opts := stream.Options{
		Profile: profile, Relay: relayCfg, MediaBytesPerSecond: 1250000,
		Status: func(text string) { fmt.Fprintf(os.Stdout, "\r\n%s\r\n", safeStreamLabel(text)) },
	}
	limit := c.Int("viewers")
	var run func() error
	if opts.Relay.DisableLocal {
		code, err := codephrase.GenerateStream()
		if err != nil {
			return err
		}
		fmt.Fprintf(os.Stdout, "Stream invitation: %s\nRelay: %s\nAssign each viewer a different slot from 1 to %d.\n", code, safeStreamLabel(opts.Relay.Address), limit)
		run = func() error { return stream.ServeRelayBroadcast(ctx, code, opts, limit, live.Publish) }
	} else {
		host, err := stream.Listen(c.String("listen"))
		if err != nil {
			return err
		}
		defer host.Close()
		fmt.Fprintf(os.Stdout, "Stream invitation: %s\nTCP listener: %s\nViewers: croc stream --broadcast --join\n", host.Code, host.Address())
		discoveryDone := make(chan struct{})
		go func() {
			defer close(discoveryDone)
			address, _, _ := net.SplitHostPort(host.Address())
			if net.ParseIP(address).IsLoopback() {
				return
			}
			if err := stream.Advertise(ctx, host.Address(), host.Room); err != nil && ctx.Err() == nil {
				opts.Status("LAN discovery unavailable; viewers can use --connect.")
			}
		}()
		defer func() { cancel(); <-discoveryDone }()
		run = func() error { return host.ServeBroadcast(ctx, opts, limit, live.Publish) }
	}
	fmt.Fprintf(os.Stdout, "Broadcast limit: %d viewers. Capture starts after the first viewer authenticates and is ready.\n", limit)
	fmt.Fprintln(os.Stdout, live.Status())
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return run()
	}
	controlsDone := make(chan struct{})
	go func() {
		defer close(controlsDone)
		defer cancel()
		broadcastControls(ctx, live)
	}()
	err = run()
	cancel()
	<-controlsDone
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

func broadcastControls(ctx context.Context, live *media.LiveCapture) {
	for ctx.Err() == nil {
		command, err := streamLine(ctx, "Broadcast> ", false)
		if err != nil || command == "/quit" {
			return
		}
		if command == "" {
			continue
		}
		if result, ok := live.Command(command); ok {
			fmt.Fprintln(os.Stdout, safeStreamLabel(result))
		} else {
			fmt.Fprintln(os.Stdout, "/camera  /mic  /quality 480p|720p|1080p  /status  /devices  /quit")
		}
	}
}
