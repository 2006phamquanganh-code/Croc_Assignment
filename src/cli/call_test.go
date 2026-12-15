package cli

import (
	"testing"

	"github.com/schollz/croc/v11/internal/cli"
)

func TestCallOptions(t *testing.T) {
	for _, tc := range []struct {
		args  []string
		valid bool
	}{
		{[]string{"croc", "call"}, true},
		{[]string{"croc", "call", "--join", "--test-source", "--quality", "1080p"}, true},
		{[]string{"croc", "call", "--join", "--camera", "camera B", "--microphone", "micro B"}, true},
		{[]string{"croc", "call", "--no-chat"}, false},
		{[]string{"croc", "call", "--quality", "bad"}, false},
	} {
		app := newApp()
		for _, cmd := range app.Commands {
			if cmd.Name == "call" {
				cmd.Action = func(c *cli.Context) error {
					if !c.Bool("two-way") || !c.Bool("mic") {
						t.Fatal("call must default to two-way video and microphone")
					}
					return validateStreamOptions(c)
				}
			}
		}
		if err := app.Run(tc.args); (err == nil) != tc.valid {
			t.Fatal(tc.args, err)
		}
	}
}
