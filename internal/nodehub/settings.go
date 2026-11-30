// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package nodehub

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/micavoss/goarmin/internal/syncnode"
	"github.com/micavoss/goarmin/pkg/garmin/smart"
	"github.com/micavoss/goarmin/pkg/garmin/watch"
)

// SettingsClient is the watch's own settings menus as a settings session uses them
// (*watch.Settings over Bluetooth).
type SettingsClient interface {
	Screen(ctx context.Context, id uint32) (*smart.SettingsScreen, *smart.SettingsValues, error)
	Change(ctx context.Context, id, row uint32, c smart.SettingsChange) (*smart.ChangeResult, error)
}

// SettingsPage is one settings screen as the watch has it now. After a change, Change is the
// watch's answer and the screen is read again.
type SettingsPage struct {
	Screen *smart.SettingsScreen `json:"screen"`
	Values *smart.SettingsValues `json:"values"`
	Change *smart.ChangeResult   `json:"change,omitempty"`
}

// ErrNoSuchRow is a change to a row the screen does not have.
var ErrNoSuchRow = errors.New("nodehub: the watch's settings screen has no such row")

// settingsSession is the Bluetooth link one watch's settings are read and changed over. It opens
// with the first call and closes SettingsLinger after the last one, or after SettingsMax.
type settingsSession struct {
	calls  chan settingsCall
	cancel context.CancelFunc
	// open serves the session: h.opt.Settings, or a keeper's held link.
	open func(ctx context.Context, opt syncnode.Options, fn func(ctx context.Context, c SettingsClient) error) (syncnode.Result, error)
	done chan struct{} // closed once the link ended
	err  error         // why it ended, read after done
}

type settingsCall struct {
	ctx context.Context
	fn  func(ctx context.Context, c SettingsClient) error
	res chan error
}

func defaultSettings(ctx context.Context, opt syncnode.Options, fn func(ctx context.Context, c SettingsClient) error) (syncnode.Result, error) {
	return syncnode.Settings(ctx, opt, func(ctx context.Context, s *watch.Settings) error { return fn(ctx, s) })
}

// SettingsScreen reads settings screen id of the watch at addr: its rows and their values. A
// busy watch is a *BusyError (errors.Is ErrBusy).
func (h *Hub) SettingsScreen(ctx context.Context, addr string, id uint32) (SettingsPage, error) {
	var p SettingsPage
	err := h.withSettings(ctx, addr, func(ctx context.Context, c SettingsClient) error {
		var err error
		p.Screen, p.Values, err = c.Screen(ctx, id)
		return err
	})
	return p, err
}

// SettingsChange sets row of screen id to ch, if smart.SettingsRow.Check allows it for the row as
// the watch describes it now and the watch shows the row enabled, and returns the watch's answer
// with the screen read again.
func (h *Hub) SettingsChange(ctx context.Context, addr string, id, row uint32, ch smart.SettingsChange) (SettingsPage, error) {
	var p SettingsPage
	err := h.withSettings(ctx, addr, func(ctx context.Context, c SettingsClient) error {
		screen, vals, err := c.Screen(ctx, id)
		if err != nil {
			return err
		}
		var found *smart.SettingsRow
		for i := range screen.Rows {
			if screen.Rows[i].ID == row {
				found = &screen.Rows[i]
			}
		}
		if found == nil {
			return fmt.Errorf("%w: screen %d row %d", ErrNoSuchRow, id, row)
		}
		if err := found.Check(ch); err != nil {
			return err
		}
		for _, v := range vals.Rows {
			if v.RowID == row && v.State != 0 {
				return fmt.Errorf("%w: %s (the watch has it switched off here)", smart.ErrNotChangeable, found.Title)
			}
		}
		res, err := c.Change(ctx, id, row, ch)
		if err != nil {
			return err
		}
		h.log.Info("nodehub: watch setting changed", "watch", addr, "screen", id, "row", row, "title", found.Title, "status", res.Status)
		p.Change = res
		p.Screen, p.Values, err = c.Screen(ctx, id)
		return err
	})
	return p, err
}

