package stream

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/schollz/croc/v11/src/codephrase"
)

func TestBroadcastSharesCaptureAndSurvivesViewerLeaving(t *testing.T) {
	for _, mode := range []string{"LAN", "relay"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			opts := Options{Profile: Profile{Video: true}, Relay: RelayConfig{OnlyLocal: true}}
			var captures atomic.Int32
			var udpViewers atomic.Int32
			capture := func(ctx context.Context, emit func([]byte) error) error {
				captures.Add(1)
				ticker := time.NewTicker(10 * time.Millisecond)
				defer ticker.Stop()
				for {
					select {
					case <-ctx.Done():
						return ctx.Err()
					case <-ticker.C:
						if err := emit(sampleTSPacket(42)); err != nil {
							return err
						}
					}
				}
			}

			var code string
			var serve func() error
			var join func(context.Context, int, Player) error
			if mode == "LAN" {
				host, err := Listen("127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				defer host.Close()
				code = host.Code
				serve = func() error { return host.ServeBroadcast(ctx, opts, 2, capture) }
				join = func(ctx context.Context, _ int, play Player) error {
					return Join(ctx, host.Address(), code, opts, play)
				}
			} else {
				addr, pass, stopUDP := startTestUDPAndTCPRelay(t)
				defer stopUDP()
				opts.Relay = RelayConfig{Address: addr, Password: pass, DisableLocal: true, SkipNATPunch: true}
				var err error
				code, err = codephrase.GenerateStream()
				if err != nil {
					t.Fatal(err)
				}
				serve = func() error { return ServeRelayBroadcast(ctx, code, opts, 2, capture) }
				join = func(ctx context.Context, slot int, play Player) error {
					viewerOpts := opts
					viewerOpts.RelaySlot = slot
					viewerOpts.Status = func(text string) {
						if strings.HasPrefix(text, "Receiving stream via UDP relay") {
							udpViewers.Add(1)
						}
					}
					return JoinRelay(ctx, code, viewerOpts, play)
				}
			}
			hostDone := make(chan error, 1)
			go func() { hostDone <- serve() }()
			defer func() {
				cancel()
				<-hostDone
			}()

			type viewer struct {
				stop   context.CancelFunc
				frames chan struct{}
				done   chan error
			}
			startViewer := func(slot int) viewer {
				viewCtx, stop := context.WithCancel(ctx)
				v := viewer{stop: stop, frames: make(chan struct{}, 1), done: make(chan error, 1)}
				go func() {
					v.done <- join(viewCtx, slot, func(ctx context.Context, _ Profile, packets <-chan []byte, ready func()) error {
						ready()
						for {
							select {
							case <-ctx.Done():
								return ctx.Err()
							case packet := <-packets:
								if !validTS(packet) || packet[1] != 42 {
									return errPacket
								}
								select {
								case v.frames <- struct{}{}:
								default:
								}
							}
						}
					})
				}()
				return v
			}
			awaitFrame := func(v viewer) {
				t.Helper()
				select {
				case <-v.frames:
				case err := <-v.done:
					t.Fatalf("viewer ended before receiving media: %v", err)
				case <-ctx.Done():
					t.Fatal("timed out waiting for broadcast media")
				}
			}
			a := startViewer(1)
			defer a.stop()
			awaitFrame(a)
			b := startViewer(2)
			defer b.stop()
			awaitFrame(b)
			awaitFrame(a)
			a.stop()
			select {
			case <-a.done:
			case <-ctx.Done():
				t.Fatal("first viewer did not stop")
			}
			awaitFrame(b)
			awaitFrame(b)
			rejoined := startViewer(1)
			defer rejoined.stop()
			awaitFrame(rejoined)
			awaitFrame(b)
			if captures.Load() != 1 {
				t.Fatalf("started %d publishers for two viewers", captures.Load())
			}
			if mode == "relay" && udpViewers.Load() != 3 {
				t.Fatalf("expected three UDP relay sessions including the rejoin, got %d", udpViewers.Load())
			}
		})
	}
}
