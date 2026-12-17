package stream

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/schollz/croc/v11/src/codephrase"
)

const MaxBroadcastViewers = 8

func relayStreamComponents(code string, slot int) (codephrase.StreamComponents, error) {
	components, err := codephrase.ParseStream(code)
	if err != nil || slot == 0 {
		return components, err
	}
	if slot < 1 || slot > MaxBroadcastViewers {
		return components, errors.New("invalid broadcast relay slot")
	}
	digest := sha256.Sum256([]byte(fmt.Sprintf("croc/stream/broadcast/v1/%s/%d", components.RoomName, slot)))
	components.RoomName = hex.EncodeToString(digest[:])
	return components, nil
}

type broadcastFanout struct {
	mu          sync.Mutex
	subscribers map[chan []byte]struct{}
	start       chan struct{}
	startOnce   sync.Once
}

func (f *broadcastFanout) publish(ctx context.Context, emit func([]byte) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	queue := make(chan []byte, 64)
	f.mu.Lock()
	f.subscribers[queue] = struct{}{}
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		delete(f.subscribers, queue)
		f.mu.Unlock()
	}()
	f.startOnce.Do(func() { close(f.start) })
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case packet := <-queue:
			if err := emit(packet); err != nil {
				return err
			}
		}
	}
}

func (f *broadcastFanout) distribute(packet []byte) error {
	if !validTS(packet) {
		return errors.New("invalid MPEG-TS datagram from capture")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.subscribers) == 0 {
		return nil
	}
	// Capture reuses its buffer. Once copied, every subscriber reads this
	// immutable packet and seals it independently with its own session key.
	packet = append([]byte(nil), packet...)
	for queue := range f.subscribers {
		enqueueDropOldest(queue, packet)
	}
	return nil
}

func runBroadcast(ctx context.Context, opts Options, limit int, capture Publisher, serve func(context.Context, Publisher) error) error {
	if limit < 2 || limit > MaxBroadcastViewers {
		return fmt.Errorf("broadcast requires 2 to %d viewer slots", MaxBroadcastViewers)
	}
	if capture == nil || (!opts.Profile.Video && !opts.Profile.Audio) || opts.Conversation != nil {
		return errors.New("broadcast requires a media publisher and no peer conversation")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Hour)
	defer cancel()
	fanout := &broadcastFanout{start: make(chan struct{}), subscribers: make(map[chan []byte]struct{})}
	results := make(chan error, 2)
	go func() { results <- serve(ctx, fanout.publish) }()
	go func() {
		select {
		case <-ctx.Done():
			results <- ctx.Err()
		case <-fanout.start:
			if err := ctx.Err(); err != nil {
				results <- err
				return
			}
			results <- capture(ctx, fanout.distribute)
		}
	}()
	err := <-results
	cancel()
	<-results
	return err
}

// ServeBroadcast accepts independent LAN viewers on one listener and invitation.
func (h *Host) ServeBroadcast(ctx context.Context, opts Options, limit int, capture Publisher) error {
	defer h.Close()
	if !opts.Relay.OnlyLocal && opts.Relay.Address != "" {
		return errors.New("LAN broadcast uses direct UDP; use relay-only broadcast for a relay")
	}
	return runBroadcast(ctx, opts, limit, capture, func(ctx context.Context, publish Publisher) error {
		ctx, cancel := context.WithCancel(ctx)
		stop := context.AfterFunc(ctx, func() { h.Close() })
		var workers sync.WaitGroup
		defer func() {
			cancel()
			workers.Wait()
			stop()
		}()
		slots := make(chan struct{}, limit)
		for {
			conn, err := h.listener.Accept()
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return err
			}
			select {
			case slots <- struct{}{}:
				workers.Add(1)
				go func() {
					defer workers.Done()
					defer func() { <-slots }()
					h.serveBroadcastViewer(ctx, conn, opts, publish)
				}()
			default:
				conn.Close()
			}
		}
	})
}

func (h *Host) serveBroadcastViewer(ctx context.Context, conn net.Conn, opts Options, publish Publisher) {
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	control, keys, err := handshake(ctx, conn, h.Code, true)
	if err == nil {
		status(opts, "Broadcast viewer authenticated")
		ctrl := &controlChannel{c: control, sendCipher: keys.controlSend, receiveCipher: keys.controlReceive,
			disarmCancellation: stop, relayConfig: opts.Relay}
		err = serveAuthenticated(ctx, conn, ctrl, keys, h.Code, h.Room, opts, publish)
	}
	if err != nil && ctx.Err() == nil {
		status(opts, fmt.Sprintf("Broadcast viewer ended: %v", err))
	}
}

// ServeRelayBroadcast serves one two-peer relay room per numbered viewer slot.
// A disconnected viewer can reconnect to that slot with the same invitation.
func ServeRelayBroadcast(ctx context.Context, code string, opts Options, limit int, capture Publisher) error {
	if _, err := codephrase.ParseStream(code); err != nil {
		return err
	}
	if _, err := ResolveRelayAddress(code, opts.Relay); err != nil {
		return err
	}
	return runBroadcast(ctx, opts, limit, capture, func(ctx context.Context, publish Publisher) error {
		var workers sync.WaitGroup
		for slot := 1; slot <= limit; slot++ {
			viewerOpts := opts
			viewerOpts.RelaySlot = slot
			viewerOpts.Status = func(text string) { status(opts, fmt.Sprintf("Viewer %d: %s", slot, text)) }
			workers.Add(1)
			go func() {
				defer workers.Done()
				for ctx.Err() == nil {
					err := ServeRelay(ctx, code, viewerOpts, publish)
					if ctx.Err() != nil {
						return
					}
					if err != nil {
						status(viewerOpts, fmt.Sprintf("Disconnected: %v", err))
					}
					timer := time.NewTimer(2 * time.Second)
					select {
					case <-ctx.Done():
						timer.Stop()
						return
					case <-timer.C:
					}
				}
			}()
		}
		workers.Wait()
		return ctx.Err()
	})
}
