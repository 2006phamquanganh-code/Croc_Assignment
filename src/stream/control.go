package stream

import (
	"errors"
	"sync"
	"time"

	"github.com/schollz/croc/v11/src/comm"
)

const (
	controlOffer byte = iota + 1
	controlAccept
	controlReady
	controlStart
	controlPing
	controlPong
	controlStop
	controlStats
	controlFallbackTCP
	controlFallbackTCPAck
	controlText
	controlTextAck
	controlReturnStream
	controlPunchResult
	controlFallbackUDPRelay
)

type controlChannel struct {
	c                         *comm.Comm
	sendCipher, receiveCipher *packetCipher
	mu                        sync.Mutex
	readSequence              uint64
	conversation              *Conversation
	relayAddress              string
	relayConfig               RelayConfig
	// Active streaming owns graceful cancellation, sending STOP before TCP close.
	disarmCancellation func() bool
}

func (c *controlChannel) send(kind byte, body []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	packet, err := c.sendCipher.seal(kindControl, append([]byte{kind}, body...))
	if err != nil {
		return err
	}
	if err = c.c.Connection().SetWriteDeadline(time.Now().Add(3 * time.Second)); err != nil {
		return err
	}
	return c.c.Send(packet)
}

func (c *controlChannel) receive(timeout time.Duration) (byte, []byte, error) {
	packet, err := c.c.ReceiveWithDeadlineLimit(time.Now().Add(timeout), maxDatagram)
	if err != nil {
		return 0, nil, err
	}
	kind, seq, body, err := c.receiveCipher.open(packet)
	if err != nil || kind != kindControl || seq != c.readSequence+1 || len(body) == 0 || body[0] < controlOffer || body[0] > controlFallbackUDPRelay {
		return 0, nil, errors.New("invalid stream control message")
	}
	c.readSequence = seq
	return body[0], body[1:], nil
}

func (c *controlChannel) expect(want byte, timeout time.Duration) ([]byte, error) {
	kind, body, err := c.receive(timeout)
	if err != nil {
		return nil, err
	}
	if kind != want {
		return nil, errors.New("unexpected stream control message")
	}
	return body, nil
}
