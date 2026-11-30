// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package nodehub

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/micavoss/goarmin/internal/store"
	"github.com/micavoss/goarmin/internal/syncnode"
	"github.com/micavoss/goarmin/pkg/garmin/multilink"
	"github.com/micavoss/goarmin/pkg/garmin/realtime"
)

// "Stay connected" (docs/protocol/11): for a watch with the switch on, a keeper holds one
// Bluetooth link open and runs everything over it: sync passes at connect, on the schedule, on
// Sync now and when the watch asks; live views; settings sessions; the watch's own requests
// (calendar, time). The link is not counted as Bluetooth in use; a pass is, like a sync. When
// the link goes, the keeper reconnects with a growing pause.

// MinPassGap is the least time between two passes the watch's triggers start: the watch ignores a
// wellness cut that comes too soon after the last one.
const MinPassGap = 2 * time.Minute

// errRecycle ends a hold so the keeper connects again at once: the watch asks for its calendar
// only when a link opens.
var errRecycle = errors.New("nodehub: the calendar changed; connecting again so the watch asks for it")

// keeper holds one watch's link.
type keeper struct {
	addr   string
	cancel context.CancelFunc
	passes chan Request

	mu     sync.Mutex // guards held, since; never held across a call
	held   *syncnode.Held
	since  time.Time
	misses int
}

func (k *keeper) current() *syncnode.Held {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.held
}

func (k *keeper) set(h *syncnode.Held, at time.Time) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.held, k.since = h, at
}

// request queues a pass; one waiting pass covers any number of requests.
func (k *keeper) request(req Request) {
	select {
	case k.passes <- req:
	default:
	}
}

// heldFor is the watch's keeper while its link is open, else nil.
func (h *Hub) heldFor(addr string) *keeper {
	h.mu.Lock()
	k := h.keepers[addr]
	h.mu.Unlock()
	if k == nil || k.current() == nil {
		return nil
	}
	return k
}

// Reconcile makes the hub look at each watch's "Stay connected" now instead of at the next minute
// (a sync node calls it after its hello brought new config).
func (h *Hub) Reconcile() {
	select {
	case h.recon <- struct{}{}:
	default:
	}
}

