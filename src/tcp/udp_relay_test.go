package tcp

import (
	"bytes"
	"context"
	"net"
	"testing"
	"time"
)

func makeStreamUDPPacket(sessionID byte, kind byte, payload string) []byte {
	// 26-byte header + 16-byte tag + payload (minimum 42 bytes)
	pkt := make([]byte, 42+len(payload))
	pkt[0] = 1
	pkt[1] = kind
	for i := 2; i < 18; i++ {
		pkt[i] = sessionID
	}
	copy(pkt[42:], payload)
	return pkt
}

func TestUDPRelayPairsAndForwardsOpaquePackets(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	relayConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	relayAddr := relayConn.LocalAddr().(*net.UDPAddr)

	done := make(chan error, 1)
	go func() { done <- ServeUDPRelay(ctx, relayConn) }()

	peerA, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer peerA.Close()

	peerB, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer peerB.Close()

	intruder, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer intruder.Close()

	// Peer A registers session 0xAA with a PROBE.
	probeA := makeStreamUDPPacket(0xAA, 2, "probe-from-A")
	if _, err = peerA.WriteToUDP(probeA, relayAddr); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)

	// Peer B joins session 0xAA and its packet is forwarded to Peer A.
	probeB := makeStreamUDPPacket(0xAA, 2, "probe-from-B")
	if _, err = peerB.WriteToUDP(probeB, relayAddr); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 1500)
	_ = peerA.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, _, err := peerA.ReadFromUDP(buf)
	if err != nil {
		t.Fatalf("peerA did not receive forwarded packet from peerB: %v", err)
	}
	if !bytes.Equal(buf[:n], probeB) {
		t.Fatalf("forwarded packet mismatch")
	}

	// Peer A replies with Media packet -> forwarded to Peer B.
	mediaA := makeStreamUDPPacket(0xAA, 1, "encrypted-media-frame")
	if _, err = peerA.WriteToUDP(mediaA, relayAddr); err != nil {
		t.Fatal(err)
	}
	_ = peerB.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, _, err = peerB.ReadFromUDP(buf)
	if err != nil {
		t.Fatalf("peerB did not receive media from peerA: %v", err)
	}
	if !bytes.Equal(buf[:n], mediaA) {
		t.Fatalf("media packet mismatch")
	}

	// Third party using same session ID must be ignored.
	spoof := makeStreamUDPPacket(0xAA, 1, "spoofed")
	_, _ = intruder.WriteToUDP(spoof, relayAddr)
	_ = peerA.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
	if _, _, err = peerA.ReadFromUDP(buf); err == nil {
		t.Fatal("third-party packet should not be forwarded to paired session")
	}

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("UDP relay did not stop on context cancel")
	}
}