// withSettings runs fn on the watch's settings session, opening it if none is open.
func (h *Hub) withSettings(ctx context.Context, addr string, fn func(ctx context.Context, c SettingsClient) error) error {
	watches, err := h.opt.Watches()
	if err != nil {
		return err
	}
	if _, ok := watches[addr]; !ok {
		return ErrUnknown
	}
	// A session that ends by lingering out just as the call comes is opened afresh, once.
	for try := 0; ; try++ {
		s, err := h.settingsSession(ctx, addr)
		if err != nil {
			return err
		}
		call := settingsCall{ctx: ctx, fn: fn, res: make(chan error, 1)}
		select {
		case s.calls <- call:
		case <-s.done:
			if s.err == nil && try == 0 {
				continue
			}
			return s.endErr()
		case <-ctx.Done():
			return ctx.Err()
		}
		select {
		case err := <-call.res:
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (s *settingsSession) endErr() error {
	if s.err != nil {
		return s.err
	}
	return ErrLinkClosed
}

// settingsSession returns the watch's open settings session, or opens one: Bluetooth must be
// free.
func (h *Hub) settingsSession(ctx context.Context, addr string) (*settingsSession, error) {
	h.mu.Lock()
	if h.stopped {
		h.mu.Unlock()
		return nil, ErrStopping
	}
	if s := h.settings[addr]; s != nil {
		h.mu.Unlock()
		return s, nil
	}
	h.mu.Unlock()
	var release func()
	var err error
	k := h.heldFor(addr)
	if k != nil { // over the held link: Bluetooth is not taken
		release = func() {}
	} else if release, err = h.take(ctx, "settings", addr, false); err != nil {
		return nil, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stopped {
		release()
		return nil, ErrStopping
	}
	if s := h.settings[addr]; s != nil { // another call opened it meanwhile
		release()
		return s, nil
	}
	sctx, cancel := context.WithCancel(context.Background())
	s := &settingsSession{calls: make(chan settingsCall), cancel: cancel, done: make(chan struct{})}
	if k != nil {
		s.open = k.settings
	}
	h.settings[addr] = s
	h.liveWG.Add(1)
	go h.runSettings(sctx, addr, s, release)
	return s, nil
}

func (h *Hub) runSettings(ctx context.Context, addr string, s *settingsSession, release func()) {
	defer h.liveWG.Done()
	limit := h.opt.Clock.AfterFunc(h.opt.SettingsMax, s.cancel)
	defer limit.Stop()
	open := h.opt.Settings
	if s.open != nil {
		open = s.open
	}
	_, err := open(ctx, syncnode.Options{DataDir: h.opt.DataDir, Adapter: h.opt.Adapter, Device: addr, Logger: h.log,
		Features: h.opt.Features, Location: h.zoneFor(addr), Calendar: h.calendarFor(addr)},
		func(ctx context.Context, c SettingsClient) error {
			idle := time.NewTimer(h.opt.SettingsLinger)
			defer idle.Stop()
			for {
				select {
				case call := <-s.calls:
					idle.Stop()
					cctx, ccancel := context.WithCancel(ctx)
					stop := context.AfterFunc(call.ctx, ccancel)
					call.res <- call.fn(cctx, c)
					stop()
					ccancel()
					idle.Reset(h.opt.SettingsLinger)
				case <-idle.C:
					return nil
				case <-ctx.Done():
					return nil
				}
			}
		})
	release() // Bluetooth is free before the session counts as ended
	h.mu.Lock()
	delete(h.settings, addr)
	if err != nil && ctx.Err() == nil {
		h.log.Warn("nodehub: settings link ended", "watch", addr, "err", err)
		s.err = err
	} else if h.stopped {
		s.err = ErrStopping
	}
	h.mu.Unlock()
	close(s.done)
	s.cancel()
}
