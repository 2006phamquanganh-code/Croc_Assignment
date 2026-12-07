package stream

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/schollz/croc/v11/src/codephrase"
	"github.com/schollz/croc/v11/src/comm"
	"github.com/schollz/croc/v11/src/models"
	"github.com/schollz/croc/v11/src/publicrelay"
	"github.com/schollz/croc/v11/src/tcp"
	"golang.org/x/time/rate"
)

// RelayConfig controls optional single-relay TCP fallback and relay-only mode.
type RelayConfig struct {
	Address        string
	Password       string
	OnlyLocal      bool
	DisableLocal   bool
	EnableFallback bool
	UDPIdleTimeout time.Duration
	UDPRetryWindow time.Duration
}

func (r RelayConfig) password() string {
	if r.Password != "" {
		return r.Password
	}
	return models.DEFAULT_PASSPHRASE
}

func (r RelayConfig) udpIdle() time.Duration {
	if r.UDPIdleTimeout > 0 {
		return r.UDPIdleTimeout
	}
	return 3 * time.Second
}

func (r RelayConfig) udpRetry() time.Duration {
	if r.UDPRetryWindow > 0 {
		return r.UDPRetryWindow
	}
	return 3 * time.Second
}

func (r RelayConfig) canFallback() bool {
	if r.OnlyLocal {
		return false
	}
	return r.Address != "" || r.EnableFallback
}

// ResolveRelayAddress returns the explicit relay address or deterministically
// selects a public Croc relay from the stream invitation.
func ResolveRelayAddress(code string, cfg RelayConfig) (string, error) {
	if cfg.Address != "" {
		return cfg.Address, nil
	}
	relays := publicrelay.Relays()
	idx, err := codephrase.RelayIndex(code, len(relays))
	if err != nil {
		return "", err
	}
	return relays[idx], nil
}

func mediaRelayRoom(room string) string {
	return room + "-media"
}

func dialRelayRoom(ctx context.Context, addr, password, room string, timeout time.Duration) (*comm.Comm, error) {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c, _, _, _, err := tcp.ConnectToTCPServerControlContext(dialCtx, addr, password, room, timeout)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("relay %s: %w", addr, err)
	}
	return c, nil
}

