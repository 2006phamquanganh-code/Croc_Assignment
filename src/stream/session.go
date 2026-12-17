package stream

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/schollz/croc/v11/src/codephrase"
	"github.com/schollz/croc/v11/src/comm"
	"golang.org/x/time/rate"
)

// Profile negotiates tracks; H.264 carries resolution changes in-band.
// Optional AAC remains 48kHz mono/64 kbit/s, carried in MPEG-TS.
type Profile struct{ Video, Audio bool }

// Publisher must stop on ctx cancellation. emit accepts one MPEG-TS datagram.
type Publisher func(ctx context.Context, emit func([]byte) error) error

// Player calls ready after its local media input is ready, then consumes packets.
// It must stop on cancellation and report a player exit, including normal exit.
type Player func(ctx context.Context, profile Profile, packets <-chan []byte, ready func()) error

type Options struct {
	Profile      Profile
	Conversation *Conversation
	// MediaBytesPerSecond overrides the legacy 300 kB/s cap for HD encoders.
	MediaBytesPerSecond int
	// Confirm runs after authentication and before capture begins.
	Confirm func(context.Context, Profile) error
	Status  func(string)
	// Relay configures optional single-relay TCP fallback and relay-only mode.
	Relay RelayConfig
	// RelaySlot scopes a broadcast viewer's rendezvous and PAKE room. Zero
	// retains the standard one-to-one relay protocol.
	RelaySlot int
}

type Host struct {
	listener net.Listener
	Code     string
	Room     string
}

func Listen(address string) (*Host, error) {
	if address == "" {
		address = "0.0.0.0:0"
	}
	l, err := net.Listen("tcp4", address)
	if err != nil {
		return nil, err
	}
	code, err := codephrase.GenerateStream()
	if err != nil {
		l.Close()
		return nil, err
	}
	components, err := codephrase.ParseStream(code)
	if err != nil {
		l.Close()
		return nil, err
	}
	return &Host{listener: l, Code: code, Room: components.RoomName}, nil
}
func (h *Host) Address() string { return h.listener.Addr().String() }
func (h *Host) Close() error    { return h.listener.Close() }

func status(opts Options, s string) {
	if opts.Status != nil {
		opts.Status(s)
	}
}

func mediaRate(opts Options) rate.Limit {
	if opts.MediaBytesPerSecond > 0 {
		return rate.Limit(opts.MediaBytesPerSecond)
	}
	return 300000
}

// Serve consumes a single-use invitation. Failed PAKE attempts are bounded to
// eight per invitation; each handshake has a ten-second absolute deadline.
func (h *Host) Serve(ctx context.Context, opts Options, publish Publisher) error {
	if !opts.Profile.Video && !opts.Profile.Audio {
		return errors.New("select video or audio")
	}
	if publish == nil {
		return errors.New("publisher is required")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Hour)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { h.Close() })
	defer stop()
	defer h.Close()
	for attempt := 0; attempt < 8; attempt++ {
		conn, err := h.listener.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		c, keys, err := handshake(ctx, conn, h.Code, true)
		if err != nil {
			conn.Close()
			status(opts, "Authentication rejected; waiting for another attempt")
			continue
		}
		_ = h.Close()
		defer conn.Close()
		stopConn := context.AfterFunc(ctx, func() { conn.Close() })
		defer stopConn()
		status(opts, "Authenticated")
		ctrl := &controlChannel{c: c, sendCipher: keys.controlSend, receiveCipher: keys.controlReceive, disarmCancellation: stopConn, conversation: opts.Conversation, relayConfig: opts.Relay}
		return serveAuthenticated(ctx, conn, ctrl, keys, h.Code, h.Room, opts, publish)
	}
	return errors.New("too many authentication attempts; create a new invitation")
}

func Join(ctx context.Context, address, code string, opts Options, play Player) error {
	if play == nil {
		return errors.New("player is required")
	}
	components, err := codephrase.ParseStream(code)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Hour)
	defer cancel()
	conn, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp4", address)
	if err != nil {
		return err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	c, keys, err := handshake(ctx, conn, code, false)
	if err != nil {
		return err
	}
	status(opts, "Authenticated")
	ctrl := &controlChannel{c: c, sendCipher: keys.controlSend, receiveCipher: keys.controlReceive, disarmCancellation: stop, conversation: opts.Conversation, relayConfig: opts.Relay}
	return joinAuthenticated(ctx, conn, ctrl, keys, code, components.RoomName, opts, play)
}

