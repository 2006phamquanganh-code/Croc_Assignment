package stream

import (
	"bytes"
	"context"
	"encoding/binary"
	"net"
	"testing"
	"time"

	"github.com/schollz/croc/v11/src/codephrase"
)

func testCipher(t *testing.T, label string) *packetCipher {
	t.Helper()
	p, e := newPacketCipher(bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32), label)
	if e != nil {
		t.Fatal(e)
	}
	return p
}

func TestPacketAuthenticationReplayAndReordering(t *testing.T) {
	send, recv := testCipher(t, "udp/host-to-viewer"), testCipher(t, "udp/host-to-viewer")
	var packets [][]byte
	for i := 0; i < 300; i++ {
		p, e := send.seal(kindMedia, []byte("private camera data"))
		if e != nil {
			t.Fatal(e)
		}
		packets = append(packets, p)
	}
	if bytes.Contains(packets[0], []byte("private camera data")) {
		t.Fatal("plaintext exposed")
	}
	for _, i := range []int{2, 0, 1} {
		kind, seq, body, e := recv.open(packets[i])
		if e != nil || kind != kindMedia || seq != uint64(i+1) || string(body) != "private camera data" {
			t.Fatalf("out-of-order %d: %v", i, e)
		}
	}
	if _, _, _, e := recv.open(packets[0]); e == nil {
		t.Fatal("accepted replay")
	}
	forged := append([]byte(nil), packets[3]...)
	binary.BigEndian.PutUint64(forged[18:], maxPackets)
	if _, _, _, e := recv.open(forged); e == nil {
		t.Fatal("accepted modified header")
	}
	if _, _, _, e := recv.open(packets[3]); e != nil {
		t.Fatal("forged high sequence advanced replay window", e)
	}
	if _, _, _, e := testCipher(t, "udp/viewer-to-host").open(packets[4]); e == nil {
		t.Fatal("accepted reflected packet")
	}
	if _, _, _, e := testCipher(t, "control/host-to-viewer").open(packets[4]); e == nil {
		t.Fatal("accepted UDP as control")
	}
	if _, _, _, e := recv.open(packets[299]); e != nil {
		t.Fatal(e)
	}
	if _, _, _, e := recv.open(packets[4]); e == nil {
		t.Fatal("accepted stale packet")
	}
}

func TestPacketLimits(t *testing.T) {
	p := testCipher(t, "udp/host-to-viewer")
	if _, e := p.seal(kindMedia, make([]byte, MaxPayload+1)); e == nil {
		t.Fatal("oversize accepted")
	}
	packet, e := p.seal(kindMedia, make([]byte, MaxPayload))
	if e != nil || len(packet) > 1200 {
		t.Fatal("MTU budget", len(packet), e)
	}
	p.next = maxPackets + 1
	if _, e = p.seal(kindMedia, nil); e == nil {
		t.Fatal("key use limit ignored")
	}
	for n := 0; n < len(packet); n++ {
		if _, _, _, e := testCipher(t, "udp/host-to-viewer").open(packet[:n]); e == nil {
			t.Fatal("truncated packet accepted", n)
		}
	}
}

func TestReorderGapExpiryAndBound(t *testing.T) {
	now := time.Now()
	r := newReorderBuffer(1)
	if got := r.push(2, []byte{2}, now); len(got) != 0 {
		t.Fatal("did not wait for gap")
	}
	got := r.push(1, []byte{1}, now.Add(time.Millisecond))
	if len(got) != 2 || got[0][0] != 1 || got[1][0] != 2 {
		t.Fatal(got)
	}
	r.push(4, []byte{4}, now)
	if got = r.flush(now.Add(61 * time.Millisecond)); len(got) != 1 || got[0][0] != 4 {
		t.Fatal("lost gap stalled stream", got)
	}
	if got = r.push(3, []byte{3}, now); len(got) != 0 {
		t.Fatal("late packet emitted")
	}
	for seq := uint64(6); seq < 1000; seq++ {
		r.push(seq, []byte{1}, now)
		if len(r.pending) > 128 {
			t.Fatal("unbounded reordering")
		}
	}
}

func TestHandshakeAgreementAndWrongInvitation(t *testing.T) {
	for _, wrong := range []bool{false, true} {
		t.Run(map[bool]string{false: "match", true: "wrong password"}[wrong], func(t *testing.T) {
			code, e := codephrase.GenerateStream()
			if e != nil {
				t.Fatal(e)
			}
			other := code
			if wrong {
				other, e = codephrase.GenerateStream()
				if e != nil {
					t.Fatal(e)
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			a, b := net.Pipe()
			defer a.Close()
			defer b.Close()
			type result struct {
				keys channelKeys
				err  error
			}
			results := make(chan result, 1)
			go func() {
				_, keys, e := handshake(ctx, a, code, true)
				if e != nil {
					a.Close()
				}
				results <- result{keys, e}
			}()
			_, keys, e := handshake(ctx, b, other, false)
			if e != nil {
				b.Close()
			}
			host := <-results
			if wrong {
				if e == nil || host.err == nil {
					t.Fatal("wrong invitation accepted")
				}
				return
			}
			if e != nil || host.err != nil {
				t.Fatal(e, host.err)
			}
			packet, e := host.keys.udpSend.seal(kindMedia, []byte("test"))
			if e != nil {
				t.Fatal(e)
			}
			_, _, body, e := keys.udpReceive.open(packet)
			if e != nil || string(body) != "test" {
				t.Fatal("key mismatch", e)
			}
		})
	}
}

func FuzzPacketOpen(f *testing.F) {
	f.Add([]byte{1, 1, 0})
	f.Add(make([]byte, maxDatagram))
	f.Fuzz(func(t *testing.T, b []byte) { p := testCipher(t, "udp/host-to-viewer"); _, _, _, _ = p.open(b) })
}
