package stream

import (
	"bytes"
	"context"
	"crypto/rand"
	"net"
	"time"

	"github.com/schollz/croc/v11/src/tcp"
)

const (
	relayPunchCapability = 1
	punchWindow          = 1500 * time.Millisecond
	punchKeepalive       = 15 * time.Second
)

// negotiatePunch keeps the relay as the authenticated signaling connection.
// Only the relay's observed peer endpoint is probed, and only authenticated
// UDP replies plus agreement over TCP allow media to leave the relay path.
func negotiatePunch(ctx context.Context, ctrl *controlChannel, keys channelKeys, udp *net.UDPConn, relay *net.UDPAddr, host bool) (*net.UDPAddr, []byte, error) {
	var peer *net.UDPAddr
	var request []byte
	if udp != nil {
		var token [16]byte
		if _, err := rand.Read(token[:]); err != nil {
			return nil, nil, err
		}
		request = tcp.NewUDPRendezvous(keys.udpSend.id, token)
		var err error
		peer, err = probeDirectUDP(ctx, keys, udp, relay, request)
		if err != nil {
			return nil, nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	result := byte(0)
	if peer != nil {
		result = 1
	}
	read := func() ([]byte, error) { return ctrl.expect(controlPunchResult, 5*time.Second) }
	var remote []byte
	var err error
	if host {
		err = ctrl.send(controlPunchResult, []byte{result})
		if err == nil {
			remote, err = read()
		}
	} else {
		remote, err = read()
		if err == nil {
			err = ctrl.send(controlPunchResult, []byte{result})
		}
	}
	if err != nil {
		return nil, nil, err
	}
	if len(remote) != 1 || remote[0] > 1 {
		return nil, nil, errPacket
	}
	if remote[0] == 0 || peer == nil {
		return nil, nil, nil
	}
	return peer, request, nil
}

func probeDirectUDP(ctx context.Context, keys channelKeys, udp *net.UDPConn, relay *net.UDPAddr, request []byte) (*net.UDPAddr, error) {
	challenge := make([]byte, 64)
	if _, err := rand.Read(challenge); err != nil {
		return nil, err
	}
	probe, err := keys.udpSend.seal(kindProbe, challenge)
	if err != nil {
		return nil, err
	}
	var peer *net.UDPAddr
	var reply []byte
	var verified bool
	buf := make([]byte, maxDatagram+1)
	var nextSend time.Time
	deadline := time.Now().Add(punchWindow)
	for time.Now().Before(deadline) && ctx.Err() == nil {
		now := time.Now()
		if !now.Before(nextSend) {
			if peer == nil {
				_, _ = udp.WriteToUDP(request, relay)
			} else {
				_, _ = udp.WriteToUDP(probe, peer)
				if reply != nil {
					_, _ = udp.WriteToUDP(reply, peer)
				}
			}
			nextSend = now.Add(100 * time.Millisecond)
		}
		_ = udp.SetReadDeadline(nextSend)
		n, from, err := udp.ReadFromUDP(buf)
		if err != nil {
			if timeout, ok := err.(net.Error); ok && timeout.Timeout() {
				continue
			}
			break
		}
		if sameAddress(from, relay) {
			if peer == nil {
				peer = tcp.ReadUDPRendezvous(buf[:n], request)
			}
			continue
		}
		if peer == nil || !sameAddress(from, peer) {
			continue
		}
		kind, _, body, err := keys.udpReceive.open(buf[:n])
		if err != nil {
			continue
		}
		switch {
		case kind == kindProbe && len(body) == len(challenge):
			reply, err = keys.udpSend.seal(kindProbeReply, body)
			if err != nil {
				return nil, err
			}
			_, _ = udp.WriteToUDP(reply, peer)
		case kind == kindProbeReply && bytes.Equal(body, challenge):
			verified = true
		}
	}
	if verified {
		return peer, nil
	}
	return nil, nil
}

func relayMediaUDP(addr string) (*net.UDPConn, *net.UDPAddr) {
	relay, err := net.ResolveUDPAddr("udp", addr)
	if err != nil {
		return nil, nil
	}
	udp, _ := net.ListenUDP("udp", nil)
	return udp, relay
}
