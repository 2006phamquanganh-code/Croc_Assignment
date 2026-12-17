package stream

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/schollz/croc/v11/src/codephrase"
	"github.com/schollz/croc/v11/src/tcp"
)

func startTestRelay(t *testing.T) (string, string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := fmt.Sprintf("%d", ln.Addr().(*net.TCPAddr).Port)
	ln.Close()

	pass := "test-stream-relay-pass"
	errCh := make(chan error, 1)
	go func() {
		errCh <- tcp.Run("info", "127.0.0.1", port, pass)
	}()
	addr := net.JoinHostPort("127.0.0.1", port)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		c, e := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if e == nil {
			c.Close()
			return addr, pass
		}
		select {
		case e := <-errCh:
			t.Fatalf("test relay exited early: %v", e)
		default:
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("test relay did not start on %s", addr)
	return "", ""
}

func sampleTSPacket(marker byte) []byte {
	b := make([]byte, 188)
	b[0] = 0x47
	b[1] = marker
	return b
}

func TestResolveRelayRequiresExplicitAddress(t *testing.T) {
	code, err := codephrase.GenerateStream()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveRelayAddress(code, RelayConfig{EnableFallback: true}); err == nil {
		t.Fatal("stream selected a public relay without an explicit address")
	}
	const address = "127.0.0.1:9009"
	if got, err := ResolveRelayAddress(code, RelayConfig{Address: address}); err != nil || got != address {
		t.Fatal("explicit relay was not retained", got, err)
	}
	for _, public := range []string{"1.getcroc.com:9009", "4.GETCROC.COM.:9009", "croc.schollz.com:9009", "croc6.schollz.com:9009"} {
		if _, err := ResolveRelayAddress(code, RelayConfig{Address: public}); err == nil {
			t.Fatalf("accepted public relay %s", public)
		}
	}
}

func TestSingleTCPRelayStream(t *testing.T) {
	relayAddr, relayPass := startTestRelay(t)
	code, err := codephrase.GenerateStream()
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	relayCfg := RelayConfig{
		Address:          relayAddr,
		Password:         relayPass,
		DisableLocal:     true,
		UDPStartupWindow: 300 * time.Millisecond,
	}

	hostDone := make(chan error, 1)
	go func() {
		hostDone <- ServeRelay(ctx, code, Options{
			Profile: Profile{Video: true, Audio: true},
			Relay:   relayCfg,
		}, func(pctx context.Context, emit func([]byte) error) error {
			for i := 0; i < 20; i++ {
				if e := emit(sampleTSPacket(byte(i))); e != nil {
					return e
				}
				time.Sleep(5 * time.Millisecond)
			}
			<-pctx.Done()
			return pctx.Err()
		})
	}()

	var got [][]byte
	joinErr := JoinRelay(ctx, code, Options{
		Relay: relayCfg,
	}, func(pctx context.Context, p Profile, packets <-chan []byte, ready func()) error {
		if !p.Video || !p.Audio {
			return fmt.Errorf("unexpected profile: %+v", p)
		}
		ready()
		for {
			select {
			case pkt := <-packets:
				got = append(got, pkt)
				if len(got) >= 10 {
					return nil
				}
			case <-pctx.Done():
				return pctx.Err()
			}
		}
	})
	cancel()
	if joinErr != nil {
		t.Fatalf("JoinRelay failed: %v", joinErr)
	}
	<-hostDone
	if len(got) < 10 {
		t.Fatalf("expected at least 10 TS packets via TCP relay, got %d", len(got))
	}
	for i, pkt := range got {
		if !bytes.Equal(pkt, sampleTSPacket(byte(i))) {
			t.Fatalf("packet %d mismatch", i)
		}
	}
}

func TestUDPToTCPRelayLiveFallback(t *testing.T) {
	relayAddr, relayPass := startTestRelay(t)
	host, err := Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	relayCfg := RelayConfig{
		Address:        relayAddr,
		Password:       relayPass,
		EnableFallback: true,
		UDPIdleTimeout: 300 * time.Millisecond,
		UDPRetryWindow: 350 * time.Millisecond,
	}

	var mu sync.Mutex
	var statuses []string
	recordStatus := func(s string) {
		mu.Lock()
		statuses = append(statuses, s)
		mu.Unlock()
	}

	var dropUDP atomic.Bool
	var sentCount atomic.Int32
	hostDone := make(chan error, 1)
	go func() {
		hostDone <- host.Serve(ctx, Options{
			Profile: Profile{Video: true},
			Relay:   relayCfg,
			Status:  recordStatus,
		}, func(pctx context.Context, emit func([]byte) error) error {
			for i := 0; pctx.Err() == nil; i++ {
				if dropUDP.Load() {
					// Simulate UDP blackout until fallback switches host to TCP relay.
					mu.Lock()
					switched := false
					for _, s := range statuses {
						if strings.Contains(s, "Switched to TCP relay") {
							switched = true
							break
						}
					}
					mu.Unlock()
					if !switched {
						time.Sleep(30 * time.Millisecond)
						continue
					}
				}
				if e := emit(sampleTSPacket(byte(i % 250))); e != nil {
					return e
				}
				sentCount.Add(1)
				time.Sleep(15 * time.Millisecond)
			}
			return pctx.Err()
		})
	}()

	var receivedBefore, receivedAfter int
	joinErr := Join(ctx, host.Address(), host.Code, Options{
		Relay:  relayCfg,
		Status: recordStatus,
	}, func(pctx context.Context, _ Profile, packets <-chan []byte, ready func()) error {
		ready()
		for {
			select {
			case <-packets:
				if !dropUDP.Load() {
					receivedBefore++
					if receivedBefore >= 5 {
						// Trigger mid-session UDP blackout.
						dropUDP.Store(true)
					}
				} else {
					receivedAfter++
					if receivedAfter >= 5 {
						return nil
					}
				}
			case <-pctx.Done():
				return pctx.Err()
			}
		}
	})
	cancel()
	if joinErr != nil {
		t.Fatalf("Join with live UDP->TCP fallback failed: %v", joinErr)
	}
	<-hostDone

	mu.Lock()
	allStatus := strings.Join(statuses, "\n")
	mu.Unlock()
	if !strings.Contains(allStatus, "retrying UDP") {
		t.Fatalf("expected UDP retry status, got:\n%s", allStatus)
	}
	if !strings.Contains(allStatus, "TCP relay") {
		t.Fatalf("expected TCP relay fallback status, got:\n%s", allStatus)
	}
	if receivedBefore < 5 || receivedAfter < 5 {
		t.Fatalf("expected packets before (%d) and after (%d) fallback", receivedBefore, receivedAfter)
	}
}

func startTestUDPAndTCPRelay(t *testing.T) (addr, pass string, stopUDP func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	portNum := ln.Addr().(*net.TCPAddr).Port
	port := fmt.Sprintf("%d", portNum)
	ln.Close()

	pass = "test-udp-tcp-relay-pass"
	errCh := make(chan error, 1)
	go func() {
		errCh <- tcp.Run("info", "127.0.0.1", port, pass)
	}()

	udpCtx, cancelUDP := context.WithCancel(context.Background())
	go func() {
		_ = tcp.RunUDPRelay(udpCtx, "127.0.0.1", port)
	}()

	addr = net.JoinHostPort("127.0.0.1", port)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		c, e := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if e == nil {
			c.Close()
			return addr, pass, cancelUDP
		}
		select {
		case e := <-errCh:
			cancelUDP()
			t.Fatalf("test relay exited early: %v", e)
		default:
		}
		time.Sleep(30 * time.Millisecond)
	}
	cancelUDP()
	t.Fatalf("test relay did not start on %s", addr)
	return "", "", func() {}
}

