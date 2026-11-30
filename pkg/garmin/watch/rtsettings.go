// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package watch

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/micavoss/goarmin/pkg/garmin/gfdi"
	"github.com/micavoss/goarmin/pkg/garmin/smart"
)

// Settings reads and changes the watch's own settings over its realtime settings service
// (docs/protocol/09). The watch answers each request with a PROTOBUF_REQUEST of its own, so the
// requests go out as notifications and a handler takes the answers, acknowledged as kept (as
// Gadgetbridge does). One call runs at a time.
type Settings struct {
	c      *Conn
	locale string
	mu     sync.Mutex
	in     chan smart.RealtimeSettingsMessage
}

// SettingsTimeout bounds how long a call waits for the watch's answer.
const SettingsTimeout = 15 * time.Second

// ErrSettingsTimeout is returned when the watch does not answer a settings request in time.
var ErrSettingsTimeout = errors.New("watch: the watch did not answer the settings request")

// ErrNoSettingsScreen is returned for a settings screen the watch does not have.
var ErrNoSettingsScreen = errors.New("watch: the watch has no such settings screen")

// NewSettings starts taking the watch's settings answers on c; locale names the language the
// watch writes its menus in ("en_US"). Close stops it.
func NewSettings(c *Conn, locale string) *Settings {
	s := &Settings{c: c, locale: locale, in: make(chan smart.RealtimeSettingsMessage, 16)}
	c.Handle(smart.ServiceRealtimeSettings, func(_ gfdi.ProtobufMessage, env smart.Envelope) (gfdi.ProtobufReply, bool) {
		msg, ok, err := smart.ParseRealtimeSettings(env)
		if err != nil {
			c.log.Warn("watch: a settings message goarmin cannot read", "err", err)
		}
		if ok && err == nil {
			select {
			case s.in <- msg:
			default: // nobody is waiting for that many: drop the oldest kind of noise
			}
		}
		return gfdi.Kept(nil), true
	})
	return s
}

// Close stops taking settings answers; the watch's later ones are discarded again.
func (s *Settings) Close() { s.c.Handle(smart.ServiceRealtimeSettings, nil) }

func (s *Settings) drain() {
	for {
		select {
		case <-s.in:
		default:
			return
		}
	}
}

func (s *Settings) wait(ctx context.Context, done func(smart.RealtimeSettingsMessage) bool) error {
	t := time.NewTimer(SettingsTimeout)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
			return ErrSettingsTimeout
		case m := <-s.in:
			if done(m) {
				return nil
			}
		}
	}
}

// Screen returns screen id's definition and its current values.
func (s *Settings) Screen(ctx context.Context, id uint32) (*smart.SettingsScreen, *smart.SettingsValues, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.drain()
	if err := s.c.Session.Notify(ctx, smart.SettingsScreenRequest(id, s.locale)); err != nil {
		return nil, nil, err
	}
	if err := s.c.Session.Notify(ctx, smart.SettingsValuesRequest(id)); err != nil {
		return nil, nil, err
	}
	var screen *smart.SettingsScreen
	var values *smart.SettingsValues
	err := s.wait(ctx, func(m smart.RealtimeSettingsMessage) bool {
		if m.Screen != nil && (m.Screen.ID == id || m.Screen.ID == 0) {
			screen = m.Screen
		}
		if m.Values != nil && (m.Values.ID == id || m.Values.ID == 0) {
			values = m.Values
		}
		return screen != nil && values != nil
	})
	if err != nil {
		return screen, values, err
	}
	if screen.Status == 2 {
		return screen, values, fmt.Errorf("%w (%d)", ErrNoSettingsScreen, id)
	}
	return screen, values, nil
}

// Change asks the watch to set row of screen id to c and returns its answer.
func (s *Settings) Change(ctx context.Context, id, row uint32, c smart.SettingsChange) (*smart.ChangeResult, error) {
	b, err := smart.SettingsChangeRequest(id, row, c)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.drain()
	if err := s.c.Session.Notify(ctx, b); err != nil {
		return nil, err
	}
	var res *smart.ChangeResult
	err = s.wait(ctx, func(m smart.RealtimeSettingsMessage) bool {
		res = m.Change
		return res != nil
	})
	return res, err
}