func mediaSocket(conn net.Conn) (*net.UDPConn, error) {
	local := conn.LocalAddr().(*net.TCPAddr)
	return net.ListenUDP("udp4", &net.UDPAddr{IP: local.IP})
}
func remoteUDP(conn net.Conn, port uint16) *net.UDPAddr {
	return &net.UDPAddr{IP: conn.RemoteAddr().(*net.TCPAddr).IP, Port: int(port)}
}
func sameAddress(a, b *net.UDPAddr) bool { return a.Port == b.Port && a.IP.Equal(b.IP) }
func sendUDP(c *net.UDPConn, address *net.UDPAddr, packet []byte) error {
	if err := c.SetWriteDeadline(time.Now().Add(time.Second)); err != nil {
		return err
	}
	_, err := c.WriteToUDP(packet, address)
	return err
}

// activeMediaSink serializes packetCipher.seal and supports a one-way live
// switch from Direct UDP to a single TCP relay without restarting capture.
type activeMediaSink struct {
	mu      sync.Mutex
	cipher  *packetCipher
	udp     *net.UDPConn
	remote  *net.UDPAddr
	tcpComm *comm.Comm
	closed  bool
}

func (s *activeMediaSink) sendMedia(body []byte, limiter *rate.Limiter, ctx context.Context) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errors.New("media sink closed")
	}
	packet, err := s.cipher.seal(kindMedia, body)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	tcpConn := s.tcpComm
	udpConn := s.udp
	remote := s.remote
	s.mu.Unlock()

	if err = limiter.WaitN(ctx, len(packet)); err != nil {
		return err
	}
	if tcpConn != nil {
		if err = tcpConn.Connection().SetWriteDeadline(time.Now().Add(3 * time.Second)); err != nil {
			return err
		}
		return tcpConn.Send(packet)
	}
	if udpConn == nil {
		return errors.New("no active media transport")
	}
	// Transient UDP write failures are packet loss. Keep the control session
	// alive so the receiver can request a transport change if media stalls.
	if err = sendUDP(udpConn, remote, packet); err != nil {
		return ctx.Err()
	}
	return nil
}

func (s *activeMediaSink) sendProbeReply(challenge []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.tcpComm != nil || s.udp == nil {
		return nil
	}
	packet, err := s.cipher.seal(kindProbeReply, challenge)
	if err != nil {
		return err
	}
	return sendUDP(s.udp, s.remote, packet)
}

func (s *activeMediaSink) useUDPRelay(addr *net.UDPAddr) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.remote = addr
}

func (s *activeMediaSink) acceptsUDP(addr *net.UDPAddr) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.udp != nil && sameAddress(s.remote, addr)
}

func (s *activeMediaSink) switchToTCP(c *comm.Comm) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		c.Close()
		return
	}
	s.tcpComm = c
	if s.udp != nil {
		_ = s.udp.Close()
		s.udp = nil
	}
}

func (s *activeMediaSink) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	if s.udp != nil {
		_ = s.udp.Close()
		s.udp = nil
	}
	if s.tcpComm != nil {
		s.tcpComm.Close()
		s.tcpComm = nil
	}
	return nil
}

