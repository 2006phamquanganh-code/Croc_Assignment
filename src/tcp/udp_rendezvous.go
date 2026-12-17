package tcp

import (
	"bytes"
	"encoding/binary"
	"net"
)

// Rendezvous replies are no larger than requests and go only to their source.
// They contain endpoints observed by this relay, never client-supplied targets.
const udpRendezvousSize = 55

// NewUDPRendezvous requests the other endpoint observed for this media session.
func NewUDPRendezvous(session, transaction [16]byte) []byte {
	packet := make([]byte, udpRendezvousSize)
	copy(packet, "CRN1")
	copy(packet[5:21], session[:])
	copy(packet[21:37], transaction[:])
	return packet
}

func isUDPRendezvous(packet []byte) bool {
	return len(packet) == udpRendezvousSize && string(packet[:4]) == "CRN1" && packet[4] == 0
}

func udpRendezvousReply(packet []byte, peer *net.UDPAddr) []byte {
	reply := append([]byte(nil), packet...)
	reply[4] = 1
	copy(reply[37:53], peer.IP.To16())
	binary.BigEndian.PutUint16(reply[53:55], uint16(peer.Port))
	return reply
}

// ReadUDPRendezvous checks the session and unpredictable transaction token.
// A candidate is only a hint until the peer proves possession of the media key.
func ReadUDPRendezvous(packet, request []byte) *net.UDPAddr {
	if len(packet) != udpRendezvousSize || !isUDPRendezvous(request) || packet[4] != 1 ||
		!bytes.Equal(packet[:4], request[:4]) || !bytes.Equal(packet[5:37], request[5:37]) {
		return nil
	}
	ip := append(net.IP(nil), packet[37:53]...)
	port := int(binary.BigEndian.Uint16(packet[53:55]))
	if port == 0 || (!ip.IsGlobalUnicast() && !ip.IsLoopback()) {
		return nil
	}
	return &net.UDPAddr{IP: ip, Port: port}
}
