//go:build linux

package cli

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"
)

func TestStreamPromptCancellationRestoresTerminal(t *testing.T) {
	master, slave, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer master.Close()
	defer slave.Close()
	oldIn, oldOut := os.Stdin, os.Stdout
	os.Stdin, os.Stdout = slave, slave
	defer func() { os.Stdin, os.Stdout = oldIn, oldOut }()
	before, err := unix.IoctlGetTermios(int(slave.Fd()), unix.TCGETS)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, e := streamLine(ctx, "Invitation: ", true); done <- e }()
	// Wait for the prompt to enter raw mode, without sending any invitation.
	until := time.Now().Add(time.Second)
	for time.Now().Before(until) {
		state, e := unix.IoctlGetTermios(int(slave.Fd()), unix.TCGETS)
		if e != nil {
			t.Fatal(e)
		}
		if state.Lflag&unix.ECHO == 0 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case err = <-done:
		if err != context.Canceled {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("prompt ignored cancellation")
	}
	after, err := unix.IoctlGetTermios(int(slave.Fd()), unix.TCGETS)
	if err != nil {
		t.Fatal(err)
	}
	if *before != *after {
		t.Fatal("terminal state not restored")
	}
}

func TestStreamDeviceLabelSanitization(t *testing.T) {
	s := safeStreamLabel("camera\x1b[31m\u009b\u202e\nname")
	if strings.ContainsAny(s, "\x1b\u009b\u202e\n") {
		t.Fatal("terminal controls not removed", s)
	}
}
