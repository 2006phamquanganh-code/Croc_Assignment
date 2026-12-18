package stream

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/schollz/croc/v11/src/comm"
	"github.com/schollz/croc/v11/src/models"
	"github.com/schollz/croc/v11/src/publicrelay"
	"github.com/schollz/croc/v11/src/tcp"
	"golang.org/x/time/rate"
)

// RelayConfig controls single-relay UDP/TCP streaming and live fallback behavior.
type RelayConfig struct {
	Address          string
	Password         string
	OnlyLocal        bool
	DisableLocal     bool
	EnableFallback   bool
	UDPIdleTimeout   time.Duration
	UDPRetryWindow   time.Duration
	UDPStartupWindow time.Duration
	SkipNATPunch     bool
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

func (r RelayConfig) udpStartup() time.Duration {
	if r.UDPStartupWindow > 0 {
		return r.UDPStartupWindow
	}
	return 2500 * time.Millisecond
}

func (r RelayConfig) canFallback() bool {
	if r.OnlyLocal {
		return false
	}
	return r.Address != ""
}

// ResolveRelayAddress returns the explicit custom relay address.
// No public relay is selected automatically for live media streaming.
func ResolveRelayAddress(_ string, cfg RelayConfig) (string, error) {
	if cfg.Address == "" {
		return "", errors.New("stream relay requires --relay <host:port> (public relays are not used for streaming)")
	}
	host, port, err := net.SplitHostPort(cfg.Address)
	if err != nil || host == "" || port == "" {
		return "", errors.New("stream relay requires an explicit host:port")
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	for _, public := range append(publicrelay.Relays(), models.DEFAULT_RELAY, models.DEFAULT_RELAY6) {
		publicHost, _, _ := net.SplitHostPort(public)
		if host == publicHost {
			return "", errors.New("call and stream require a private relay, not a Croc public relay")
		}
	}
	return cfg.Address, nil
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

// ServeRelay hosts a stream session via a single Croc relay.
// TCP control stays on the relay. Media prefers direct UDP, then UDP relay,
// and finally TCP on the same relay.
func ServeRelay(ctx context.Context, code string, opts Options, publish Publisher) error {
	if !opts.Profile.Video && !opts.Profile.Audio {
		return errors.New("select video or audio")
	}
	if publish == nil {
		return errors.New("publisher is required")
	}
	components, err := relayStreamComponents(code, opts.RelaySlot)
	if err != nil {
		return err
	}
	addr, err := ResolveRelayAddress(code, opts.Relay)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Hour)
	defer cancel()

	status(opts, fmt.Sprintf("Connecting to relay %s...", addr))
	ctrlComm, err := dialRelayRoom(ctx, addr, opts.Relay.password(), components.RoomName, 5*time.Minute)
	if err != nil {
		return err
	}
	defer ctrlComm.Close()
	stopCtrl := context.AfterFunc(ctx, func() { ctrlComm.Close() })
	defer stopCtrl()

	// The relay admits the host as soon as the room is created. Give the viewer
	// time to paste the invitation before starting the PAKE exchange deadline.
	c, keys, err := handshakeWithRoom(ctx, ctrlComm, components, true, 5*time.Minute)
	if err != nil {
		return err
	}
	status(opts, "Authenticated via relay")
	ctrl := &controlChannel{c: c, sendCipher: keys.controlSend, receiveCipher: keys.controlReceive, disarmCancellation: stopCtrl, conversation: opts.Conversation}

	// The legacy reserved field is zero unless this peer offers NAT punching.
	// Old viewers return a zero field and continue with the UDP relay setup.
	offer := make([]byte, 36)
	if !opts.Relay.SkipNATPunch {
		offer[3] = relayPunchCapability
	}
	if opts.Profile.Video {
		offer[0] = 1
	}
	if opts.Profile.Audio {
		offer[1] = 1
	}
	if _, err = rand.Read(offer[4:]); err != nil {
		return err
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

	udp, relayUDPAddr := relayMediaUDP(addr)
	if udp != nil {
		defer udp.Close()
	}
	var directPeer *net.UDPAddr
	var registration []byte
	if offer[3] == relayPunchCapability && binary.BigEndian.Uint16(accepted) == relayPunchCapability {
		status(opts, "Trying direct UDP NAT hole punching...")
		directPeer, registration, err = negotiatePunch(ctx, ctrl, keys, udp, relayUDPAddr, true)
		if err != nil {
			return err
		}
		if directPeer == nil {
			status(opts, "NAT hole punching failed; trying UDP through the configured relay...")
		}
	}

	type ctrlSignal struct {
		kind byte
		err  error
	}
	sigCh := make(chan ctrlSignal, 1)
	go func() {
		kind, body, e := ctrl.receive(20 * time.Second)
		if e == nil && kind == controlReady && len(body) != 0 {
			e = errPacket
		}
		sigCh <- ctrlSignal{kind: kind, err: e}
	}()

	useTCP := false
	if udp != nil && directPeer == nil {
		// Register host endpoint with UDP relay and echo viewer's PROBE.
		hostHello := make([]byte, 64)
		copy(hostHello, offer[4:])
		helloPkt, _ := keys.udpSend.seal(kindProbe, hostHello)
		var replyPkt []byte
		probeStop := make(chan struct{})
		probeDone := make(chan struct{})
		go func() {
			defer close(probeDone)
			buf := make([]byte, maxDatagram+1)
			tick := time.NewTicker(150 * time.Millisecond)
			defer tick.Stop()
			if len(helloPkt) > 0 {
				_ = sendUDP(udp, relayUDPAddr, helloPkt)
			}
			for {
				select {
				case <-probeStop:
					return
				case <-tick.C:
					if len(replyPkt) > 0 {
						_ = sendUDP(udp, relayUDPAddr, replyPkt)
					} else if len(helloPkt) > 0 {
						_ = sendUDP(udp, relayUDPAddr, helloPkt)
					}
				default:
				}
				_ = udp.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
				n, from, e := udp.ReadFromUDP(buf)
				if e != nil {
					if ne, ok := e.(net.Error); ok && ne.Timeout() {
						continue
					}
					return
				}
				if !sameAddress(from, relayUDPAddr) {
					continue
				}
				kind, _, body, e := keys.udpReceive.open(buf[:n])
				if e == nil && kind == kindProbe && len(body) == 64 && bytes.Equal(body[:32], offer[4:]) {
					if len(replyPkt) == 0 {
						replyPkt, _ = keys.udpSend.seal(kindProbeReply, body)
					}
					if len(replyPkt) > 0 {
						_ = sendUDP(udp, relayUDPAddr, replyPkt)
					}
				}
			}
		}()

		sig := <-sigCh
		close(probeStop)
		<-probeDone
		if sig.err != nil {
			return sig.err
		}
		switch sig.kind {
		case controlReady:
			useTCP = false
		case controlFallbackTCP:
			useTCP = true
		default:
			return errors.New("unexpected stream control message during relay setup")
		}
	} else {
		sig := <-sigCh
		if sig.err != nil {
			return sig.err
		}
		switch {
		case sig.kind == controlFallbackTCP:
			useTCP = true
		case sig.kind == controlReady && directPeer != nil:
		default:
			return errors.New("unexpected stream control message during UDP setup")
		}
	}

	if useTCP {
		if udp != nil {
			_ = udp.Close()
		}
		status(opts, fmt.Sprintf("UDP relay unavailable; using TCP relay (%s) until session ends...", addr))
		if err = ctrl.send(controlFallbackTCPAck, []byte{1}); err != nil {
			return err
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
		status(opts, fmt.Sprintf("Streaming via TCP relay (%s): H.264 / MPEG-TS; Ctrl+C stops", addr))

		return runActive(ctx, ctrl, closerFunc(func() error { mediaComm.Close(); return nil }), nil, func(runCtx context.Context) error {
			limiter := rate.NewLimiter(mediaRate(opts), 32*maxDatagram)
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

	// UDP relay succeeded! Confirm capture and stream via UDP relay with live TCP relay fallback.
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
	mediaAddr := relayUDPAddr
	if directPeer != nil {
		mediaAddr = directPeer
		status(opts, "Streaming via direct UDP (NAT hole punching): H.264 / MPEG-TS; Ctrl+C stops")
	} else {
		status(opts, fmt.Sprintf("Streaming via UDP relay (%s): H.264 / MPEG-TS; Ctrl+C stops", addr))
	}

	sink := &activeMediaSink{cipher: keys.udpSend, udp: udp, remote: mediaAddr}
	defer sink.Close()

	// Answer mid-session UDP retry probes via UDP relay while UDP is active.
	probeStop := make(chan struct{})
	probeDone := make(chan struct{})
	var onDirect atomic.Bool
	onDirect.Store(directPeer != nil)
	go func() {
		defer close(probeDone)
		pbuf := make([]byte, maxDatagram+1)
		nextRegistration := time.Now().Add(punchKeepalive)
		for {
			select {
			case <-probeStop:
				return
			default:
			}
			if onDirect.Load() && !time.Now().Before(nextRegistration) {
				_, _ = udp.WriteToUDP(registration, relayUDPAddr)
				nextRegistration = time.Now().Add(punchKeepalive)
			}
			_ = udp.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
			n, from, e := udp.ReadFromUDP(pbuf)
			if e != nil {
				if ne, ok := e.(net.Error); ok && ne.Timeout() {
					continue
				}
				return
			}
			if !sink.acceptsUDP(from) {
				continue
			}
			kind, _, body, e := keys.udpReceive.open(pbuf[:n])
			if e == nil && kind == kindProbe && len(body) == 64 {
				_ = sink.sendProbeReply(body)
			}
		}
	}()
	defer func() { close(probeStop); _ = sink.Close(); <-probeDone }()

	var switched atomic.Bool
	onFallback := func(kind byte, body []byte) error {
		if len(body) != 0 {
			return errPacket
		}
		if kind == controlFallbackUDPRelay {
			if !onDirect.Swap(false) {
				return errPacket
			}
			sink.useUDPRelay(relayUDPAddr)
			status(opts, fmt.Sprintf("Direct UDP interrupted; switching to UDP relay (%s)...", addr))
			return nil
		}
		if kind != controlFallbackTCP || onDirect.Load() {
			return errors.New("unexpected fallback control message")
		}
		if switched.Swap(true) {
			return nil
		}
		status(opts, fmt.Sprintf("UDP relay interrupted; switching to TCP relay (%s) until session ends...", addr))
		if e := ctrl.send(controlFallbackTCPAck, []byte{1}); e != nil {
			return e
		}
		tcpMedia, e := dialRelayRoom(ctx, addr, opts.Relay.password(), mediaRelayRoom(components.RoomName), 15*time.Second)
		if e != nil {
			return fmt.Errorf("TCP relay fallback failed: %w", e)
		}
		sink.switchToTCP(tcpMedia)
		status(opts, fmt.Sprintf("Switched to TCP relay (%s); keeping TCP until session ends.", addr))
		return nil
	}

	return runActive(ctx, ctrl, sink, onFallback, func(runCtx context.Context) error {
		limiter := rate.NewLimiter(mediaRate(opts), 32*maxDatagram)
		return publish(runCtx, func(body []byte) error {
			if !validTS(body) {
				return errors.New("invalid MPEG-TS datagram from capture")
			}
			return sink.sendMedia(body, limiter, runCtx)
		})
	}, nil)
}

// JoinRelay connects to a stream hosted via a single Croc relay.
// It tries direct UDP, then UDP through the relay, then TCP on the same relay.
func JoinRelay(ctx context.Context, code string, opts Options, play Player) error {
	if play == nil {
		return errors.New("player is required")
	}
	components, err := relayStreamComponents(code, opts.RelaySlot)
	if err != nil {
		return err
	}
	addr, err := ResolveRelayAddress(code, opts.Relay)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Hour)
	defer cancel()

	status(opts, fmt.Sprintf("Connecting to relay %s...", addr))
	ctrlComm, err := dialRelayRoom(ctx, addr, opts.Relay.password(), components.RoomName, 30*time.Second)
	if err != nil {
		return err
	}
	defer ctrlComm.Close()
	stopCtrl := context.AfterFunc(ctx, func() { ctrlComm.Close() })
	defer stopCtrl()

	c, keys, err := handshakeWithRoom(ctx, ctrlComm, components, false, 0)
	if err != nil {
		return err
	}
	status(opts, "Authenticated via relay")
	ctrl := &controlChannel{c: c, sendCipher: keys.controlSend, receiveCipher: keys.controlReceive, disarmCancellation: stopCtrl, conversation: opts.Conversation}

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
	punch := !opts.Relay.SkipNATPunch && binary.BigEndian.Uint16(offer[2:4]) == relayPunchCapability
	if punch {
		binary.BigEndian.PutUint16(port, relayPunchCapability)
	}
	if err = ctrl.send(controlAccept, port); err != nil {
		return err
	}

	udp, relayUDPAddr := relayMediaUDP(addr)
	if udp != nil {
		defer udp.Close()
	}
	var directPeer *net.UDPAddr
	var registration []byte
	if punch {
		status(opts, "Trying direct UDP NAT hole punching...")
		directPeer, registration, err = negotiatePunch(ctx, ctrl, keys, udp, relayUDPAddr, false)
		if err != nil {
			return err
		}
		if directPeer == nil {
			status(opts, "NAT hole punching failed; trying UDP through the configured relay...")
		}
	}
	udpVerified := directPeer != nil
	buf := make([]byte, maxDatagram+1)
	if udp != nil && !udpVerified {
		challenge := make([]byte, 64)
		copy(challenge, offer[4:])
		if _, e := rand.Read(challenge[32:]); e == nil {
			if probe, e := keys.udpSend.seal(kindProbe, challenge); e == nil {
				deadline := time.Now().Add(opts.Relay.udpStartup())
				for time.Now().Before(deadline) && ctx.Err() == nil {
					_ = sendUDP(udp, relayUDPAddr, probe)
					_ = udp.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
					n, from, re := udp.ReadFromUDP(buf)
					if re != nil {
						if ne, ok := re.(net.Error); ok && ne.Timeout() {
							continue
						}
						break
					}
					if !sameAddress(from, relayUDPAddr) {
						continue
					}
					kind, _, body, oe := keys.udpReceive.open(buf[:n])
					if oe == nil && kind == kindProbeReply && bytes.Equal(body, challenge) {
						udpVerified = true
						break
					}
				}
			}
		}
		if !udpVerified {
			_ = udp.Close()
			udp = nil
		}
	}

	if !udpVerified {
		status(opts, fmt.Sprintf("UDP relay unavailable; switching to TCP relay (%s) until session ends...", addr))
		if err = ctrl.send(controlFallbackTCP, nil); err != nil {
			return err
		}
		ack, err := ctrl.expect(controlFallbackTCPAck, 10*time.Second)
		if err != nil || len(ack) != 1 || ack[0] != 1 {
			return errors.New("TCP relay fallback rejected by host")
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

	// UDP relay verified! Start player and stream over UDP relay with live UDP retry -> TCP relay fallback.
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
			_ = udp.Close()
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
	mediaAddr := relayUDPAddr
	if directPeer != nil {
		mediaAddr = directPeer
		status(opts, "Receiving stream via direct UDP (NAT hole punching); close the player or press Ctrl+C to stop")
	} else {
		status(opts, fmt.Sprintf("Receiving stream via UDP relay (%s); close the player or press Ctrl+C to stop", addr))
	}

	var received atomic.Uint64
	fallbackAck := make(chan bool, 1)
	var fallbackTCPMu sync.Mutex
	var fallbackTCP *comm.Comm
	closeMedia := closerFunc(func() error {
		_ = udp.Close()
		fallbackTCPMu.Lock()
		fc := fallbackTCP
		fallbackTCP = nil
		fallbackTCPMu.Unlock()
		if fc != nil {
			fc.Close()
		}
		return nil
	})
	onFallback := func(kind byte, body []byte) error {
		if kind != controlFallbackTCPAck || len(body) != 1 {
			return errPacket
		}
		select {
		case fallbackAck <- body[0] == 1:
		default:
		}
		return nil
	}

	err = runActive(ctx, ctrl, closeMedia, onFallback, func(runCtx context.Context) error {
		reorder := newReorderBufferWithTimeout(keys.udpReceive.high+1, 50*time.Millisecond)
		lastMedia := time.Now()
		udpIdle := opts.Relay.udpIdle()
		udpRetry := opts.Relay.udpRetry()
		retrying := false
		var retryStart, lastProbe time.Time
		var retryChallenge, retryProbe []byte
		onDirect := directPeer != nil
		nextRegistration := time.Now().Add(punchKeepalive)

		forward := func(batch [][]byte) {
			for _, b := range batch {
				enqueueDropOldest(packets, b)
			}
		}
		tryFallbackTCP := func() error {
			status(opts, fmt.Sprintf("UDP relay recovery failed; switching to TCP relay (%s) and keeping TCP until session ends...", addr))
			if e := ctrl.send(controlFallbackTCP, nil); e != nil {
				return fmt.Errorf("UDP relay lost and TCP fallback signaling failed: %w", e)
			}
			select {
			case ok := <-fallbackAck:
				if !ok {
					return errors.New("UDP relay lost and host rejected TCP relay fallback")
				}
			case <-time.After(10 * time.Second):
				return errors.New("UDP relay lost and TCP relay fallback timed out")
			case <-runCtx.Done():
				return runCtx.Err()
			}
			tcpMedia, e := dialRelayRoom(runCtx, addr, opts.Relay.password(), mediaRelayRoom(components.RoomName), 15*time.Second)
			if e != nil {
				return fmt.Errorf("UDP relay lost and TCP relay connection failed: %w", e)
			}
			fallbackTCPMu.Lock()
			fallbackTCP = tcpMedia
			fallbackTCPMu.Unlock()
			_ = udp.Close()
			reorder.maxWait = 60 * time.Millisecond
			status(opts, fmt.Sprintf("Connected via TCP relay (%s); continuing stream on TCP until session ends.", addr))
			return receiveTCPMediaLoop(runCtx, tcpMedia, keys.udpReceive, reorder, packets, playerDone, &playerErr, &received)
		}

		for runCtx.Err() == nil {
			now := time.Now()
			forward(reorder.flush(now))
			if onDirect && !now.Before(nextRegistration) {
				_, _ = udp.WriteToUDP(registration, relayUDPAddr)
				// Some NATs only refresh the peer mapping on outbound UDP.
				// A fresh encrypted probe keeps the viewing side's mapping alive.
				if keepalive, e := keys.udpSend.seal(kindProbe, make([]byte, 64)); e == nil {
					_ = sendUDP(udp, mediaAddr, keepalive)
				}
				nextRegistration = now.Add(punchKeepalive)
			}
			if now.Sub(lastMedia) >= udpIdle {
				if !retrying {
					retrying = true
					retryStart = now
					if onDirect {
						status(opts, "Direct UDP interrupted; retrying UDP connection...")
					} else {
						status(opts, "UDP relay interrupted; retrying UDP connection...")
					}
					retryChallenge = make([]byte, 64)
					if _, e := rand.Read(retryChallenge); e == nil {
						retryProbe, _ = keys.udpSend.seal(kindProbe, retryChallenge)
					}
					lastProbe = time.Time{}
				}
				if len(retryProbe) > 0 && (lastProbe.IsZero() || now.Sub(lastProbe) >= 250*time.Millisecond) {
					_ = sendUDP(udp, mediaAddr, retryProbe)
					lastProbe = now
				}
				if now.Sub(retryStart) >= udpRetry {
					if onDirect {
						if e := ctrl.send(controlFallbackUDPRelay, nil); e != nil {
							return e
						}
						onDirect = false
						mediaAddr = relayUDPAddr
						status(opts, fmt.Sprintf("Direct UDP recovery failed; trying UDP relay (%s)...", addr))
						retryStart = now
						lastProbe = time.Time{}
						continue
					}
					return tryFallbackTCP()
				}
			}
			select {
			case <-playerDone:
				return playerErr
			default:
			}
			_ = udp.SetReadDeadline(time.Now().Add(10 * time.Millisecond))
			n, from, e := udp.ReadFromUDP(buf)
			if ne, ok := e.(net.Error); ok && ne.Timeout() {
				forward(reorder.flush(time.Now()))
				continue
			}
			if e != nil {
				if runCtx.Err() != nil {
					return runCtx.Err()
				}
				if onDirect {
					if sendErr := ctrl.send(controlFallbackUDPRelay, nil); sendErr != nil {
						return sendErr
					}
					onDirect = false
				}
				return tryFallbackTCP()
			}
			if !sameAddress(from, mediaAddr) {
				continue
			}
			kind, seq, body, e := keys.udpReceive.open(buf[:n])
			if e != nil {
				continue
			}
			if kind == kindProbeReply && retrying && bytes.Equal(body, retryChallenge) {
				status(opts, "UDP relay probe replied; waiting for media frames...")
				continue
			}
			if kind != kindMedia || !validTS(body) {
				continue
			}
			if retrying {
				retrying = false
				if onDirect {
					status(opts, "Direct UDP connection restored.")
				} else {
					status(opts, "UDP relay connection restored.")
				}
			}
			lastMedia = time.Now()
			received.Add(1)
			forward(reorder.push(seq, body, lastMedia))
		}
		return runCtx.Err()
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
