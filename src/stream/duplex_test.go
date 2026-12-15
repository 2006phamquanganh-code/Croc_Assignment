package stream

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/schollz/croc/v11/src/chat"
	"github.com/schollz/croc/v11/src/codephrase"
)

func TestDuplexMediaAndConcurrentChat(t *testing.T) {
	for _, relay := range []bool{false, true} {
		name := "lan-udp"
		if relay {
			name = "relay-tcp"
		}
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			host, err := Listen("127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer host.Close()
			cfg := RelayConfig{OnlyLocal: true}
			if relay {
				addr, pass := startTestRelay(t)
				cfg = RelayConfig{Address: addr, Password: pass, DisableLocal: true, UDPStartupWindow: 100 * time.Millisecond}
			}
			var framesAtA, framesAtB atomic.Uint64
			publish := func(marker byte) Publisher {
				return func(ctx context.Context, emit func([]byte) error) error {
					ticker := time.NewTicker(5 * time.Millisecond)
					defer ticker.Stop()
					for {
						select {
						case <-ctx.Done():
							return ctx.Err()
						case <-ticker.C:
							if err := emit(sampleTSPacket(marker)); err != nil {
								return err
							}
						}
					}
				}
			}
			play := func(marker byte, count *atomic.Uint64) Player {
				return func(ctx context.Context, p Profile, input <-chan []byte, ready func()) error {
					ready()
					for {
						select {
						case <-ctx.Done():
							return ctx.Err()
						case packet := <-input:
							if len(packet) != 188 || packet[1] != marker || !p.Video || !p.Audio {
								return errors.New("wrong peer media/profile")
							}
							count.Add(1)
						}
					}
				}
			}
			profile := Profile{Video: true, Audio: true}
			a, b := NewConversation(ctx, nil), NewConversation(ctx, nil)
			if err := a.EnableDuplex(Duplex{Host: true, Profile: profile, Publish: publish(1), Play: play(2, &framesAtA)}); err != nil {
				t.Fatal(err)
			}
			if err := b.EnableDuplex(Duplex{Profile: profile, Publish: publish(2), Play: play(1, &framesAtB)}); err != nil {
				t.Fatal(err)
			}
			a.Start(func(ctx context.Context) error {
				opts := Options{Profile: profile, Relay: cfg, Conversation: a}
				if relay {
					return ServeRelay(ctx, host.Code, opts, publish(1))
				}
				return host.Serve(ctx, opts, publish(1))
			})
			b.Start(func(ctx context.Context) error {
				opts := Options{Profile: profile, Relay: cfg, Conversation: b}
				if relay {
					return JoinRelay(ctx, host.Code, opts, play(1, &framesAtB))
				}
				return Join(ctx, host.Address(), host.Code, opts, play(1, &framesAtB))
			})
			defer func() { a.Close(); b.Close(); a.Wait(); b.Wait() }()
			awaitStreamEvent(t, a, chat.Connected, "")
			awaitStreamEvent(t, b, chat.Connected, "")
			beforeA, beforeB := framesAtA.Load(), framesAtB.Load()
			for _, pair := range []struct {
				from, to *Conversation
				text     string
			}{{a, b, "A nhìn/nghe B và chat 🎥"}, {b, a, "B nhìn/nghe A và trả lời 👋"}} {
				if _, err := pair.from.SendText(pair.text); err != nil {
					t.Fatal(err)
				}
				awaitStreamEvent(t, pair.to, chat.MessageReceived, pair.text)
				awaitStreamEvent(t, pair.from, chat.Acknowledged, "")
			}
			deadline := time.Now().Add(2 * time.Second)
			for (framesAtA.Load() < beforeA+10 || framesAtB.Load() < beforeB+10) && time.Now().Before(deadline) {
				time.Sleep(5 * time.Millisecond)
			}
			if framesAtA.Load() < beforeA+10 || framesAtB.Load() < beforeB+10 {
				t.Fatal("two-way media stalled during chat")
			}
			// Either endpoint may hang up, including the return-stream publisher.
			b.Close()
			if err := b.Wait(); err != nil {
				t.Fatal(err)
			}
			if err := a.Wait(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestReturnStreamOfferValidation(t *testing.T) {
	code, err := codephrase.GenerateStream()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		body         any
		relay, valid bool
	}{
		{returnStreamOffer{Code: code, Port: 1234}, false, true},
		{returnStreamOffer{Code: code}, true, true},
		{returnStreamOffer{Code: code}, false, false},
		{returnStreamOffer{Code: code, Port: 1234}, true, false},
		{returnStreamOffer{Code: "invalid", Port: 1234}, false, false},
		{map[string]any{"code": code, "port": 1234, "url": "http://other-host"}, false, false},
	} {
		body, _ := json.Marshal(tc.body)
		_, err := parseReturnOffer(body, tc.relay)
		if (err == nil) != tc.valid {
			t.Fatal("bad offer validation", tc.valid)
		}
	}
	s := NewConversation(context.Background(), nil)
	if err := s.EnableDuplex(Duplex{}); err == nil {
		t.Fatal("accepted missing media callbacks")
	}
	if err := s.receive(nil, controlReturnStream, []byte("{}")); err == nil {
		t.Fatal("one-way session accepted return stream")
	}
}