func serveAuthenticated(ctx context.Context, conn net.Conn, ctrl *controlChannel, keys channelKeys, code, room string, opts Options, publish Publisher) error {
	udp, err := mediaSocket(conn)
	if err != nil {
		return err
	}
	defer udp.Close()
	stop := context.AfterFunc(ctx, func() { udp.Close() })
	defer stop()
	offer := make([]byte, 36)
	if opts.Profile.Video {
		offer[0] = 1
	}
	if opts.Profile.Audio {
		offer[1] = 1
	}
	binary.BigEndian.PutUint16(offer[2:4], uint16(udp.LocalAddr().(*net.UDPAddr).Port))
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
	if len(accepted) != 2 || binary.BigEndian.Uint16(accepted) == 0 {
		return errors.New("invalid stream acceptance")
	}
	remote := remoteUDP(conn, binary.BigEndian.Uint16(accepted))
	// Authenticate the viewer's chosen UDP endpoint and echo both challenges.
	buf := make([]byte, maxDatagram+1)
	deadline := time.Now().Add(10 * time.Second)
	var reply []byte
	for time.Now().Before(deadline) {
		_ = udp.SetReadDeadline(deadline)
		n, from, e := udp.ReadFromUDP(buf)
		if e != nil {
			return fmt.Errorf("UDP path check: %w", e)
		}
		if !sameAddress(from, remote) {
			continue
		}
		kind, _, body, e := keys.udpReceive.open(buf[:n])
		if e != nil || kind != kindProbe || len(body) != 64 || !bytes.Equal(body[:32], offer[4:]) {
			continue
		}
		reply, err = keys.udpSend.seal(kindProbeReply, body)
		if err != nil {
			return err
		}
		break
	}
	if reply == nil {
		return errors.New("UDP path check timed out")
	}
	// Retransmit the SAME ciphertext until TCP acknowledges receipt. This
	// tolerates lost probes/replies without encrypting twice under one nonce.
	ready := make(chan error, 1)
	go func() {
		b, e := ctrl.expect(controlReady, 15*time.Second)
		if e == nil && len(b) != 0 {
			e = errPacket
		}
		ready <- e
	}()
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for {
		if err = sendUDP(udp, remote, reply); err != nil {
			conn.Close()
			<-ready
			return err
		}
		select {
		case err = <-ready:
			if err != nil {
				return err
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
			status(opts, "Streaming via Direct UDP: H.264 / MPEG-TS; Ctrl+C stops")
			sink := &activeMediaSink{cipher: keys.udpSend, udp: udp, remote: remote}
			defer sink.Close()

			// Answer mid-session UDP retry probes while UDP is still active.
			probeStop := make(chan struct{})
			probeDone := make(chan struct{})
			go func() {
				defer close(probeDone)
				pbuf := make([]byte, maxDatagram+1)
				for {
					select {
					case <-probeStop:
						return
					default:
					}
					_ = udp.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
					n, from, e := udp.ReadFromUDP(pbuf)
					if e != nil {
						if ne, ok := e.(net.Error); ok && ne.Timeout() {
							continue
						}
						return
					}
					if !sameAddress(from, remote) {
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
			onFallback := func(kind byte, _ []byte) error {
				if kind != controlFallbackTCP {
					return errors.New("unexpected fallback control message")
				}
				if switched.Swap(true) {
					return nil
				}
				if !opts.Relay.canFallback() {
					_ = ctrl.send(controlFallbackTCPAck, []byte{0})
					return errors.New("peer requested TCP relay fallback, but relay is disabled")
				}
				addr, e := ResolveRelayAddress(code, opts.Relay)
				if e != nil {
					_ = ctrl.send(controlFallbackTCPAck, []byte{0})
					return e
				}
				status(opts, fmt.Sprintf("UDP interrupted; switching to TCP relay (%s) until session ends...", addr))
				// Acknowledge first so both peers dial the relay media room concurrently.
				if e = ctrl.send(controlFallbackTCPAck, []byte{1}); e != nil {
					return e
				}
				tcpMedia, e := dialRelayRoom(ctx, addr, opts.Relay.password(), mediaRelayRoom(room), 15*time.Second)
				if e != nil {
					return fmt.Errorf("TCP relay fallback failed: %w", e)
				}
				sink.switchToTCP(tcpMedia)
				status(opts, fmt.Sprintf("Switched to TCP relay (%s); keeping TCP until session ends.", addr))
				return nil
			}

			return runActive(ctx, ctrl, sink, onFallback, func(runCtx context.Context) error {
				// 2.4 Mbit/s cap with a 32-datagram (~37 KB) burst so H.264 IDR
				// keyframes never stall the FFmpeg stdout pipe.
				limiter := rate.NewLimiter(mediaRate(opts), 32*maxDatagram)
				return publish(runCtx, func(body []byte) error {
					if !validTS(body) {
						return errors.New("invalid MPEG-TS datagram from capture")
					}
					return sink.sendMedia(body, limiter, runCtx)
				})
			}, nil)
		case <-ctx.Done():
			conn.Close()
			<-ready
			return ctx.Err()
		case <-tick.C:
		}
	}
}

func joinAuthenticated(ctx context.Context, conn net.Conn, ctrl *controlChannel, keys channelKeys, code, room string, opts Options, play Player) error {
	offer, err := ctrl.expect(controlOffer, 10*time.Second)
	if err != nil {
		return err
	}
	if len(offer) != 36 || offer[0] > 1 || offer[1] > 1 || (offer[0] == 0 && offer[1] == 0) || binary.BigEndian.Uint16(offer[2:4]) == 0 {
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
	udp, err := mediaSocket(conn)
	if err != nil {
		return err
	}
	defer udp.Close()
	stop := context.AfterFunc(ctx, func() { udp.Close() })
	defer stop()
	port := make([]byte, 2)
	binary.BigEndian.PutUint16(port, uint16(udp.LocalAddr().(*net.UDPAddr).Port))
	if err = ctrl.send(controlAccept, port); err != nil {
		return err
	}
	remote := remoteUDP(conn, binary.BigEndian.Uint16(offer[2:4]))
	challenge := make([]byte, 64)
	copy(challenge, offer[4:])
	if _, err = rand.Read(challenge[32:]); err != nil {
		return err
	}
	probe, err := keys.udpSend.seal(kindProbe, challenge)
	if err != nil {
		return err
	}
	buf := make([]byte, maxDatagram+1)
	deadline := time.Now().Add(10 * time.Second)
	verified := false
	for time.Now().Before(deadline) && ctx.Err() == nil {
		if err = sendUDP(udp, remote, probe); err != nil {
			return err
		}
		_ = udp.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
		n, from, e := udp.ReadFromUDP(buf)
		if ne, ok := e.(net.Error); ok && ne.Timeout() {
			continue
		}
		if e != nil {
			return e
		}
		if !sameAddress(from, remote) {
			continue
		}
		kind, _, body, e := keys.udpReceive.open(buf[:n])
		if e == nil && kind == kindProbeReply && bytes.Equal(body, challenge) {
			verified = true
			break
		}
	}
	if !verified {
		return errors.New("UDP path check failed; check the LAN firewall")
	}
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
			conn.Close()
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
	status(opts, "Receiving stream via Direct UDP; close the player or press Ctrl+C to stop")
	var received atomic.Uint64
	fallbackAck := make(chan bool, 1)
	var fallbackTCPMu sync.Mutex
	var fallbackTCP *comm.Comm
	closeMedia := closerFunc(func() error {
		_ = udp.Close()
		fallbackTCPMu.Lock()
		c := fallbackTCP
		fallbackTCP = nil
		fallbackTCPMu.Unlock()
		if c != nil {
			c.Close()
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
		reorder := newReorderBufferWithTimeout(keys.udpReceive.high+1, 30*time.Millisecond)
		lastMedia := time.Now()
		udpIdle := opts.Relay.udpIdle()
		udpRetry := opts.Relay.udpRetry()
		retrying := false
		var retryStart, lastProbe time.Time
		var retryChallenge, retryProbe []byte

		forward := func(batch [][]byte) {
			for _, b := range batch {
				enqueueDropOldest(packets, b)
			}
		}
		tryFallbackTCP := func() error {
			if !opts.Relay.canFallback() {
				return errors.New("UDP connection lost and no TCP relay fallback available")
			}
			addr, e := ResolveRelayAddress(code, opts.Relay)
			if e != nil {
				return fmt.Errorf("UDP connection lost; relay unavailable: %w", e)
			}
			status(opts, fmt.Sprintf("UDP recovery failed; switching to TCP relay (%s) and keeping TCP until session ends...", addr))
			if e = ctrl.send(controlFallbackTCP, nil); e != nil {
				return fmt.Errorf("UDP lost and TCP fallback signaling failed: %w", e)
			}
			select {
			case ok := <-fallbackAck:
				if !ok {
					return errors.New("UDP lost and sender rejected TCP relay fallback")
				}
			case <-time.After(10 * time.Second):
				return errors.New("UDP lost and TCP relay fallback timed out")
			case <-runCtx.Done():
				return runCtx.Err()
			}
			tcpMedia, e := dialRelayRoom(runCtx, addr, opts.Relay.password(), mediaRelayRoom(room), 15*time.Second)
			if e != nil {
				return fmt.Errorf("UDP lost and TCP relay connection failed: %w", e)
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
			if now.Sub(lastMedia) >= udpIdle {
				if !retrying {
					retrying = true
					retryStart = now
					status(opts, "UDP interrupted; retrying UDP connection...")
					retryChallenge = make([]byte, 64)
					if _, e := rand.Read(retryChallenge); e == nil {
						retryProbe, _ = keys.udpSend.seal(kindProbe, retryChallenge)
					}
					lastProbe = time.Time{}
				}
				if len(retryProbe) > 0 && (lastProbe.IsZero() || now.Sub(lastProbe) >= 250*time.Millisecond) {
					_ = sendUDP(udp, remote, retryProbe)
					lastProbe = now
				}
				if now.Sub(retryStart) >= udpRetry {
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
				return tryFallbackTCP()
			}
			if !sameAddress(from, remote) {
				continue
			}
			kind, seq, body, e := keys.udpReceive.open(buf[:n])
			if e != nil {
				continue
			}
			if kind == kindProbeReply && retrying && bytes.Equal(body, retryChallenge) {
				status(opts, "UDP probe replied; waiting for media frames...")
				continue
			}
			if kind != kindMedia || !validTS(body) {
				continue
			}
			if retrying {
				retrying = false
				status(opts, "UDP connection restored.")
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

func validTS(body []byte) bool {
	if len(body) == 0 || len(body) > MaxPayload || len(body)%188 != 0 {
		return false
	}
	for i := 0; i < len(body); i += 188 {
		if body[i] != 0x47 {
			return false
		}
	}
	return true
}

var errPeerStopped = errors.New("peer stopped streaming")

type closerFunc func() error

func (f closerFunc) Close() error { return f() }

// runActive owns shutdown. TCP reads, heartbeat writes, and media processing
// run concurrently; all workers are joined before returning.
func runActive(ctx context.Context, ctrl *controlChannel, mediaCloser io.Closer, onFallback func(kind byte, body []byte) error, media func(context.Context) error, received *atomic.Uint64) error {
	if ctrl.disarmCancellation != nil {
		ctrl.disarmCancellation()
	}
	runCtx, cancel := context.WithCancel(ctx)
	results := make(chan error, 4)
	controlDone := make(chan error, 1)
	var wg sync.WaitGroup
	start := func(fn func() error) { wg.Add(1); go func() { defer wg.Done(); results <- fn() }() }
	start(func() error { return media(runCtx) })
	if ctrl.conversation != nil {
		start(func() error { return ctrl.conversation.run(runCtx, ctrl) })
	}
	readControl := func() error {
		for {
			kind, body, e := ctrl.receive(30 * time.Second)
			if e != nil {
				return e
			}
			switch kind {
			case controlText, controlTextAck, controlReturnStream:
				if ctrl.conversation == nil {
					return errors.New("peer requires stream chat support")
				}
				if e = ctrl.conversation.receive(ctrl, kind, body); e != nil {
					return e
				}
			case controlStop:
				if len(body) != 0 {
					return errPacket
				}
				return errPeerStopped
			case controlPing:
				if len(body) != 0 {
					return errPacket
				}
				if e = ctrl.send(controlPong, nil); e != nil {
					return e
				}
			case controlPong:
				if len(body) != 0 {
					return errPacket
				}
			case controlStats:
				if len(body) != 8 {
					return errPacket
				}
			case controlFallbackTCP, controlFallbackTCPAck, controlFallbackUDPRelay:
				if onFallback == nil {
					return errors.New("unexpected fallback control message")
				}
				if e = onFallback(kind, body); e != nil {
					return e
				}
			default:
				return errors.New("unexpected control message while streaming")
			}
		}
	}
	start(func() error { err := readControl(); controlDone <- err; return err })
	start(func() error {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-runCtx.Done():
				return runCtx.Err()
			case <-ticker.C:
				if e := ctrl.send(controlPing, nil); e != nil {
					return e
				}
				if received != nil {
					var b [8]byte
					binary.BigEndian.PutUint64(b[:], received.Load())
					if e := ctrl.send(controlStats, b[:]); e != nil {
						return e
					}
				}
			}
		}
	})
	var err error
	select {
	case err = <-results:
	case <-ctx.Done():
		err = ctx.Err()
	}
	// Relay media and control use separate TCP connections. A media EOF may
	// arrive before the authenticated STOP already in flight on control.
	// Only a verified STOP turns that EOF into graceful closure.
	if errors.Is(err, io.EOF) {
		timer := time.NewTimer(300 * time.Millisecond)
		select {
		case controlErr := <-controlDone:
			if errors.Is(controlErr, errPeerStopped) {
				err = controlErr
			}
		case <-timer.C:
		case <-ctx.Done():
			err = ctx.Err()
		}
		timer.Stop()
	}
	_ = ctrl.send(controlStop, nil)
	cancel()
	if mediaCloser != nil {
		_ = mediaCloser.Close()
	}
	ctrl.c.Close()
	wg.Wait()
	if errors.Is(err, errPeerStopped) {
		return nil
	}
	return err
}
