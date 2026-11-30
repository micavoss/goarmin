// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package watch

import (
	"context"
	"time"

	"github.com/micavoss/goarmin/pkg/garmin/multilink"
)

// A link held open for hours (docs/protocol/11): with Options.KeepAlive the host registers the
// Multi-Link KEEP_ALIVE service as Garmin Connect does, and the watch then sends a keep-alive
// there 25 s after its last transmission. LastHeard tells when anything last arrived, so a
// link that went silent is noticed even when no write failed. Triggers passes on what the watch
// does to ask for a sync.

// KeepAlivePeriod is how long an idle watch waits before its next keep-alive.
const KeepAlivePeriod = 25 * time.Second

// TriggerKind is what made the watch ask for a sync.
type TriggerKind string

const (
	// TriggerSyncRequest: SYNCHRONIZATION 5037 (Detail: manual, automatic or the type number).
	TriggerSyncRequest TriggerKind = "sync_request"
	// TriggerSyncButton: the watch's Sync control (FileAccess SyncButtonNotification).
	TriggerSyncButton TriggerKind = "sync_button"
	// TriggerWellness: WellnessThresholdMet, enough wellness data for a cut.
	TriggerWellness TriggerKind = "wellness"
	// TriggerItemAdded: the watch announced a new item while no sync was running.
	TriggerItemAdded TriggerKind = "item_added"
)

// Trigger is one thing the watch did to ask for a sync.
type Trigger struct {
	Kind   TriggerKind
	At     time.Time
	Detail string
}

// Triggers delivers the watch's sync triggers (the oldest are dropped when nobody reads).
func (c *Conn) Triggers() <-chan Trigger { return c.trigCh }

// Notify passes a trigger on; the FileAccess engine reports the sync button and new items with it.
func (c *Conn) Notify(kind TriggerKind, detail string) {
	t := Trigger{Kind: kind, At: c.opt.Clock.Now(), Detail: detail}
	c.log.Info("watch: asks for a sync", "trigger", kind, "detail", detail)
	select {
	case c.trigCh <- t:
	default:
	}
}

// LastHeard is when the watch last sent anything on any service (zero: nothing yet).
func (c *Conn) LastHeard() time.Time { return c.Mux.LastReceive() }

// Stale says the watch has been silent for at least d (since the handshake if nothing came).
func (c *Conn) Stale(d time.Duration) bool {
	last := c.LastHeard()
	if last.IsZero() {
		last = c.since
	}
	return c.opt.Clock.Now().Sub(last) >= d
}

// KeepAlives counts the keep-alives the watch sent on this link.
func (c *Conn) KeepAlives() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.keepAlives
}

// registerKeepAlive opens the KEEP_ALIVE service and counts what arrives on it. A watch that
// refuses it is held all the same; LastHeard then relies on other traffic.
func (c *Conn) registerKeepAlive(ctx context.Context) {
	ch, err := c.Mux.Register(ctx, multilink.ServiceKeepAlive, false)
	if err != nil {
		c.log.Info("watch: no keep-alive service", "err", err)
		return
	}
	go func() {
		for {
			select {
			case _, ok := <-ch.Recv():
				if !ok {
					return
				}
				c.mu.Lock()
				c.keepAlives++
				c.mu.Unlock()
			case <-c.Session.Done():
				return
			}
		}
	}()
}
