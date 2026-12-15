package stream

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/schollz/croc/v11/src/comm"
)

func TestViewerDeclinesBeforeCapture(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	host, err := Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	done := make(chan error, 1)
	go func() {
		done <- host.Serve(ctx, Options{Profile: Profile{Video: true}}, func(context.Context, func([]byte) error) error {
			t.Error("capture started after viewer declined")
			return nil
		})
	}()
	declined := errors.New("viewer declined")
	err = Join(ctx, host.Address(), host.Code, Options{Confirm: func(context.Context, Profile) error { return declined }}, func(context.Context, Profile, <-chan []byte, func()) error {
		t.Error("player started after viewer declined")
		return nil
	})
	if !errors.Is(err, declined) {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("host waited after viewer declined")
	}
}

func TestMediaEOFRequiresAuthenticatedStop(t *testing.T) {
	for _, graceful := range []bool{false, true} {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		a, b := net.Pipe()
		local := &controlChannel{c: comm.New(a), sendCipher: testCipher(t, "control/host-to-viewer"), receiveCipher: testCipher(t, "control/viewer-to-host")}
		peer := &controlChannel{c: comm.New(b), sendCipher: testCipher(t, "control/viewer-to-host"), receiveCipher: testCipher(t, "control/host-to-viewer")}
		peerDone := make(chan struct{})
		go func() {
			defer close(peerDone)
			defer b.Close()
			if !graceful {
				time.Sleep(30 * time.Millisecond)
				return
			}
			time.Sleep(30 * time.Millisecond)
			if err := peer.send(controlStop, nil); err != nil {
				return
			}
			_, _, _ = peer.receive(time.Second)
		}()
		err := runActive(ctx, local, nil, nil, func(context.Context) error { return io.EOF }, nil)
		a.Close()
		b.Close()
		cancel()
		<-peerDone
		if (err == nil) != graceful {
			t.Fatalf("graceful=%t: %v", graceful, err)
		}
	}
}

func TestControlDisconnectStopsMediaWorkers(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	host, err := Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	proxy, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()
	breakControl := make(chan struct{})
	proxyDone := make(chan struct{})
	go func() {
		defer close(proxyDone)
		viewer, e := proxy.Accept()
		if e != nil {
			return
		}
		defer viewer.Close()
		publisher, e := (&net.Dialer{}).DialContext(ctx, "tcp4", host.Address())
		if e != nil {
			return
		}
		defer publisher.Close()
		var copies sync.WaitGroup
		copies.Add(2)
		go func() { defer copies.Done(); _, _ = io.Copy(viewer, publisher) }()
		go func() { defer copies.Done(); _, _ = io.Copy(publisher, viewer) }()
		select {
		case <-breakControl:
		case <-ctx.Done():
		}
		viewer.Close()
		publisher.Close()
		copies.Wait()
	}()
	hostDone := make(chan error, 1)
	publisherStopped := make(chan struct{})
	go func() {
		hostDone <- host.Serve(ctx, Options{Profile: Profile{Video: true}}, func(ctx context.Context, emit func([]byte) error) error {
			defer close(publisherStopped)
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
	playerStopped := make(chan struct{})
	err = Join(ctx, proxy.Addr().String(), host.Code, Options{}, func(ctx context.Context, _ Profile, packets <-chan []byte, ready func()) error {
		defer close(playerStopped)
		ready()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-packets:
			close(breakControl)
		}
		<-ctx.Done()
		return ctx.Err()
	})
	if err == nil {
		t.Fatal("abrupt control disconnection reported success")
	}
	for _, done := range []<-chan struct{}{publisherStopped, playerStopped, proxyDone} {
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("worker survived control disconnection")
		}
	}
	select {
	case <-hostDone:
	case <-time.After(time.Second):
		t.Fatal("publisher session did not stop")
	}
}

func TestControlRejectsSequenceGap(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	c := &controlChannel{c: comm.New(a), receiveCipher: testCipher(t, "control/viewer-to-host")}
	sender := testCipher(t, "control/viewer-to-host")
	sender.next = 2
	packet, err := sender.seal(kindControl, []byte{controlReady})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- comm.New(b).Send(packet) }()
	if _, _, err = c.receive(time.Second); err == nil {
		t.Fatal("control accepted a sequence gap")
	}
	if err = <-done; err != nil {
		t.Fatal(err)
	}
}
