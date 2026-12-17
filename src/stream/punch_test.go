package stream

import (
	"context"
	"encoding/binary"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/schollz/croc/v11/src/codephrase"
)

func TestNATPunchMediaSurvivesUDPRelayShutdown(t *testing.T) {
	addr, pass, stopUDP := startTestUDPAndTCPRelay(t)
	defer stopUDP()
	var direct atomic.Bool
	cfg := RelayConfig{Address: addr, Password: pass, DisableLocal: true}
	var count int
	runPunchStream(t, cfg, func(text string) {
		if strings.HasPrefix(text, "Receiving stream via direct UDP") {
			direct.Store(true)
		}
	}, func() bool {
		count++
		if count == 5 {
			stopUDP()
		}
		return count == 40
	})
	if !direct.Load() {
		t.Fatal("expected authenticated direct media via private relay rendezvous")
	}
}

func TestNATPunchFallbackOrder(t *testing.T) {
	for _, startsDirect := range []bool{true, false} {
		name := "blocked-at-start"
		if startsDirect {
			name = "blocked-mid-stream"
		}
		t.Run(name, func(t *testing.T) {
			addr, pass := startTestRelay(t)
			var allowDirect, allowRelay atomic.Bool
			allowDirect.Store(startsDirect)
			allowRelay.Store(true)
			startPunchTestRouter(t, addr, &allowDirect, &allowRelay)
			cfg := RelayConfig{Address: addr, Password: pass, DisableLocal: true,
				UDPIdleTimeout: 250 * time.Millisecond, UDPRetryWindow: 300 * time.Millisecond}
			var phase atomic.Int32
			var directFrames, relayFrames, tcpFrames int
			runPunchStream(t, cfg, func(text string) {
				switch {
				case strings.HasPrefix(text, "Receiving stream via direct UDP"):
					phase.Store(1)
				case strings.HasPrefix(text, "Receiving stream via UDP relay"),
					text == "UDP relay connection restored.":
					phase.Store(2)
				case strings.HasPrefix(text, "Connected via TCP relay"):
					phase.Store(3)
				}
			}, func() bool {
				switch phase.Load() {
				case 1:
					directFrames++
					if directFrames == 5 {
						allowDirect.Store(false)
					}
				case 2:
					relayFrames++
					if relayFrames == 5 {
						allowRelay.Store(false)
					}
				case 3:
					tcpFrames++
				}
				return tcpFrames == 5
			})
			if (directFrames > 0) != startsDirect || relayFrames < 5 || tcpFrames < 5 {
				t.Fatalf("wrong fallback order: direct=%d UDP relay=%d TCP relay=%d", directFrames, relayFrames, tcpFrames)
			}
		})
	}
}

func runPunchStream(t *testing.T, cfg RelayConfig, report func(string), frame func() bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	code, err := codephrase.GenerateStream()
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- ServeRelay(ctx, code, Options{Profile: Profile{Video: true}, Relay: cfg}, func(ctx context.Context, emit func([]byte) error) error {
			ticker := time.NewTicker(15 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-ticker.C:
					if err := emit(sampleTSPacket(77)); err != nil {
						return err
					}
				}
			}
		})
	}()
	defer func() { cancel(); <-done }()
	err = JoinRelay(ctx, code, Options{Relay: cfg, Status: report}, func(ctx context.Context, _ Profile, packets <-chan []byte, ready func()) error {
		ready()
		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case p := <-packets:
				if p[1] != 77 {
					return errPacket
				}
				if frame() {
					return nil
				}
			}
		}
	})
	if err != nil {
		t.Fatal(err)
	}
}

// The test router exposes separate direct/relay UDP paths and can drop either
// independently. Each peer receives direct packets from its advertised port.
func startPunchTestRouter(t *testing.T, relayAddr string, allowDirect, allowRelay *atomic.Bool) {
	t.Helper()
	addr, err := net.ResolveUDPAddr("udp4", relayAddr)
	if err != nil {
		t.Fatal(err)
	}
	relay, err := net.ListenUDP("udp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { relay.Close() })
	var direct [2]*net.UDPConn
	for i := range direct {
		direct[i], err = net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { direct[i].Close() })
	}
	var mu sync.Mutex
	var peers [2]*net.UDPAddr
	var workers sync.WaitGroup
	workers.Add(3)
	go func() {
		defer workers.Done()
		buf := make([]byte, 1500)
		for {
			n, from, err := relay.ReadFromUDP(buf)
			if err != nil {
				return
			}
			mu.Lock()
			i := 0
			if peers[0] != nil && !sameAddress(peers[0], from) {
				i = 1
			}
			peers[i] = from
			other := peers[1-i]
			mu.Unlock()
			if n == 55 && string(buf[:4]) == "CRN1" && buf[4] == 0 {
				if other != nil {
					proxy := direct[i].LocalAddr().(*net.UDPAddr)
					buf[4] = 1
					copy(buf[37:53], proxy.IP.To16())
					binary.BigEndian.PutUint16(buf[53:55], uint16(proxy.Port))
					_, _ = relay.WriteToUDP(buf[:n], from)
				}
			} else if other != nil && allowRelay.Load() {
				_, _ = relay.WriteToUDP(buf[:n], other)
			}
		}
	}()
	for i := range direct {
		go func() {
			defer workers.Done()
			buf := make([]byte, 1500)
			for {
				n, _, err := direct[i].ReadFromUDP(buf)
				if err != nil {
					return
				}
				mu.Lock()
				target := peers[1-i]
				mu.Unlock()
				if target != nil && allowDirect.Load() {
					_, _ = direct[1-i].WriteToUDP(buf[:n], target)
				}
			}
		}()
	}
	t.Cleanup(func() {
		relay.Close()
		for _, socket := range direct {
			socket.Close()
		}
		workers.Wait()
	})
}
