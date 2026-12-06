package stream

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/schollz/croc/v11/src/codephrase"
	"golang.org/x/time/rate"
)

// Version one has a single media profile: H.264 640x480/25fps, 1 Mbit/s;
// optional AAC 48kHz mono/64 kbit/s, carried in MPEG-TS.
type Profile struct{ Video, Audio bool }

// Publisher must stop on ctx cancellation. emit accepts one MPEG-TS datagram.
type Publisher func(ctx context.Context, emit func([]byte) error) error

// Player calls ready after its local media input is ready, then consumes packets.
// It must stop on cancellation and report a player exit, including normal exit.
type Player func(ctx context.Context, profile Profile, packets <-chan []byte, ready func()) error

type Options struct {
	Profile Profile
	// Confirm runs after authentication and before capture begins.
	Confirm func(context.Context, Profile) error
	Status  func(string)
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
		ctrl := &controlChannel{c: c, sendCipher: keys.controlSend, receiveCipher: keys.controlReceive, disarmCancellation: stopConn}
		return serveAuthenticated(ctx, conn, ctrl, keys, opts, publish)
	}
	return errors.New("too many authentication attempts; create a new invitation")
}

func Join(ctx context.Context, address, code string, opts Options, play Player) error {
	if play == nil {
		return errors.New("player is required")
	}
	if _, err := codephrase.ParseStream(code); err != nil {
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
	ctrl := &controlChannel{c: c, sendCipher: keys.controlSend, receiveCipher: keys.controlReceive, disarmCancellation: stop}
	return joinAuthenticated(ctx, conn, ctrl, keys, opts, play)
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

func serveAuthenticated(ctx context.Context, conn net.Conn, ctrl *controlChannel, keys channelKeys, opts Options, publish Publisher) error {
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
			status(opts, "Streaming: fixed 640x480/25fps; Ctrl+C stops")
			return runActive(ctx, ctrl, udp, func(runCtx context.Context) error {
				// 1.5 Mbit/s cap with a small burst; source encoder is capped below this.
				limiter := rate.NewLimiter(187500, 4*maxDatagram)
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
					return sendUDP(udp, remote, packet)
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

func joinAuthenticated(ctx context.Context, conn net.Conn, ctrl *controlChannel, keys channelKeys, opts Options, play Player) error {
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
	packets := make(chan []byte, 32)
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
	status(opts, "Receiving stream; close the player or press Ctrl+C to stop")
	var received atomic.Uint64
	err = runActive(ctx, ctrl, udp, func(runCtx context.Context) error {
		reorder := newReorderBuffer(keys.udpReceive.high + 1)
		lastMedia := time.Now()
		forward := func(batch [][]byte) {
			for _, b := range batch {
				select {
				case packets <- b:
				default: /* bounded queue: discard instead of accumulating latency */
				}
			}
		}
		for runCtx.Err() == nil {
			forward(reorder.flush(time.Now()))
			if time.Since(lastMedia) > 10*time.Second {
				return errors.New("no media received for ten seconds")
			}
			select {
			case <-playerDone:
				return playerErr
			default:
			}
			_ = udp.SetReadDeadline(time.Now().Add(20 * time.Millisecond))
			n, from, e := udp.ReadFromUDP(buf)
			if ne, ok := e.(net.Error); ok && ne.Timeout() {
				forward(reorder.flush(time.Now()))
				if time.Since(lastMedia) > 10*time.Second {
					return errors.New("no media received for ten seconds")
				}
				continue
			}
			if e != nil {
				return e
			}
			if !sameAddress(from, remote) {
				continue
			}
			kind, seq, body, e := keys.udpReceive.open(buf[:n])
			if e != nil || kind != kindMedia || !validTS(body) {
				continue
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

// runActive owns shutdown. TCP reads, heartbeat writes, and media processing
// run concurrently; all workers are joined before returning.
func runActive(ctx context.Context, ctrl *controlChannel, udp *net.UDPConn, media func(context.Context) error, received *atomic.Uint64) error {
	if ctrl.disarmCancellation != nil {
		ctrl.disarmCancellation()
	}
	runCtx, cancel := context.WithCancel(ctx)
	results := make(chan error, 3)
	var wg sync.WaitGroup
	start := func(fn func() error) { wg.Add(1); go func() { defer wg.Done(); results <- fn() }() }
	start(func() error { return media(runCtx) })
	start(func() error {
		for {
			kind, body, e := ctrl.receive(30 * time.Second)
			if e != nil {
				return e
			}
			switch kind {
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
			default:
				return errors.New("unexpected control message while streaming")
			}
		}
	})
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
	_ = ctrl.send(controlStop, nil)
	cancel()
	udp.Close()
	ctrl.c.Close()
	wg.Wait()
	if errors.Is(err, errPeerStopped) {
		return nil
	}
	return err
}
