package stream

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net"
	"sort"
	"strconv"
	"time"

	"golang.org/x/net/ipv4"
)

const DiscoveryPort = 10010
const discoveryGroup = "239.255.77.77"
const discoverySize = 56

// Candidate is unauthenticated discovery data. PAKE must succeed before use.
type Candidate struct{ Address, Room string }

func discoveryInterfaces() []net.Interface {
	all, _ := net.Interfaces()
	var result []net.Interface
	for _, i := range all {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagMulticast == 0 {
			continue
		}
		addrs, err := i.Addrs()
		if err != nil {
			continue
		}
		hasIPv4 := false
		for _, addr := range addrs {
			if ipNet, ok := addr.(*net.IPNet); ok && ipNet.IP.To4() != nil {
				hasIPv4 = true
				break
			}
		}
		if hasIPv4 {
			result = append(result, i)
		}
	}
	return result
}

// Advertise answers bounded LAN queries. No invitation/password is advertised.
// It returns when ctx is canceled or the socket fails.
func Advertise(ctx context.Context, address, room string) error {
	_, portText, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return fmt.Errorf("invalid stream listener port")
	}
	roomBytes, err := hex.DecodeString(room)
	if err != nil || len(roomBytes) != 32 {
		return fmt.Errorf("invalid stream room")
	}
	group := &net.UDPAddr{IP: net.ParseIP(discoveryGroup), Port: DiscoveryPort}
	// A socket bound only to the multicast address can miss IPv4 broadcast
	// on Linux. Listen on all IPv4 addresses, then join the multicast group.
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: DiscoveryPort})
	if err != nil {
		return err
	}
	defer conn.Close()
	pc := ipv4.NewPacketConn(conn)
	for _, i := range discoveryInterfaces() {
		_ = pc.JoinGroup(&i, group)
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	buf := make([]byte, discoverySize+1)
	// Global rate limit bounds amplification and work even with spoofed senders.
	var lastReply time.Time
	for {
		n, from, e := conn.ReadFromUDP(buf)
		if e != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return e
		}
		if n != discoverySize || !bytes.Equal(buf[:4], []byte{'C', 'S', 1, 0}) || from.IP.IsUnspecified() || from.IP.IsMulticast() || time.Since(lastReply) < 50*time.Millisecond {
			continue
		}
		lastReply = time.Now()
		reply := make([]byte, discoverySize)
		copy(reply, buf[:20])
		reply[3] = 1
		copy(reply[20:52], roomBytes)
		binary.BigEndian.PutUint16(reply[52:54], uint16(port))
		_ = conn.SetWriteDeadline(time.Now().Add(time.Second))
		_, _ = conn.WriteToUDP(reply, from)
	}
}

func subnetBroadcastAddrs(port int) []*net.UDPAddr {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []*net.UDPAddr
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip4 := ipNet.IP.To4()
			if ip4 == nil || len(ipNet.Mask) != 4 {
				continue
			}
			bcast := net.IPv4(
				ip4[0]|^ipNet.Mask[0],
				ip4[1]|^ipNet.Mask[1],
				ip4[2]|^ipNet.Mask[2],
				ip4[3]|^ipNet.Mask[3],
			)
			key := bcast.String()
			if !seen[key] {
				seen[key] = true
				out = append(out, &net.UDPAddr{IP: bcast, Port: port})
			}
		}
	}
	if !seen["255.255.255.255"] {
		out = append(out, &net.UDPAddr{IP: net.IPv4bcast, Port: port})
	}
	return out
}

// Discover performs a finite search, sending on every multicast-capable IPv4
// interface, subnet broadcast, and loopback. Responses remain untrusted until PAKE.
func Discover(ctx context.Context, duration time.Duration) ([]Candidate, error) {
	return DiscoverRoom(ctx, duration, "")
}

// DiscoverRoom waits for the requested invitation's room. An unrelated LAN
// advertisement must not prevent the client from trying the private relay.
func DiscoverRoom(ctx context.Context, duration time.Duration, room string) ([]Candidate, error) {
	ctx, cancel := context.WithTimeout(ctx, duration)
	defer cancel()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero})
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	pc := ipv4.NewPacketConn(conn)
	_ = pc.SetMulticastTTL(1)
	_ = pc.SetMulticastLoopback(true)
	query := make([]byte, discoverySize)
	copy(query, []byte{'C', 'S', 1, 0})
	if _, err = rand.Read(query[4:20]); err != nil {
		return nil, err
	}
	group := &net.UDPAddr{IP: net.ParseIP(discoveryGroup), Port: DiscoveryPort}
	loopback := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: DiscoveryPort}
	broadcasts := subnetBroadcastAddrs(DiscoveryPort)
	interfaces := discoveryInterfaces()
	found := map[string]Candidate{}
	buf := make([]byte, discoverySize+1)
	for first := true; ctx.Err() == nil; first = false {
		_, _ = conn.WriteToUDP(query, loopback)
		for _, bcast := range broadcasts {
			_, _ = conn.WriteToUDP(query, bcast)
		}
		wait := 250 * time.Millisecond
		if !first {
			wait = 400 * time.Millisecond
			for _, i := range interfaces {
				if pc.SetMulticastInterface(&i) == nil {
					_, _ = conn.WriteToUDP(query, group)
				}
			}
		}
		until := time.Now().Add(wait)
		_ = conn.SetReadDeadline(until)
		for {
			n, from, e := conn.ReadFromUDP(buf)
			if e != nil {
				if ne, ok := e.(net.Error); ok && ne.Timeout() {
					break
				}
				if ctx.Err() != nil {
					break
				}
				return nil, e
			}
			if n != discoverySize || !bytes.Equal(buf[:4], []byte{'C', 'S', 1, 1}) || !bytes.Equal(buf[4:20], query[4:20]) || buf[54] != 0 || buf[55] != 0 || from.IP.IsUnspecified() || from.IP.IsMulticast() {
				continue
			}
			port := binary.BigEndian.Uint16(buf[52:54])
			if port == 0 {
				continue
			}
			candidate := Candidate{Address: net.JoinHostPort(from.IP.String(), strconv.Itoa(int(port))), Room: hex.EncodeToString(buf[20:52])}
			if room != "" && candidate.Room != room {
				continue
			}
			if len(found) < 64 {
				found[candidate.Address+candidate.Room] = candidate
			}
		}
		if len(found) > 0 {
			break
		}
	}
	result := make([]Candidate, 0, len(found))
	for _, candidate := range found {
		result = append(result, candidate)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Address < result[j].Address })
	return result, nil
}
