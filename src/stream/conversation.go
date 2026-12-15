package stream

import (
	"context"
	"encoding/binary"
	"errors"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/schollz/croc/v11/src/chat"
)

// Conversation multiplexes text over the existing authenticated stream control
// channel. Media keeps its original independent UDP/TCP transport and keys.
type Conversation struct {
	ctx            context.Context
	cancel         context.CancelFunc
	events         chan chat.Event
	done           chan struct{}
	out            chan streamText
	mu             sync.Mutex
	active         bool
	next, received uint64
	pending        map[uint64]time.Time
	err            error
	controls       interface{ Command(string) (string, bool) }
	duplex         *Duplex
	returnOffer    chan []byte
	returnReceived bool // Owned by the primary control reader.
}

type streamText struct {
	id   uint64
	text string
}

// Text must fit one bounded v1 control packet, including type and message ID.
const MaxChatText = MaxPayload - 9

func NewConversation(ctx context.Context, controls interface{ Command(string) (string, bool) }) *Conversation {
	ctx, cancel := context.WithCancel(ctx)
	return &Conversation{ctx: ctx, cancel: cancel, events: make(chan chat.Event, 128), done: make(chan struct{}), out: make(chan streamText, 32), pending: make(map[uint64]time.Time), controls: controls, returnOffer: make(chan []byte, 1)}
}

func (s *Conversation) Events() <-chan chat.Event { return s.events }
func (s *Conversation) Close()                    { s.cancel() }
func (s *Conversation) Wait() error               { <-s.done; return s.err }
func (s *Conversation) ExtraHelp() string {
	if s.controls == nil {
		return "Nguoi xem: chat trong luc video chay; /quit de ket thuc."
	}
	return "/quality 480p|720p|1080p  /status  /camera  /mic"
}
func (s *Conversation) HandleCommand(text string) (string, bool) {
	if s.controls == nil {
		return "", false
	}
	return s.controls.Command(text)
}

func (s *Conversation) emit(e chat.Event) error {
	select {
	case s.events <- e:
		return nil
	default:
		return chat.ErrOverloaded
	}
}

func (s *Conversation) Info(text string) { _ = s.emit(chat.Event{Type: chat.Info, Text: text}) }

// Start owns one complete stream lifecycle, including its media workers.
func (s *Conversation) Start(work func(context.Context) error) {
	go func() {
		err := work(s.ctx)
		s.mu.Lock()
		s.active = false
		if errors.Is(err, context.Canceled) && s.ctx.Err() != nil {
			err = nil
		}
		for id := range s.pending {
			_ = s.emit(chat.Event{Type: chat.Uncertain, ID: id})
		}
		clear(s.pending)
		s.mu.Unlock()
		s.err = err
		_ = s.emit(chat.Event{Type: chat.Closed, Err: err})
		close(s.events)
		close(s.done)
		s.cancel()
	}()
}

func (s *Conversation) SendText(text string) (uint64, error) {
	if len(text) == 0 || len(text) > MaxChatText || !utf8.ValidString(text) {
		return 0, errors.New("tin nhan can la UTF-8, tu 1 den 1119 byte")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.active || s.ctx.Err() != nil {
		return 0, chat.ErrNotConnected
	}
	if len(s.pending) >= 32 {
		return 0, chat.ErrQueueFull
	}
	id := s.next + 1
	select {
	case s.out <- streamText{id, text}:
		s.next = id
		s.pending[id] = time.Now().Add(30 * time.Second)
		return id, nil
	default:
		return 0, chat.ErrQueueFull
	}
}

func (s *Conversation) run(ctx context.Context, ctrl *controlChannel) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ready := make(chan struct{})
	var duplexDone chan error
	if s.duplex != nil {
		duplexDone = make(chan error, 1)
		go func() { duplexDone <- s.runDuplex(ctx, ctrl, func() { close(ready) }) }()
		defer func() { cancel(); <-duplexDone }()
	} else {
		close(ready)
	}
	defer func() { s.mu.Lock(); s.active = false; s.mu.Unlock() }()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case err := <-duplexDone:
			// Keep one result available for the deferred join.
			duplexDone <- err
			return err
		case <-ready:
			ready = nil
			s.mu.Lock()
			s.active = true
			s.mu.Unlock()
			if err := s.emit(chat.Event{Type: chat.Connected}); err != nil {
				return err
			}
		case <-ctx.Done():
			return ctx.Err()
		case message := <-s.out:
			body := make([]byte, 8+len(message.text))
			binary.BigEndian.PutUint64(body, message.id)
			copy(body[8:], message.text)
			if err := ctrl.send(controlText, body); err != nil {
				return err
			}
		case now := <-ticker.C:
			s.mu.Lock()
			var expired []uint64
			for id, deadline := range s.pending {
				if now.After(deadline) {
					expired = append(expired, id)
					delete(s.pending, id)
				}
			}
			s.mu.Unlock()
			for _, id := range expired {
				if err := s.emit(chat.Event{Type: chat.Uncertain, ID: id}); err != nil {
					return err
				}
			}
		}
	}
}

func (s *Conversation) receive(ctrl *controlChannel, kind byte, body []byte) error {
	if kind == controlReturnStream {
		if s.duplex == nil || !s.duplex.Host || s.returnReceived {
			return errPacket
		}
		if _, err := parseReturnOffer(body, ctrl.relayAddress != ""); err != nil {
			return err
		}
		s.returnReceived = true
		s.returnOffer <- append([]byte(nil), body...)
		return nil
	}
	if len(body) < 8 {
		return errPacket
	}
	id := binary.BigEndian.Uint64(body)
	if kind == controlText {
		if id != s.received+1 || len(body) < 9 || len(body) > 8+MaxChatText || !utf8.Valid(body[8:]) {
			return errPacket
		}
		if err := s.emit(chat.Event{Type: chat.MessageReceived, ID: id, Text: string(body[8:])}); err != nil {
			return err
		}
		s.received = id
		return ctrl.send(controlTextAck, body[:8])
	}
	if kind != controlTextAck || len(body) != 8 {
		return errPacket
	}
	s.mu.Lock()
	if id == 0 || id > s.next {
		s.mu.Unlock()
		return errPacket
	}
	_, pending := s.pending[id]
	delete(s.pending, id)
	s.mu.Unlock()
	if pending {
		return s.emit(chat.Event{Type: chat.Acknowledged, ID: id})
	}
	return nil // A late receipt after uncertainty is harmless; never retransmit.
}
