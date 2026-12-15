// Package stream implements mquan's authenticated media transports, in-stream
// chat and paired streams for duplex calls. LAN uses direct TCP control and
// UDP media; explicit self-hosted relays support UDP media with TCP fallback.
package stream

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"

	"golang.org/x/crypto/hkdf"
)

const (
	wireVersion         = 1
	headerSize          = 26 // version, kind, 16-byte session ID, uint64 sequence
	MaxPayload          = 6 * 188
	maxDatagram         = headerSize + MaxPayload + 16
	maxPackets          = 1 << 24
	kindMedia      byte = 1
	kindProbe      byte = 2
	kindProbeReply byte = 3
	kindControl    byte = 4
)

var errPacket = errors.New("invalid stream packet")

// packetCipher is owned by one writer OR one reader, never concurrently shared.
// Separate HKDF labels give control/UDP and each direction distinct keys.
type packetCipher struct {
	aead cipher.AEAD
	id   [16]byte
	next uint64
	high uint64
	seen [256]uint64
}

func newPacketCipher(root, salt []byte, label string) (*packetCipher, error) {
	key := make([]byte, 32)
	defer clear(key)
	if _, err := io.ReadFull(hkdf.New(sha256.New, root, salt, []byte("croc/stream/v1/"+label)), key); err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	p := &packetCipher{aead: aead, next: 1}
	_, err = io.ReadFull(hkdf.New(sha256.New, root, salt, []byte("croc/stream/v1/session-id")), p.id[:])
	return p, err
}

func (p *packetCipher) seal(kind byte, payload []byte) ([]byte, error) {
	if len(payload) > MaxPayload || p.next > maxPackets || kind < kindMedia || kind > kindControl {
		return nil, errPacket
	}
	header := make([]byte, headerSize, headerSize+len(payload)+p.aead.Overhead())
	header[0], header[1] = wireVersion, kind
	copy(header[2:18], p.id[:])
	binary.BigEndian.PutUint64(header[18:], p.next)
	var nonce [12]byte // fixed prefix is safe: sequence is unique within this directional key
	binary.BigEndian.PutUint64(nonce[4:], p.next)
	p.next++
	return p.aead.Seal(header, nonce[:], payload, header), nil
}

func (p *packetCipher) open(packet []byte) (byte, uint64, []byte, error) {
	if len(packet) < headerSize+p.aead.Overhead() || len(packet) > maxDatagram || packet[0] != wireVersion || packet[1] < kindMedia || packet[1] > kindControl {
		return 0, 0, nil, errPacket
	}
	var id [16]byte
	copy(id[:], packet[2:18])
	seq := binary.BigEndian.Uint64(packet[18:26])
	if id != p.id || seq == 0 || seq > maxPackets || (p.high >= 256 && seq <= p.high-256) || p.seen[seq%256] == seq {
		return 0, 0, nil, errPacket
	}
	var nonce [12]byte
	binary.BigEndian.PutUint64(nonce[4:], seq)
	plain, err := p.aead.Open(nil, nonce[:], packet[headerSize:], packet[:headerSize])
	if err != nil {
		return 0, 0, nil, errPacket
	}
	// A forged high sequence MUST NOT advance the replay window.
	p.seen[seq%256] = seq
	if seq > p.high {
		p.high = seq
	}
	return packet[1], seq, plain, nil
}
