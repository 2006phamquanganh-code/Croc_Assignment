package cli

import (
	"github.com/schollz/croc/v11/internal/cli"
	"testing"
)

func TestStreamOptions(t *testing.T) {
	t.Setenv("CROC_CONFIG_DIR", t.TempDir())
	setTestBundledRelay(t, "", "")
	for _, tc := range []struct {
		args []string
		ok   bool
	}{
		{[]string{"croc", "stream"}, true},
		{[]string{"croc", "stream", "--quality", "720p"}, true},
		{[]string{"croc", "stream", "--quality", "1080p"}, true},
		{[]string{"croc", "stream", "--quality", "bad"}, false},
		{[]string{"croc", "stream", "--join", "--quality", "720p"}, false},
		{[]string{"croc", "--yes", "stream", "--test-source"}, true},
		{[]string{"croc", "stream", "--join", "--connect", "127.0.0.1:1234"}, true},
		{[]string{"croc", "stream", "--connect", "127.0.0.1:1234"}, false},
		{[]string{"croc", "stream", "--join", "--camera", "/dev/video0"}, false},
		{[]string{"croc", "stream", "--audio-only", "--camera", "/dev/video0"}, false},
		{[]string{"croc", "--relay", "localhost:9009", "stream"}, true},
		{[]string{"croc", "--relay", "localhost:9009", "stream", "--no-local", "--join"}, true},
		{[]string{"croc", "--local", "stream"}, true},
		{[]string{"croc", "--local", "--relay", "localhost:9009", "stream"}, false},
		{[]string{"croc", "--local", "stream", "--no-local"}, false},
		{[]string{"croc", "stream", "--no-local"}, false},
		{[]string{"croc", "--relay", "", "stream", "--no-local"}, false},
		{[]string{"croc", "stream", "--no-local", "--join", "--connect", "127.0.0.1:1234"}, false},
		{[]string{"croc", "stream", "secret-code"}, false},
		{[]string{"croc", "stream", "--broadcast", "--viewers", "3"}, true},
		{[]string{"croc", "stream", "--broadcast", "--viewers", "9"}, false},
		{[]string{"croc", "stream", "--broadcast", "--two-way"}, false},
		{[]string{"croc", "stream", "--broadcast", "--join", "--connect", "127.0.0.1:10011"}, true},
		{[]string{"croc", "--relay", "localhost:9009", "stream", "--broadcast", "--no-local", "--join", "--slot", "2"}, true},
		{[]string{"croc", "--relay", "localhost:9009", "stream", "--broadcast", "--no-local", "--join"}, false},
	} {
		app := newApp()
		for _, cmd := range app.Commands {
			if cmd.Name == "stream" {
				cmd.Action = func(c *cli.Context) error {
					cfg, err := streamRelayConfig(c)
					if err != nil {
						return err
					}
					return validateStreamOptions(c, cfg)
				}
			}
		}
		err := app.Run(tc.args)
		if (err == nil) != tc.ok {
			t.Fatalf("%v: %v", tc.args, err)
		}
	}
}