func TestUDPRelayStreamAndLiveFallbackToTCP(t *testing.T) {
	relayAddr, relayPass, stopUDP := startTestUDPAndTCPRelay(t)
	defer stopUDP()

	code, err := codephrase.GenerateStream()
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	relayCfg := RelayConfig{
		Address:          relayAddr,
		Password:         relayPass,
		DisableLocal:     true,
		SkipNATPunch:     true,
		UDPStartupWindow: 2 * time.Second,
		UDPIdleTimeout:   300 * time.Millisecond,
		UDPRetryWindow:   350 * time.Millisecond,
	}

	var mu sync.Mutex
	var statuses []string
	recordStatus := func(s string) {
		mu.Lock()
		statuses = append(statuses, s)
		mu.Unlock()
	}

	hostDone := make(chan error, 1)
	go func() {
		hostDone <- ServeRelay(ctx, code, Options{
			Profile: Profile{Video: true},
			Relay:   relayCfg,
			Status:  recordStatus,
		}, func(pctx context.Context, emit func([]byte) error) error {
			for i := 0; pctx.Err() == nil; i++ {
				if e := emit(sampleTSPacket(byte(i % 250))); e != nil {
					return e
				}
				time.Sleep(15 * time.Millisecond)
			}
			return pctx.Err()
		})
	}()

	var udpKilled atomic.Bool
	var receivedUDP, receivedTCP int
	joinErr := JoinRelay(ctx, code, Options{
		Relay:  relayCfg,
		Status: recordStatus,
	}, func(pctx context.Context, _ Profile, packets <-chan []byte, ready func()) error {
		ready()
		for {
			select {
			case <-packets:
				if !udpKilled.Load() {
					receivedUDP++
					if receivedUDP >= 5 {
						// Stop UDP relay mid-session to prove live UDP -> TCP relay fallback.
						udpKilled.Store(true)
						stopUDP()
					}
				} else {
					receivedTCP++
					if receivedTCP >= 5 {
						return nil
					}
				}
			case <-pctx.Done():
				return pctx.Err()
			}
		}
	})
	cancel()
	if joinErr != nil {
		t.Fatalf("JoinRelay UDP->TCP fallback failed: %v", joinErr)
	}
	<-hostDone

	mu.Lock()
	allStatus := strings.Join(statuses, "\n")
	mu.Unlock()
	if !strings.Contains(allStatus, "via UDP relay") {
		t.Fatalf("expected initial UDP relay streaming, got:\n%s", allStatus)
	}
	if !strings.Contains(allStatus, "UDP relay interrupted; retrying UDP") {
		t.Fatalf("expected UDP retry notification, got:\n%s", allStatus)
	}
	if !strings.Contains(allStatus, "Connected via TCP relay") {
		t.Fatalf("expected live fallback to TCP relay, got:\n%s", allStatus)
	}
	if receivedUDP < 5 || receivedTCP < 5 {
		t.Fatalf("expected packets over UDP (%d) and after TCP fallback (%d)", receivedUDP, receivedTCP)
	}
}
