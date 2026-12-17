package cli

import (
	"testing"

	"github.com/schollz/croc/v11/internal/cli"
)

func TestCallOptions(t *testing.T) {
	t.Setenv("CROC_CONFIG_DIR", t.TempDir())
	setTestBundledRelay(t, "", "")
	for _, tc := range []struct {
		args  []string
		valid bool
	}{
		{[]string{"croc", "call"}, true},
		{[]string{"croc", "call", "--join", "--test-source", "--quality", "1080p"}, true},
		{[]string{"croc", "call", "--join", "--camera", "camera B", "--microphone", "micro B"}, true},
		{[]string{"croc", "call", "--no-chat"}, false},
		{[]string{"croc", "call", "--quality", "bad"}, false},
		{[]string{"croc", "call", "--no-local"}, false},
		{[]string{"croc", "--relay", "127.0.0.1:9009", "call", "--no-local"}, true},
		{[]string{"croc", "--relay", "127.0.0.1:9009", "call", "--no-local", "--join"}, true},
	} {
		app := newApp()
		for _, cmd := range app.Commands {
			if cmd.Name == "call" {
				cmd.Action = func(c *cli.Context) error {
					if !c.Bool("two-way") || !c.Bool("mic") {
						t.Fatal("call must default to two-way video and microphone")
					}
					cfg, err := streamRelayConfig(c)
					if err != nil {
						return err
					}
					return validateStreamOptions(c, cfg)
				}
			}
		}
		if err := app.Run(tc.args); (err == nil) != tc.valid {
			t.Fatal(tc.args, err)
		}
	}
}

func TestCallPrivateRelayEnvironment(t *testing.T) {
	t.Setenv("CROC_RELAY", "127.0.0.1:9009")
	t.Setenv("CROC_PASS", "test-private-relay")
	app := newApp()
	for _, cmd := range app.Commands {
		if cmd.Name == "call" {
			cmd.Action = func(c *cli.Context) error {
				cfg, err := streamRelayConfig(c)
				if err != nil {
					return err
				}
				if err := validateStreamOptions(c, cfg); err != nil {
					return err
				}
				if cfg.Address != "127.0.0.1:9009" || cfg.Password != "test-private-relay" || cfg.OnlyLocal || !cfg.DisableLocal {
					t.Fatal("relay environment was not applied", cfg.Address)
				}
				return nil
			}
		}
	}
	if err := app.Run([]string{"croc", "call", "--no-local"}); err != nil {
		t.Fatal(err)
	}
}