// ServeRelay hosts a stream session over a single Croc TCP relay (control + media).
// The relay forwards opaque AES-256-GCM frames and never inspects media content.
func ServeRelay(ctx context.Context, code string, opts Options, publish Publisher) error {
	if !opts.Profile.Video && !opts.Profile.Audio {
		return errors.New("select video or audio")
	}
	if publish == nil {
		return errors.New("publisher is required")
	}
	components, err := codephrase.ParseStream(code)
	if err != nil {
		return err
	}
	addr, err := ResolveRelayAddress(code, opts.Relay)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Hour)
	defer cancel()

	status(opts, fmt.Sprintf("Connecting to TCP relay %s...", addr))
	ctrlComm, err := dialRelayRoom(ctx, addr, opts.Relay.password(), components.RoomName, 5*time.Minute)
	if err != nil {
		return err
	}
	defer ctrlComm.Close()
	stopCtrl := context.AfterFunc(ctx, func() { ctrlComm.Close() })
	defer stopCtrl()

	c, keys, err := handshakeWithComm(ctx, ctrlComm, code, true)
	if err != nil {
		return err
	}
	status(opts, "Authenticated via TCP relay")
	ctrl := &controlChannel{c: c, sendCipher: keys.controlSend, receiveCipher: keys.controlReceive, disarmCancellation: stopCtrl}

	// Offer with UDP port 0 indicates direct TCP relay media mode.
	offer := make([]byte, 36)
	if opts.Profile.Video {
		offer[0] = 1
	}
	if opts.Profile.Audio {
		offer[1] = 1
	}
	if err = ctrl.send(controlOffer, offer); err != nil {
		return err
	}
	accepted, err := ctrl.expect(controlAccept, 2*time.Minute)
	if err != nil {
		return err
	}
	if len(accepted) != 2 {
		return errors.New("invalid stream acceptance")
	}

	mediaComm, err := dialRelayRoom(ctx, addr, opts.Relay.password(), mediaRelayRoom(components.RoomName), 30*time.Second)
	if err != nil {
		return fmt.Errorf("TCP relay media channel failed: %w", err)
	}
	defer mediaComm.Close()
	stopMedia := context.AfterFunc(ctx, func() { mediaComm.Close() })
	defer stopMedia()

	readyBody, err := ctrl.expect(controlReady, 15*time.Second)
	if err != nil {
		return err
	}
	if len(readyBody) != 0 {
		return errPacket
	}
	if opts.Confirm != nil {
		confirmCtx, cancelConfirm := context.WithTimeout(ctx, 110*time.Second)
		err = opts.Confirm(confirmCtx, opts.Profile)
		cancelConfirm()
		if err != nil {
			return err
		}
	}
	if err = ctrl.send(controlStart, nil); err != nil {
		return err
	}
	status(opts, fmt.Sprintf("Streaming via TCP relay (%s): fixed 640x480/25fps; Ctrl+C stops", addr))

	return runActive(ctx, ctrl, closerFunc(func() error { mediaComm.Close(); return nil }), nil, func(runCtx context.Context) error {
		limiter := rate.NewLimiter(300000, 32*maxDatagram)
		return publish(runCtx, func(body []byte) error {
			if !validTS(body) {
				return errors.New("invalid MPEG-TS datagram from capture")
			}
			packet, e := keys.udpSend.seal(kindMedia, body)
			if e != nil {
				return e
			}
			if e = limiter.WaitN(runCtx, len(packet)); e != nil {
				return e
			}
			if e = mediaComm.Connection().SetWriteDeadline(time.Now().Add(3 * time.Second)); e != nil {
				return e
			}
			return mediaComm.Send(packet)
		})
	}, nil)
}

