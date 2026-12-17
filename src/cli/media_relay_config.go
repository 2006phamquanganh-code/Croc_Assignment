package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/schollz/croc/v11/internal/cli"
	"github.com/schollz/croc/v11/src/stream"
	"github.com/schollz/croc/v11/src/utils"
	"golang.org/x/term"
)

type mediaRelaySettings struct {
	Address  string `json:"address"`
	Password string `json:"password,omitempty"`
}

func bundledMediaRelaySettings() (mediaRelaySettings, error) {
	address := strings.TrimSpace(bundledMediaRelayAddress)
	if address == "" {
		return mediaRelaySettings{}, nil
	}
	if _, err := stream.ResolveRelayAddress("", stream.RelayConfig{Address: address}); err != nil {
		return mediaRelaySettings{}, fmt.Errorf("invalid relay bundled with this build: %w", err)
	}
	return mediaRelaySettings{Address: address, Password: bundledMediaRelayPassword}, nil
}

func mediaRelayConfigPath(create bool) (string, error) {
	dir, err := utils.GetConfigDir(create)
	if err != nil {
		return "", err
	}
	if dir == "" {
		return "", os.ErrNotExist
	}
	return filepath.Join(dir, "media-relay.json"), nil
}

func readMediaRelaySettings() (mediaRelaySettings, error) {
	var settings mediaRelaySettings
	path, err := mediaRelayConfigPath(false)
	if err != nil {
		return settings, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return settings, err
	}
	if err := json.Unmarshal(data, &settings); err != nil {
		return settings, errors.New("invalid media relay settings; run croc relay-config HOST:PORT again")
	}
	if _, err := stream.ResolveRelayAddress("", stream.RelayConfig{Address: settings.Address}); err != nil {
		return settings, fmt.Errorf("invalid saved media relay: %w", err)
	}
	return settings, nil
}

func writeMediaRelaySettings(settings mediaRelaySettings) error {
	path, err := mediaRelayConfigPath(true)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".media-relay-*")
	if err != nil {
		return err
	}
	defer func() {
		file.Close()
		os.Remove(file.Name())
	}()
	if err := json.NewEncoder(file).Encode(settings); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

// Explicit relay options override saved settings, which override build defaults.
// Never carry a password from one of those endpoints to a different endpoint.
func resolveMediaRelay(c *cli.Context, useSaved bool) (mediaRelaySettings, error) {
	settings := mediaRelaySettings{Password: determinePass(c)}
	if c.IsSet("relay") {
		settings.Address = strings.TrimSpace(c.String("relay"))
		return settings, nil
	}
	if c.IsSet("relay6") && c.Command.Name == "chat" {
		settings.Address = strings.TrimSpace(c.String("relay6"))
		return settings, nil
	}
	if !useSaved {
		return settings, nil
	}
	saved, err := readMediaRelaySettings()
	if errors.Is(err, os.ErrNotExist) {
		saved, err = bundledMediaRelaySettings()
	}
	if err != nil {
		return settings, err
	}
	settings.Address = saved.Address
	if !c.IsSet("pass") && saved.Password != "" {
		settings.Password = saved.Password
	}
	return settings, nil
}

func mediaRelayConfigCommand() *cli.Command {
	return &cli.Command{
		Name: "relay-config", Usage: "save a private relay for call, stream and chat",
		ArgsUsage: "[HOST:PORT]",
		Flags:     []cli.Flag{&cli.BoolFlag{Name: "clear", Usage: "remove the saved relay"}},
		Action:    configureMediaRelay,
	}
}

func configureMediaRelay(c *cli.Context) error {
	if c.NArg() > 1 || (c.Bool("clear") && c.NArg() != 0) {
		return errors.New("use croc relay-config HOST:PORT, croc relay-config, or croc relay-config --clear")
	}
	if c.Bool("clear") {
		path, err := mediaRelayConfigPath(false)
		if err == nil {
			err = os.Remove(path)
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		fmt.Fprintln(os.Stdout, "Saved media relay cleared.")
		return nil
	}
	if !c.Args().Present() {
		settings, err := readMediaRelaySettings()
		if errors.Is(err, os.ErrNotExist) {
			settings, err = bundledMediaRelaySettings()
			if err != nil {
				return err
			}
			if settings.Address == "" {
				fmt.Fprintln(os.Stdout, "No default media relay configured.")
			} else {
				fmt.Fprintf(os.Stdout, "Relay bundled with this build: %s\n", safeStreamLabel(settings.Address))
			}
			return nil
		}
		if err != nil {
			return err
		}
		fmt.Fprintf(os.Stdout, "Saved media relay: %s\n", safeStreamLabel(settings.Address))
		return nil
	}
	address, err := stream.ResolveRelayAddress("", stream.RelayConfig{Address: strings.TrimSpace(c.Args().First())})
	if err != nil {
		return err
	}
	var password string
	if c.IsSet("pass") {
		password = determinePass(c)
	} else if term.IsTerminal(int(os.Stdin.Fd())) {
		fmt.Fprint(os.Stderr, "Relay password (Enter for default): ")
		input, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		if err != nil {
			return err
		}
		password = strings.TrimSpace(string(input))
		clear(input)
	}
	if err := writeMediaRelaySettings(mediaRelaySettings{Address: address, Password: password}); err != nil {
		return err
	}
	fmt.Fprintf(os.Stdout, "Saved relay for call, stream and chat: %s\n", safeStreamLabel(address))
	return nil
}
