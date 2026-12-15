package stream

import (
	"context"
	"encoding/binary"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/schollz/croc/v11/src/chat"
)

func awaitStreamEvent(t *testing.T, s *Conversation, kind chat.EventType, text string) chat.Event {
	t.Helper()
	timer := time.NewTimer(8 * time.Second)
	defer timer.Stop()
	for {
		select {
		case e, ok := <-s.Events():
			if !ok {
				t.Fatal("stream closed before expected event", kind)
			}
			if e.Type == chat.Closed {
				t.Fatal("stream ended", e.Err)
			}
			if e.Type == kind && (text == "" || e.Text == text) {
				return e
			}
		case <-timer.C:
			t.Fatal("missing stream event", kind)
		}
	}
}

func TestConversationChatWhileMediaContinues(t *testing.T) {
	for _, relay := range []bool{false, true} {
		name := "direct-udp"
		if relay {
			name = "tcp-relay"
		}
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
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
			a, b := NewConversation(ctx, nil), NewConversation(ctx, nil)
			defer func() { a.Close(); b.Close(); a.Wait(); b.Wait() }()
			var frames atomic.Uint64
			publish := func(ctx context.Context, emit func([]byte) error) error {
				ticker := time.NewTicker(5 * time.Millisecond)
				defer ticker.Stop()
				for {
					select {
					case <-ctx.Done():
						return ctx.Err()
					case <-ticker.C:
						if err := emit(sampleTSPacket(17)); err != nil {
							return err
						}
					}
				}
			}
			play := func(ctx context.Context, _ Profile, input <-chan []byte, ready func()) error {
				ready()
				for {
					select {
					case <-ctx.Done():
						return ctx.Err()
					case <-input:
						frames.Add(1)
					}
				}
			}
			a.Start(func(ctx context.Context) error {
				opts := Options{Profile: Profile{Video: true, Audio: true}, Relay: cfg, Conversation: a}
				if relay {
					return ServeRelay(ctx, host.Code, opts, publish)
				}
				return host.Serve(ctx, opts, publish)
			})
			b.Start(func(ctx context.Context) error {
				opts := Options{Relay: cfg, Conversation: b}
				if relay {
					return JoinRelay(ctx, host.Code, opts, play)
				}
				return Join(ctx, host.Address(), host.Code, opts, play)
			})
			awaitStreamEvent(t, a, chat.Connected, "")
			awaitStreamEvent(t, b, chat.Connected, "")
			before := frames.Load()
			for _, pair := range []struct {
				from, to *Conversation
				text     string
			}{{a, b, "Xin chào người xem 🎥"}, {b, a, "Mình vẫn thấy video và nhận chat 👋"}, {a, b, "Video tiếp tục trong lúc trò chuyện"}} {
				id, err := pair.from.SendText(pair.text)
				if err != nil {
					t.Fatal(err)
				}
				awaitStreamEvent(t, pair.to, chat.MessageReceived, pair.text)
				if ack := awaitStreamEvent(t, pair.from, chat.Acknowledged, ""); ack.ID != id {
					t.Fatal("wrong receipt")
				}
			}
			deadline := time.Now().Add(time.Second)
			for frames.Load() < before+10 && time.Now().Before(deadline) {
				time.Sleep(5 * time.Millisecond)
			}
			if frames.Load() < before+10 {
				t.Fatal("media stopped during chat")
			}
			a.Close()
			if err := a.Wait(); err != nil {
				t.Fatal(err)
			}
			if err := b.Wait(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestConversationBoundsAndCancellation(t *testing.T) {
	s := NewConversation(context.Background(), nil)
	if _, err := s.SendText(strings.Repeat("a", MaxChatText+1)); err == nil {
		t.Fatal("oversized text accepted")
	}
	if _, err := s.SendText(string([]byte{255})); err == nil {
		t.Fatal("invalid UTF8 accepted")
	}
	for _, body := range [][]byte{nil, make([]byte, 8), append(make([]byte, 8), 255)} {
		if err := s.receive(nil, controlText, body); err == nil {
			t.Fatal("invalid incoming message accepted")
		}
	}
	ack := make([]byte, 8)
	binary.BigEndian.PutUint64(ack, 1)
	if err := s.receive(nil, controlTextAck, ack); err == nil {
		t.Fatal("unsent message acknowledged")
	}
	host, err := Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	s.Start(func(ctx context.Context) error {
		return host.Serve(ctx, Options{Profile: Profile{Video: true}, Conversation: s}, func(context.Context, func([]byte) error) error { t.Error("capture before auth"); return nil })
	})
	s.Close()
	select {
	case <-s.done:
	case <-time.After(time.Second):
		t.Fatal("waiting stream did not cancel")
	}
}
