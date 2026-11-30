// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package fakewatch

import (
	"context"
	"errors"
	"time"

	"github.com/micavoss/goarmin/pkg/garmin/gfdi"
	"github.com/micavoss/goarmin/pkg/garmin/multilink"
	"github.com/micavoss/goarmin/pkg/garmin/smart"
)

// A link held open (docs/protocol/11): when the host registers KEEP_ALIVE the watch answers
// 02 00 there and then sends 00 <counter> after each KeepAlivePeriod without a transmission of
// its own; SendSyncRequest, PressSyncButton and WellnessThreshold play what the watch may do to
// ask for a sync; GoSilent stops it from sending anything unasked, as a link that died quietly.

// ErrNotConnected is returned when no host is connected to the fake watch.
var ErrNotConnected = errors.New("fakewatch: no host is connected")

func (c *conn) serveKeepAlive(ch *multilink.Channel) {
	_ = ch.Write([]byte{0x02, 0x00})
	period := c.w.opt.KeepAlivePeriod
	if period <= 0 {
		period = 25 * time.Second
	}
	var n byte
	t := c.w.opt.Clock.NewTimer(period)
	defer t.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-ch.Closed():
			return
		case <-t.C():
			c.w.mu.Lock()
			silent := c.w.silent
			c.w.stats.KeepAlives++
			c.w.mu.Unlock()
			if !silent {
				if err := ch.Write([]byte{0x00, n}); err != nil {
					return
				}
				n++
			}
			t.Reset(period)
		}
	}
}

// GoSilent stops the watch from sending anything unasked (keep-alives included), as a link
// that died without either side noticing.
func (w *Watch) GoSilent() {
	w.mu.Lock()
	w.silent = true
	w.mu.Unlock()
}

func (w *Watch) session() (*conn, *gfdi.Session, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	c := w.conn
	if c == nil {
		return nil, nil, ErrNotConnected
	}
	c.mu.Lock()
	s := c.sess
	c.mu.Unlock()
	if s == nil {
		return nil, nil, ErrNotConnected
	}
	return c, s, nil
}

// SendSyncRequest sends SYNCHRONIZATION (5037) as a manual request for activities and waits for
// the host's ACK.
func (w *Watch) SendSyncRequest(ctx context.Context) error {
	_, s, err := w.session()
	if err != nil {
		return err
	}
	_, err = s.Request(ctx, gfdi.Synchronization, []byte{0, 4, 0x20, 0, 0, 0})
	return err
}

// PressSyncButton sends the FileAccess SyncButtonNotification, as the watch's Sync control may.
func (w *Watch) PressSyncButton(ctx context.Context) error {
	_, s, err := w.session()
	if err != nil {
		return err
	}
	return s.Notify(ctx, smart.FileAccess{SyncButton: &smart.SyncButtonNotification{}}.Smart())
}

// WellnessThreshold sends WellnessThresholdMet: enough wellness data for the host to cut files.
func (w *Watch) WellnessThreshold(ctx context.Context) error {
	_, s, err := w.session()
	if err != nil {
		return err
	}
	return s.Notify(ctx, smart.WellnessThresholdMetNotification())
}
