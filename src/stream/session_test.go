package stream

import (
	"context"
	"encoding/binary"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestLANSessionMediaAndShutdown(t *testing.T) {
	for _, profile := range []Profile{{Video: true}, {Audio: true}, {Video: true, Audio: true}} {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		host, err := Listen("127.0.0.1:0")
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		var emitted atomic.Uint64
		hostDone := make(chan error, 1)
		go func() {
			hostDone <- host.Serve(ctx, Options{Profile: profile}, func(ctx context.Context, emit func([]byte) error) error {
				for seq := uint64(1); ; seq++ {
					packet := make([]byte, 188)
					packet[0] = 0x47
					binary.BigEndian.PutUint64(packet[4:], seq)
					if e := emit(packet); e != nil {
						return e
					}
					emitted.Add(1)
					select {
					case <-ctx.Done():
						return ctx.Err()
					case <-time.After(time.Millisecond):
					}
				}
			})
		}()
		count := 0
		err = Join(ctx, host.Address(), host.Code, Options{}, func(ctx context.Context, p Profile, packets <-chan []byte, ready func()) error {
			if p != profile {
				return errors.New("profile mismatch")
			}
			ready()
			var previous uint64
			for {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case packet := <-packets:
					seq := binary.BigEndian.Uint64(packet[4:])
					if seq <= previous {
						return errors.New("duplicate or unordered media")
					}
					previous = seq
					count++
					if count == 40 {
						return nil
					}
				}
			}
		})
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		select {
		case err = <-hostDone:
		case <-time.After(2 * time.Second):
			cancel()
			t.Fatal("host did not stop after player exit")
		}
		cancel()
		host.Close()
		if err != nil {
			t.Fatal("host shutdown", err)
		}
		if count != 40 || emitted.Load() < 40 {
			t.Fatal("missing media", count, emitted.Load())
		}
	}
}

func TestHostCanceledWhileWaiting(t *testing.T) {
	host, err := Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- host.Serve(ctx, Options{Profile: Profile{Video: true}}, func(context.Context, func([]byte) error) error { t.Error("capture started without viewer"); return nil })
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("accept did not cancel")
	}
}

func TestActiveViewerCancellationNotifiesHost(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	host, err := Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	hostDone := make(chan error, 1)
	go func() {
		hostDone <- host.Serve(ctx, Options{Profile: Profile{Video: true}}, func(ctx context.Context, emit func([]byte) error) error {
			packet := make([]byte, 188)
			packet[0] = 0x47
			for {
				if e := emit(packet); e != nil {
					return e
				}
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(time.Millisecond):
				}
			}
		})
	}()
	viewerCtx, stopViewer := context.WithCancel(ctx)
	defer stopViewer()
	_ = Join(viewerCtx, host.Address(), host.Code, Options{}, func(ctx context.Context, _ Profile, input <-chan []byte, ready func()) error {
		ready()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-input:
			stopViewer()
			<-ctx.Done()
			return ctx.Err()
		}
	})
	select {
	case err = <-hostDone:
		if err != nil {
			t.Fatal("viewer Ctrl+C did not send authenticated STOP:", err)
		}
	case <-time.After(time.Second):
		t.Fatal("host did not stop")
	}
}
