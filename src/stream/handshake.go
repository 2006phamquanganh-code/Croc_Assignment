package stream

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"net"
	"time"

	"github.com/schollz/croc/v11/src/codephrase"
	"github.com/schollz/croc/v11/src/comm"
	"github.com/schollz/croc/v11/src/pakekey"
)

const (
	handshakeMarker  = "croc-stream-v1\x00"
	handshakeTimeout = 10 * time.Second
)

var errAuthentication = errors.New("stream authentication failed; check the invitation")

type channelKeys struct{ controlSend, controlReceive, udpSend, udpReceive *packetCipher }

// Handshake frames use a fixed binary schema; only PAKE values are variable.
// Client is PAKE role A (receiver), host is role B (sender), as in croc.
func handshake(ctx context.Context, conn net.Conn, invitation string, host bool) (*comm.Comm, channelKeys, error) {
	return handshakeWithComm(ctx, comm.New(conn), invitation, host)
}

func handshakeWithComm(ctx context.Context, c *comm.Comm, invitation string, host bool) (*comm.Comm, channelKeys, error) {
	components, err := codephrase.ParseStream(invitation)
	if err != nil {
		return nil, channelKeys{}, err
	}
	return handshakeWithRoom(ctx, c, components, host, 0)
}

func handshakeWithRoom(ctx context.Context, c *comm.Comm, components codephrase.StreamComponents, host bool, viewerWait time.Duration) (*comm.Comm, channelKeys, error) {
	var out channelKeys
	var err error
	role := 0
	if host {
		role = 1
	}
	peer, err := pakekey.Init([]byte(components.PAKEPassphrase), role, "p256", pakekey.PurposeStreamV1, components.RoomName)
	if err != nil {
		return nil, out, err
	}
	conn := c.Connection()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	deadlineAfter := func(timeout time.Duration) time.Time {
		deadline := time.Now().Add(timeout)
		if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
			return d
		}
		return deadline
	}
	deadline := deadlineAfter(handshakeTimeout)
	send := func(b []byte) error { return c.Send(append([]byte(handshakeMarker), b...)) }
	recv := func(deadline time.Time) ([]byte, error) {
		for {
			b, e := c.ReceiveWithDeadlineLimit(deadline, 8192)
			if e != nil {
				return nil, e
			}
			// Croc TCP relays may emit 1-byte keepalive frames while waiting for peer admission.
			if bytes.Equal(b, []byte{1}) {
				continue
			}
			if !bytes.HasPrefix(b, []byte(handshakeMarker)) {
				return nil, errAuthentication
			}
			return b[len(handshakeMarker):], nil
		}
	}
	var x, y, salt []byte
	if host {
		firstDeadline := deadline
		if viewerWait > 0 {
			firstDeadline = deadlineAfter(viewerWait)
		}
		x, err = recv(firstDeadline)
		if err != nil {
			return nil, out, err
		}
		if viewerWait > 0 {
			deadline = deadlineAfter(handshakeTimeout)
		}
	}
	if err := conn.SetWriteDeadline(deadline); err != nil {
		return nil, out, err
	}
	if host {
		if len(x) == 0 || len(x) > 4096 || peer.Update(x) != nil {
			return nil, out, errAuthentication
		}
		y = append([]byte(nil), peer.Bytes()...)
		salt = make([]byte, pakekey.SaltSize)
		if _, err = rand.Read(salt); err != nil {
			return nil, out, err
		}
		if err = send(append(append([]byte(nil), salt...), y...)); err != nil {
			return nil, out, err
		}
	} else {
		x = append([]byte(nil), peer.Bytes()...)
		if err = send(x); err != nil {
			return nil, out, err
		}
		response, e := recv(deadline)
		if e != nil {
			return nil, out, e
		}
		if len(response) <= pakekey.SaltSize || len(response) > pakekey.SaltSize+4096 {
			return nil, out, errAuthentication
		}
		salt, y = response[:pakekey.SaltSize], response[pakekey.SaltSize:]
		if peer.Update(y) != nil {
			return nil, out, errAuthentication
		}
	}
	shared, err := peer.SessionKey()
	if err != nil {
		return nil, out, errAuthentication
	}
	defer clear(shared)
	keys, err := pakekey.Derive(shared, pakekey.Context{Purpose: pakekey.PurposeStreamV1, Room: components.RoomName, Curve: "p256", Initiator: x, Responder: y, Salt: salt})
	if err != nil {
		return nil, out, errAuthentication
	}
	defer clear(keys.EncryptionKey)
	defer clear(keys.ConfirmationA)
	defer clear(keys.ConfirmationB)
	if !host {
		if err = send(keys.ConfirmationA); err != nil {
			return nil, out, err
		}
	}
	confirmation, err := recv(deadline)
	if err != nil {
		return nil, out, err
	}
	expected := keys.ConfirmationB
	if host {
		expected = keys.ConfirmationA
	}
	if !pakekey.Confirm(expected, confirmation) {
		return nil, out, errAuthentication
	}
	if host {
		if err = send(keys.ConfirmationB); err != nil {
			return nil, out, err
		}
	}
	sendDirection, receiveDirection := "host-to-viewer", "viewer-to-host"
	if !host {
		sendDirection, receiveDirection = receiveDirection, sendDirection
	}
	for _, entry := range []struct {
		label string
		dst   **packetCipher
	}{
		{"control/" + sendDirection, &out.controlSend}, {"control/" + receiveDirection, &out.controlReceive},
		{"udp/" + sendDirection, &out.udpSend}, {"udp/" + receiveDirection, &out.udpReceive},
	} {
		*entry.dst, err = newPacketCipher(keys.EncryptionKey, salt, entry.label)
		if err != nil {
			return nil, out, err
		}
	}
	return c, out, nil
}