// JoinRelay connects to a stream hosted over a single Croc TCP relay.
func JoinRelay(ctx context.Context, code string, opts Options, play Player) error {
	if play == nil {
		return errors.New("player is required")
	}
	components, err := codephrase.ParseStream(code)
	if err != nil {
		return err
	}
	addr, err := ResolveRelayAddress(code, opts.Relay)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Hour)
	defer cancel()

	status(opts, fmt.Sprintf("Connecting to TCP relay %s...", addr))
	ctrlComm, err := dialRelayRoom(ctx, addr, opts.Relay.password(), components.RoomName, 30*time.Second)
	if err != nil {
		return err
	}
	defer ctrlComm.Close()
	stopCtrl := context.AfterFunc(ctx, func() { ctrlComm.Close() })
	defer stopCtrl()

	c, keys, err := handshakeWithComm(ctx, ctrlComm, code, false)
	if err != nil {
		return err
	}
	status(opts, "Authenticated via TCP relay")
	ctrl := &controlChannel{c: c, sendCipher: keys.controlSend, receiveCipher: keys.controlReceive, disarmCancellation: stopCtrl}

	offer, err := ctrl.expect(controlOffer, 10*time.Second)
	if err != nil {
		return err
	}
	if len(offer) != 36 || offer[0] > 1 || offer[1] > 1 || (offer[0] == 0 && offer[1] == 0) {
		return errors.New("unsupported stream profile")
	}
	profile := Profile{Video: offer[0] == 1, Audio: offer[1] == 1}
	if opts.Confirm != nil {
		confirmCtx, cancelConfirm := context.WithTimeout(ctx, 110*time.Second)
		err = opts.Confirm(confirmCtx, profile)
		cancelConfirm()
		if err != nil {
			return err
		}
	}
	port := make([]byte, 2)
	binary.BigEndian.PutUint16(port, 0)
	if err = ctrl.send(controlAccept, port); err != nil {
		return err
	}

	mediaComm, err := dialRelayRoom(ctx, addr, opts.Relay.password(), mediaRelayRoom(components.RoomName), 30*time.Second)
	if err != nil {
		return fmt.Errorf("TCP relay media channel failed: %w", err)
	}
	defer mediaComm.Close()
	stopMedia := context.AfterFunc(ctx, func() { mediaComm.Close() })
	defer stopMedia()

	playerCtx, cancelPlayer := context.WithCancel(ctx)
	packets := make(chan []byte, 16)
	playerReady := make(chan struct{})
	playerDone := make(chan struct{})
	var playerErr error
	var once sync.Once
	go func() {
		defer close(playerDone)
		playerErr = play(playerCtx, profile, packets, func() { once.Do(func() { close(playerReady) }) })
	}()
	defer func() { cancelPlayer(); <-playerDone }()

	watchDone := make(chan struct{})
	watchEnded := make(chan struct{})
	var stopWatch sync.Once
	stopWatching := func() { stopWatch.Do(func() { close(watchDone) }); <-watchEnded }
	defer stopWatching()
	go func() {
		defer close(watchEnded)
		select {
		case <-playerDone:
			ctrlComm.Close()
			mediaComm.Close()
		case <-watchDone:
		}
	}()
	select {
	case <-playerReady:
	case <-playerDone:
		if playerErr == nil {
			return errors.New("player exited before ready")
		}
		return playerErr
	case <-time.After(10 * time.Second):
		return errors.New("player startup timed out")
	case <-ctx.Done():
		return ctx.Err()
	}
	if err = ctrl.send(controlReady, nil); err != nil {
		return err
	}
	start, err := ctrl.expect(controlStart, 2*time.Minute)
	if err != nil {
		return err
	}
	if len(start) != 0 {
		return errPacket
	}
	stopWatching()
	status(opts, fmt.Sprintf("Receiving stream via TCP relay (%s); close the player or press Ctrl+C to stop", addr))

	var received atomic.Uint64
	err = runActive(ctx, ctrl, closerFunc(func() error { mediaComm.Close(); return nil }), nil, func(runCtx context.Context) error {
		return receiveTCPMediaLoop(runCtx, mediaComm, keys.udpReceive, newReorderBufferWithTimeout(keys.udpReceive.high+1, 60*time.Millisecond), packets, playerDone, &playerErr, &received)
	}, &received)
	select {
	case <-playerDone:
		return playerErr
	default:
		return err
	}
}

func receiveTCPMediaLoop(
	ctx context.Context,
	mediaComm *comm.Comm,
	cipher *packetCipher,
	reorder *reorderBuffer,
	packets chan []byte,
	playerDone <-chan struct{},
	playerErr *error,
	received *atomic.Uint64,
) error {
	forward := func(batch [][]byte) {
		for _, b := range batch {
			enqueueDropOldest(packets, b)
		}
	}
	for ctx.Err() == nil {
		select {
		case <-playerDone:
			return *playerErr
		default:
		}
		body, err := mediaComm.ReceiveWithDeadlineLimit(time.Now().Add(10*time.Second), maxDatagram)
		if err != nil {
			select {
			case <-playerDone:
				return *playerErr
			default:
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("TCP relay media read failed: %w", err)
		}
		if bytes.Equal(body, []byte{1}) {
			continue
		}
		kind, seq, plain, err := cipher.open(body)
		if err != nil || kind != kindMedia || !validTS(plain) {
			continue
		}
		if received != nil {
			received.Add(1)
		}
		forward(reorder.push(seq, plain, time.Now()))
	}
	return ctx.Err()
}

func enqueueDropOldest(ch chan []byte, b []byte) {
	select {
	case ch <- b:
		return
	default:
	}
	select {
	case <-ch:
	default:
	}
	select {
	case ch <- b:
	default:
	}
}
