package stream

import (
	"context"
	"net"
	"os"
	"testing"
	"time"
)

func TestLANDiscovery(t *testing.T) {
	if os.Getenv("CROC_STREAM_LAN_TEST") != "1" {
		t.Skip("set CROC_STREAM_LAN_TEST=1 for multicast on local interfaces")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	host, err := Listen("0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	done := make(chan error, 1)
	go func() { done <- Advertise(ctx, host.Address(), host.Room) }()
	found, err := Discover(ctx, 3*time.Second)
	cancel()
	select {
	case advErr := <-done:
		if advErr != nil && advErr != context.Canceled {
			t.Logf("Advertise returned: %v", advErr)
		}
	case <-time.After(time.Second):
		t.Fatal("advertisement did not stop")
	}
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(host.Address())
	for _, candidate := range found {
		ip, p, e := net.SplitHostPort(candidate.Address)
		if e == nil && candidate.Room == host.Room && p == port && !net.ParseIP(ip).IsUnspecified() {
			return
		}
	}
	t.Fatal("advertised stream was not discovered; check multicast routing/firewall", found)
}
