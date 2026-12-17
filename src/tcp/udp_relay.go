package tcp

import (
	"context"
	"net"
	"sync"
	"time"

	log "github.com/schollz/croc/v11/src/logger"
)

const (
	udpRelayMaxDatagram   = 1500
	udpRelayMinDatagram   = 42 // 26-byte stream header + 16-byte AES-GCM tag
	udpRelayMaxSessions   = 1024
	udpRelaySessionTTL    = 2 * time.Minute
	udpRelaySweepInterval = 30 * time.Second
)

type udpSessionKey [16]byte

type udpRelaySession struct {
	peerA    *net.UDPAddr
	peerB    *net.UDPAddr
	lastSeen time.Time
}

func sameUDPAddr(a, b *net.UDPAddr) bool {
	return a != nil && b != nil && a.Port == b.Port && a.IP.Equal(b.IP)
}

func cloneUDPAddr(a *net.UDPAddr) *net.UDPAddr {
	if a == nil {
		return nil
	}
	ip := make(net.IP, len(a.IP))
	copy(ip, a.IP)
	return &net.UDPAddr{IP: ip, Port: a.Port, Zone: a.Zone}
}

// RunUDPRelay starts a lightweight, opaque UDP datagram forwarder for croc
// stream sessions. It routes encrypted packets strictly by the 16-byte stream
// session ID (bytes 2..17) without decrypting or inspecting media payloads.
func RunUDPRelay(ctx context.Context, host, port string) error {
	addr, err := net.ResolveUDPAddr("udp", net.JoinHostPort(host, port))
	if err != nil {
		return err
	}
	conn, err := net.ListenUDP("udp", addr)
	if err != nil {
		return err
	}
	return ServeUDPRelay(ctx, conn)
}

// ServeUDPRelay serves UDP relay forwarding on an already-bound UDP socket
// until ctx is canceled or the socket closes.
func ServeUDPRelay(ctx context.Context, conn *net.UDPConn) error {
	ctx, cancel := context.WithCancel(ctx)
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	log.Infof("starting UDP stream relay on %s", conn.LocalAddr().String())

	var mu sync.Mutex
	sessions := make(map[udpSessionKey]*udpRelaySession)

	sweepDone := make(chan struct{})
	go func() {
		defer close(sweepDone)
		ticker := time.NewTicker(udpRelaySweepInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				mu.Lock()
				for k, s := range sessions {
					if now.Sub(s.lastSeen) > udpRelaySessionTTL {
						delete(sessions, k)
					}
				}
				mu.Unlock()
			}
		}
	}()
	defer func() {
		cancel()
		<-sweepDone
	}()

	buf := make([]byte, udpRelayMaxDatagram)
	for {
		n, from, err := conn.ReadFromUDP(buf)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		// Match croc stream v1 UDP packets: version=1, kind in {1=Media, 2=Probe, 3=ProbeReply}.
		rendezvous := isUDPRendezvous(buf[:n])
		if !rendezvous && (n < udpRelayMinDatagram || buf[0] != 1 || buf[1] < 1 || buf[1] > 3) {
			continue
		}
		var key udpSessionKey
		if rendezvous {
			copy(key[:], buf[5:21])
		} else {
			copy(key[:], buf[2:18])
		}

		now := time.Now()
		var target *net.UDPAddr

		mu.Lock()
		s, ok := sessions[key]
		if !ok {
			if len(sessions) >= udpRelayMaxSessions {
				// Evict oldest session to keep memory strictly bounded.
				var oldestKey udpSessionKey
				var oldestTime time.Time
				first := true
				for k, cand := range sessions {
					if first || cand.lastSeen.Before(oldestTime) {
						first = false
						oldestKey = k
						oldestTime = cand.lastSeen
					}
				}
				if !first {
					delete(sessions, oldestKey)
				}
			}
			sessions[key] = &udpRelaySession{
				peerA:    cloneUDPAddr(from),
				lastSeen: now,
			}
		} else {
			s.lastSeen = now
			switch {
			case sameUDPAddr(from, s.peerA):
				target = s.peerB
			case sameUDPAddr(from, s.peerB):
				target = s.peerA
			case s.peerB == nil:
				s.peerB = cloneUDPAddr(from)
				target = s.peerA
			default:
				// Ignore packets from unknown third-party addresses for an active pair.
				target = nil
			}
		}
		mu.Unlock()

		if target != nil && rendezvous {
			_, _ = conn.WriteToUDP(udpRendezvousReply(buf[:n], target), from)
		} else if target != nil {
			_, _ = conn.WriteToUDP(buf[:n], target)
		}
	}
}
