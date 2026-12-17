package cli

import (
	"os"
	"testing"

	"github.com/schollz/croc/v11/internal/cli"
	"github.com/schollz/croc/v11/src/models"
)

func TestMediaRelayConfigShortCommands(t *testing.T) {
	t.Setenv("CROC_CONFIG_DIR", t.TempDir())
	for _, name := range []string{"CROC_RELAY", "CROC_RELAY6", "CROC_PASS"} {
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	if err := newApp().Run([]string{"croc", "--pass", "media-password", "relay-config", "127.0.0.1:9009"}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args     []string
		address  string
		password string
		lanOnly  bool
	}{
		{[]string{"chat"}, "127.0.0.1:9009", "media-password", false},
		{[]string{"chat", "--join"}, "127.0.0.1:9009", "media-password", false},
		{[]string{"call"}, "127.0.0.1:9009", "media-password", false},
		{[]string{"stream", "--join"}, "127.0.0.1:9009", "media-password", false},
		{[]string{"--relay", "127.0.0.1:9011", "stream"}, "127.0.0.1:9011", models.DEFAULT_PASSPHRASE, false},
		{[]string{"--local", "call"}, "", models.DEFAULT_PASSPHRASE, true},
		{[]string{"stream", "--broadcast"}, "", models.DEFAULT_PASSPHRASE, true},
	} {
		app := newApp()
		for _, cmd := range app.Commands {
			switch cmd.Name {
			case "chat":
				cmd.Action = func(c *cli.Context) error {
					settings, err := resolveMediaRelay(c, true)
					if err == nil && (settings.Address != tc.address || settings.Password != tc.password) {
						t.Fatalf("%v: wrong chat relay settings", tc.args)
					}
					return err
				}
			case "call", "stream":
				cmd.Action = func(c *cli.Context) error {
					cfg, err := streamRelayConfig(c)
					if err != nil {
						return err
					}
					if cfg.Address != tc.address || cfg.Password != tc.password || cfg.OnlyLocal != tc.lanOnly || cfg.DisableLocal {
						t.Fatalf("%v: wrong media relay or LAN mode", tc.args)
					}
					return validateStreamOptions(c, cfg)
				}
			}
		}
		if err := app.Run(append([]string{"croc"}, tc.args...)); err != nil {
			t.Fatal(err)
		}
	}
	if err := newApp().Run([]string{"croc", "relay-config", "--clear"}); err != nil {
		t.Fatal(err)
	}
	if _, err := readMediaRelaySettings(); err == nil {
		t.Fatal("cleared relay settings still exist")
	}
}

func TestMediaRelayBundledDefault(t *testing.T) {
	t.Setenv("CROC_CONFIG_DIR", t.TempDir())
	for _, name := range []string{"CROC_RELAY", "CROC_RELAY6", "CROC_PASS"} {
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	setTestBundledRelay(t, "relay.example:9009", "build-pass")
	for _, test := range []struct {
		args              []string
		address, password string
	}{
		{[]string{"call"}, "relay.example:9009", "build-pass"},
		{[]string{"stream", "--join"}, "relay.example:9009", "build-pass"},
		{[]string{"chat"}, "relay.example:9009", "build-pass"},
		{[]string{"--pass", "operator-pass", "call"}, "relay.example:9009", "operator-pass"},
		{[]string{"--relay", "other.example:9009", "chat"}, "other.example:9009", models.DEFAULT_PASSPHRASE},
	} {
		app := newApp()
		for _, cmd := range app.Commands {
			switch cmd.Name {
			case "call", "stream", "chat":
				cmd.Action = func(c *cli.Context) error {
					settings, err := resolveMediaRelay(c, true)
					if err == nil && (settings.Address != test.address || settings.Password != test.password) {
						t.Fatalf("%v resolved the wrong build relay settings", test.args)
					}
					return err
				}
			}
		}
		if err := app.Run(append([]string{"croc"}, test.args...)); err != nil {
			t.Fatal(err)
		}
	}
}

func setTestBundledRelay(t *testing.T, address, password string) {
	t.Helper()
	oldAddress, oldPassword := bundledMediaRelayAddress, bundledMediaRelayPassword
	t.Cleanup(func() { bundledMediaRelayAddress, bundledMediaRelayPassword = oldAddress, oldPassword })
	bundledMediaRelayAddress, bundledMediaRelayPassword = address, password
}