// reconcile starts a keeper for each watch that should stay connected and stops the others.
func (h *Hub) reconcile(ctx context.Context) {
	watches, err := h.opt.Watches()
	if err != nil {
		return
	}
	want := map[string]bool{}
	for addr, rec := range watches {
		w, err := h.be.Watch(ctx, addr, rec)
		want[addr] = err == nil && w.StayConnected && w.NoOwner == nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stopped {
		return
	}
	for addr, k := range h.keepers {
		if !want[addr] {
			h.log.Info("nodehub: Stay connected is off; letting the link go", "watch", addr)
			k.cancel()
			delete(h.keepers, addr)
		}
	}
	for addr, on := range want {
		if on && h.keepers[addr] == nil {
			kctx, cancel := context.WithCancel(ctx)
			k := &keeper{addr: addr, cancel: cancel, passes: make(chan Request, 1)}
			h.keepers[addr] = k
			h.keepWG.Add(1)
			go h.runKeeper(kctx, k)
		}
	}
}

// endKeepers stops every keeper and waits until their links are closed.
func (h *Hub) endKeepers() {
	h.mu.Lock()
	for addr, k := range h.keepers {
		k.cancel()
		delete(h.keepers, addr)
	}
	h.mu.Unlock()
	h.keepWG.Wait()
}

// calendarKey sums up the watch's calendar, to notice when it changed.
func (h *Hub) calendarKey(addr string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	evs, ok := h.cals[addr]
	if !ok {
		return "-"
	}
	parts := make([]string, 0, len(evs))
	for _, e := range evs {
		parts = append(parts, fmt.Sprintf("%d|%d|%v|%s|%s|%s", e.Start, e.End, e.AllDay, e.Title, e.Location, e.Description))
	}
	sort.Strings(parts)
	return strings.Join(parts, "\n")
}

func keeperBackoff(n int, base time.Duration) time.Duration {
	if n <= 0 {
		return 0
	}
	return min(base<<min(n-1, 5), 10*time.Minute)
}

// runKeeper holds the watch's link until ctx ends, connecting again whenever it goes.
func (h *Hub) runKeeper(ctx context.Context, k *keeper) {
	defer h.keepWG.Done()
	for ctx.Err() == nil {
		watches, err := h.opt.Watches()
		rec, ok := watches[k.addr]
		if err != nil || !ok {
			return
		}
		w, err := h.be.Watch(ctx, k.addr, rec)
		if err == nil {
			h.fetchCalendar(ctx, k.addr, w)
		}
		// Connecting takes Bluetooth like a sync; the open link does not.
		release, err := h.take(ctx, "connect", k.addr, true)
		if err != nil {
			return
		}
		var once sync.Once
		free := func() { once.Do(release) }
		_, err = h.opt.Hold(ctx, syncnode.Options{DataDir: h.opt.DataDir, Adapter: h.opt.Adapter, Device: k.addr, Logger: h.log,
			Features: h.opt.Features, Location: h.zoneFor(k.addr), Calendar: h.calendarFor(k.addr)},
			func(hctx context.Context, held *syncnode.Held) error {
				free()
				return h.keep(hctx, k, held, rec)
			})
		free()
		k.set(nil, time.Time{})
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, errRecycle) {
			continue
		}
		k.misses++
		wait := keeperBackoff(k.misses, h.opt.KeepRetry)
		h.mu.Lock()
		st := h.state(k.addr)
		if syncnode.ErrorCode(err) == syncnode.CodeNotInRange {
			if !st.Away {
				st.Away, st.AwaySince = true, time.Now()
			}
			st.Misses++
		}
		h.mu.Unlock()
		h.log.Info("nodehub: the held link ended; connecting again", "watch", k.addr, "err", err, "in", wait)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// keep serves one held link: a pass at once, then passes on the schedule, on request and when the
// watch asks, until the link goes or the calendar changes.
func (h *Hub) keep(ctx context.Context, k *keeper, held *syncnode.Held, rec syncnode.WatchRecord) error {
	k.misses = 0
	k.set(held, time.Now())
	h.mu.Lock()
	st := h.state(k.addr)
	st.Away, st.AwaySince, st.Misses = false, time.Time{}, 0
	h.mu.Unlock()
	h.log.Info("nodehub: holding the link (Stay connected)", "watch", k.addr)
	cal := h.calendarKey(k.addr)
	var last time.Time
	pass := func(req Request) {
		release, err := h.take(ctx, "sync", k.addr, true)
		if err != nil {
			return
		}
		defer release()
		req.Addr = k.addr
		req.pass = func(ctx context.Context, o syncnode.Options) (syncnode.Result, error) {
			if o.Settle == 0 {
				o.Settle = 5 * time.Second
			}
			return held.Pass(ctx, o)
		}
		h.run(ctx, req, rec)
		last = time.Now()
	}
	pass(Request{By: store.StartedByConnect})
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	var later <-chan time.Time
	for {
		if h.calendarKey(k.addr) != cal {
			h.log.Info("nodehub: the watch's calendar changed", "watch", k.addr)
			return errRecycle
		}
		select {
		case <-ctx.Done():
			return nil
		case req := <-k.passes:
			pass(req)
		case tr := <-held.Triggers():
			if wait := h.opt.PassGap - time.Since(last); wait > 0 {
				if later == nil {
					later = time.After(wait)
				}
				continue
			}
			h.log.Info("nodehub: the watch asks for a sync", "watch", k.addr, "trigger", tr.Kind, "detail", tr.Detail)
			pass(Request{By: store.StartedByWatch})
		case <-later:
			later = nil
			pass(Request{By: store.StartedByWatch})
		case <-tick.C:
			h.mu.Lock()
			due := !h.state(k.addr).NextSync.After(time.Now())
			h.mu.Unlock()
			if due {
				pass(Request{By: store.StartedBySchedule})
			}
		}
	}
}

// liveOnHeld streams live values over a held link (Hub.Live on a watch that stays connected).
func (k *keeper) live(ctx context.Context, _ syncnode.Options, svcs []multilink.Service, fn func(realtime.Reading)) (syncnode.Result, error) {
	held := k.current()
	if held == nil {
		return syncnode.Result{}, ErrLinkClosed
	}
	opened, err := held.Live(ctx, svcs, fn)
	return syncnode.Result{Address: k.addr, Opened: opened}, err
}

// settingsOnHeld serves a settings session over a held link.
func (k *keeper) settings(ctx context.Context, _ syncnode.Options, fn func(ctx context.Context, c SettingsClient) error) (syncnode.Result, error) {
	held := k.current()
	if held == nil {
		return syncnode.Result{}, ErrLinkClosed
	}
	st := held.Settings()
	defer st.Close()
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-held.Conn.Done():
			cancel()
		case <-sctx.Done():
		}
	}()
	return syncnode.Result{Address: k.addr}, fn(sctx, st)
}
