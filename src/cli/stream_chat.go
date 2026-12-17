package cli

import (
	"context"
	"fmt"
	"os"

	"github.com/schollz/croc/v11/internal/cli"
	"github.com/schollz/croc/v11/src/stream"
	"github.com/schollz/croc/v11/src/stream/media"
	"golang.org/x/term"
)

// Device and invitation prompts finish before entering the chat editor.
func runStreamWithChat(c *cli.Context, opts stream.Options, live *media.LiveCapture, work func(context.Context, stream.Options) error) error {
	opts.MediaBytesPerSecond = 1250000 // Up to 8 Mbit/s video plus TS/audio overhead.
	interactive := term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd()))
	if c.Bool("broadcast") || c.Bool("no-chat") || (!interactive && !c.Bool("stdio")) {
		return work(c.Context, opts)
	}
	ctx, cancel := context.WithCancel(c.Context)
	defer cancel()
	var controls interface{ Command(string) (string, bool) }
	if live != nil {
		controls = live
	}
	s := stream.NewConversation(ctx, controls)
	if c.Bool("two-way") {
		path, err := media.FindTool("ffplay")
		if err != nil {
			return err
		}
		if live == nil {
			return fmt.Errorf("cuoc goi hai chieu can camera/micro o ca hai dau")
		}
		viewer := (media.Viewer{FFplay: path, Title: "Croc Call - nguoi ben kia"}).Play
		if err := s.EnableDuplex(stream.Duplex{Host: !c.Bool("join"), Profile: opts.Profile, Publish: live.Publish, Play: viewer}); err != nil {
			return err
		}
	}
	opts.Conversation = s
	opts.Status = s.Info
	// Invoking stream authorizes capture after PAKE, never before authentication.
	// Avoid competing terminal prompts once the chat editor owns stdin.
	opts.Confirm = nil
	if live != nil {
		fmt.Fprintf(os.Stdout, "%s\r\n", safeChatText(live.Status()))
	}
	if c.Bool("two-way") {
		fmt.Fprint(os.Stdout, "Video/am thanh HAI CHIEU + chat; chi chia se MOT ma moi. /help de xem lenh.\r\n")
	} else {
		fmt.Fprint(os.Stdout, "Video mot chieu; chat hai chieu cung ma moi. /help de xem lenh.\r\n")
	}
	fmt.Fprint(os.Stdout, "Camera/micro chi truyen sau khi xac thuc.\r\n")
	if !c.Bool("stdio") {
		state, err := term.MakeRaw(int(os.Stdin.Fd()))
		if err != nil {
			return err
		}
		defer term.Restore(int(os.Stdin.Fd()), state)
		restore, err := configureChatConsole(os.Stdin, os.Stdout)
		if err != nil {
			return err
		}
		defer restore()
	}
	input := make(chan chatInputResult, 16)
	inputDone := make(chan struct{})
	go func() {
		defer close(inputDone)
		defer close(input)
		reader := chatInput{file: os.Stdin}
		for {
			var b []byte
			var err error
			if c.Bool("stdio") {
				b = make([]byte, 4096)
				n, e := os.Stdin.Read(b)
				b, err = b[:n], e
			} else {
				b, err = reader.read(ctx)
			}
			if len(b) > 0 {
				select {
				case input <- chatInputResult{data: b}:
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				select {
				case input <- chatInputResult{err: err}:
				case <-ctx.Done():
				}
				return
			}
		}
	}()
	defer func() {
		cancel()
		if c.Bool("stdio") {
			_ = os.Stdin.Close()
		}
		<-inputDone
	}()
	s.Start(func(ctx context.Context) error { return work(ctx, opts) })
	defer func() { s.Close(); s.Wait() }()
	return runChatUI(ctx, s, input, os.Stdout, "Stream bao mat da ket noi. Go tin nhan trong luc video dang chay; /help de xem lenh.")
}
