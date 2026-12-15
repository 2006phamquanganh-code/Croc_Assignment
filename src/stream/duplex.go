package stream

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/schollz/croc/v11/src/codephrase"
)

// Duplex adds a return stream using the original mquan stream implementation.
// Its fresh invitation travels only inside the authenticated primary channel;
// users share exactly one invitation. Both streams have independent PAKE salts,
// keys, counters and media transports. Chat stays on the primary channel.
type Duplex struct {
	Host    bool
	Profile Profile
	Publish Publisher
	Play    Player
}

type returnStreamOffer struct {
	Code string `json:"code"`
	Port uint16 `json:"port"`
}

func (s *Conversation) EnableDuplex(d Duplex) error {
	if d.Publish == nil || d.Play == nil || (!d.Profile.Video && !d.Profile.Audio) {
		return errors.New("duplex requires local tracks, publisher and player")
	}
	// Configure before Start, never from a peer-controlled runtime command.
	s.duplex = &d
	return nil
}

func parseReturnOffer(body []byte, relay bool) (returnStreamOffer, error) {
	var offer returnStreamOffer
	if len(body) == 0 || len(body) > MaxPayload-1 {
		return offer, errPacket
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&offer); err != nil {
		return offer, errPacket
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return offer, errPacket
	}
	if _, err := codephrase.ParseStream(offer.Code); err != nil {
		return offer, errPacket
	}
	if (relay && offer.Port != 0) || (!relay && offer.Port == 0) {
		return offer, errPacket
	}
	return offer, nil
}

func (s *Conversation) runDuplex(ctx context.Context, ctrl *controlChannel, ready func()) error {
	d := s.duplex
	var once sync.Once
	opts := Options{Profile: d.Profile, MediaBytesPerSecond: 1250000, Relay: ctrl.relayConfig}
	opts.Status = func(text string) {
		if strings.HasPrefix(text, "Streaming via ") || strings.HasPrefix(text, "Receiving stream via ") {
			once.Do(ready)
		}
		s.Info("Chieu video con lai: " + text)
	}
	if ctrl.relayAddress != "" {
		// Use the primary relay, not a different public relay selected by the
		// internal return invitation. This also retains custom relay/password.
		opts.Relay.Address = ctrl.relayAddress
		opts.Relay.OnlyLocal = false
		opts.Relay.DisableLocal = true
	}
	if d.Host {
		timer := time.NewTimer(30 * time.Second)
		defer timer.Stop()
		var body []byte
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return errors.New("peer did not establish two-way video; both sides need this call build")
		case body = <-s.returnOffer:
		}
		offer, err := parseReturnOffer(body, ctrl.relayAddress != "")
		if err != nil {
			return err
		}
		if ctrl.relayAddress != "" {
			return JoinRelay(ctx, offer.Code, opts, d.Play)
		}
		// Only the authenticated primary peer's IPv4 can be contacted. The
		// peer cannot supply arbitrary URLs, hosts, paths or FFmpeg arguments.
		peer, ok := ctrl.c.Connection().RemoteAddr().(*net.TCPAddr)
		if !ok || peer.IP.To4() == nil {
			return errors.New("return stream requires an IPv4 peer")
		}
		return Join(ctx, net.JoinHostPort(peer.IP.String(), strconv.Itoa(int(offer.Port))), offer.Code, opts, d.Play)
	}
	if ctrl.relayAddress != "" {
		code, err := codephrase.GenerateStream()
		if err != nil {
			return err
		}
		body, err := json.Marshal(returnStreamOffer{Code: code})
		if err != nil {
			return err
		}
		if err = ctrl.send(controlReturnStream, body); err != nil {
			return err
		}
		return ServeRelay(ctx, code, opts, d.Publish)
	}
	local, ok := ctrl.c.Connection().LocalAddr().(*net.TCPAddr)
	if !ok || local.IP.To4() == nil {
		return errors.New("return stream requires an IPv4 local address")
	}
	host, err := Listen(net.JoinHostPort(local.IP.String(), "0"))
	if err != nil {
		return err
	}
	defer host.Close()
	_, portText, err := net.SplitHostPort(host.Address())
	if err != nil {
		return err
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil {
		return err
	}
	body, err := json.Marshal(returnStreamOffer{Code: host.Code, Port: uint16(port)})
	if err != nil {
		return err
	}
	if err = ctrl.send(controlReturnStream, body); err != nil {
		return err
	}
	if err = host.Serve(ctx, opts, d.Publish); err != nil {
		return fmt.Errorf("return stream: %w", err)
	}
	return nil
}
