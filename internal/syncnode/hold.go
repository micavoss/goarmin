// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package syncnode

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/micavoss/goarmin/pkg/bluez"
	"github.com/micavoss/goarmin/pkg/garmin/fileaccess"
	"github.com/micavoss/goarmin/pkg/garmin/gattlink"
	"github.com/micavoss/goarmin/pkg/garmin/multilink"
	"github.com/micavoss/goarmin/pkg/garmin/realtime"
	"github.com/micavoss/goarmin/pkg/garmin/watch"
)

// A link held open (docs/protocol/11, "Stay connected"): Hold connects once and keeps the link
// while its caller runs sync passes, live views and settings sessions over it. One FileAccess
// engine serves the whole link, because the watch names each data type only once per
// connection.

// StaleAfter is how long a held link may stay silent before it counts as gone: three of the
// watch's keep-alive periods.
const StaleAfter = 3 * watch.KeepAlivePeriod

// ErrStale ends a hold whose watch went silent.
var ErrStale = errors.New("syncnode: the watch went silent; the link is gone")

// Held is a watch link held open.
type Held struct {
	Addr string
	Conn *watch.Conn

	base     Options
	res      Result // what the connection itself gave: device, pair, handshake
	mu       sync.Mutex
	eng      *fileaccess.Engine
	store    *fileaccess.DirStore
	wellness int // the watch's wellness count at the end of the last pass
}

func newHeld(addr string, conn *watch.Conn, res Result, opt Options) *Held {
	return &Held{Addr: addr, Conn: conn, base: opt, res: res}
}

func (h *Held) close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.eng != nil {
		h.eng.Close()
		h.eng = nil
	}
}

// Result is what the connection itself gave: the device, its pair, client and handshake.
func (h *Held) Result() Result { return h.res }

// Triggers delivers what the watch does to ask for a sync.
func (h *Held) Triggers() <-chan watch.Trigger { return h.Conn.Triggers() }

// Live streams the realtime services' values to fn until ctx ends or the link goes; it closes
// the services afterwards.
func (h *Held) Live(ctx context.Context, services []multilink.Service, fn func(realtime.Reading)) ([]multilink.Service, error) {
	st, err := realtime.Open(ctx, h.Conn.Mux, services)
	if err != nil {
		return nil, err
	}
	defer func() {
		cctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = st.Close(cctx)
	}()
	opened := st.Opened()
	for {
		select {
		case r, ok := <-st.Readings():
			if !ok {
				return opened, nil
			}
			fn(r)
		case <-ctx.Done():
			return opened, nil
		case <-h.Conn.Done():
			return opened, h.Conn.Err()
		}
	}
}

// Settings is a client of the watch's own settings menus on the link; Close it when done.
func (h *Held) Settings() *watch.Settings { return watch.NewSettings(h.Conn, SettingsLocale) }

// Pass runs one sync over the link: the battery, the FileAccess sync (cut, list, pull, archive),
// deletes, pushes, the inventory, the legacy pass, SYNC_COMPLETE and node.json. opt carries
// what differs from pass to pass (archive mode, deletes, pushes, progress); one pass runs at a
// time.
func (h *Held) Pass(ctx context.Context, opt Options) (Result, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	res := h.res
	res.Battery = noBattery
	if opt.Logger == nil {
		opt.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if opt.DataDir == "" {
		opt.DataDir = h.base.DataDir
	}
	conn, addr := h.Conn, h.Addr
	if err := os.MkdirAll(opt.DataDir, 0o700); err != nil {
		return res, err
	}

	// The battery level, best effort: a watch that does not answer only leaves it unknown.
	bctx, bcancel := context.WithTimeout(ctx, 5*time.Second)
	if _, err := conn.RequestBattery(bctx); err != nil {
		opt.Logger.Info("battery level not reported", "err", err)
	}
	bcancel()

	res.StoreDir = filepath.Join(opt.DataDir, "watches", strconv.FormatUint(uint64(conn.Device.UnitNumber), 10))
	if h.store == nil {
		st, err := fileaccess.OpenDirStore(res.StoreDir)
		if err != nil {
			return res, err
		}
		h.store = st
	}
	store := h.store
	var sink fileaccess.Store = store
	var allowed func(fileaccess.Item) bool
	if opt.Hand != nil {
		hd := &handing{DirStore: store, ctx: ctx, hand: opt.Hand, stored: opt.IsStored, log: opt.Logger,
			handed: map[string]bool{}, tried: map[string]bool{}}
		sink, allowed = hd, hd.allowed
	}
	var del func(fileaccess.Item) bool
	if opt.DeleteActivities {
		del = IsActivity
	}
	configure := func(o *fileaccess.Options) {
		o.NoArchive, o.IncludeSynced, o.FullListing = opt.NoArchive, opt.IncludeSynced, opt.FullListing
		o.Logger, o.OnEvent, o.Settle, o.ArchiveAllowed, o.Delete = opt.Logger, opt.OnEvent, opt.Settle, allowed, del
	}
	if h.eng == nil {
		fopt := fileaccess.Options{Verify: VerifyFIT, CutWellness: true}
		configure(&fopt)
		h.eng = fileaccess.New(conn, sink, fopt)
	} else if err := h.eng.Reconfigure(sink, configure); err != nil {
		return res, err
	}
	eng := h.eng
	syncStart := time.Now()
	var err error
	res.Report, err = eng.Sync(ctx)
	res.SyncTime = time.Since(syncStart)
	if err == nil {
		res.Deleted = deleteStored(ctx, eng, store, opt.Delete, opt.IsStored)
		res.Sent = sendAll(ctx, eng, opt.Send, opt.Logger)
		if len(opt.Inventory) > 0 {
			ictx, icancel := context.WithTimeout(ctx, 30*time.Second)
			items, ierr := eng.Inventory(ictx, opt.Inventory)
			icancel()
			if ierr != nil {
				opt.Logger.Warn("taking stock of the watch's files", "types", opt.Inventory, "err", ierr)
			} else {
				res.Inventory = &Inventory{Types: opt.Inventory, Items: items, At: time.Now()}
			}
		}
		if opt.Legacy {
			res.Legacy = legacyPass(ctx, conn, store, opt)
		}
	}
	res.Battery = conn.Battery()
	total := conn.WellnessThresholdMet()
	res.WellnessMet, h.wellness = total-h.wellness, total
	res.Files, _ = store.Files()
	if err != nil {
		return res, err
	}
	sctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	if err := conn.SystemEvent(sctx, watch.EventSyncComplete); err != nil {
		opt.Logger.Warn("SYNC_COMPLETE", "err", err)
	}
	cancel()
	synced := time.Now().Unix()
	return res, updateNode(opt.DataDir, func(n *nodeFile) bool {
		rec, ok := n.Watches[addr]
		if !ok {
			return false // forgotten during the sync: leave it forgotten
		}
		rec.LastSync = synced
		n.Watches[addr] = rec
		return true
	})
}

// Hold connects to the watch over BlueZ and keeps the link open while fn runs, with the
// KEEP_ALIVE service registered. fn's context ends when the link goes: the watch disconnected
// or stayed silent for StaleAfter (ErrStale). When fn returns the link is closed and the watch
// disconnected.
func Hold(ctx context.Context, opt Options, fn func(ctx context.Context, h *Held) error) (Result, error) {
	addr, err := resolveAddress(opt)
	if err != nil {
		return Result{Address: addr, Battery: noBattery}, err
	}
	bz, err := bluez.Open()
	if err != nil {
		return Result{Address: addr, Battery: noBattery}, err
	}
	defer bz.Close()
	start := time.Now()
	gw, err := gattlink.Connect(ctx, bz, opt.Adapter, addr)
	if err != nil {
		return Result{Address: addr, Battery: noBattery}, err
	}
	defer func() {
		dctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = gw.Disconnect(dctx)
	}()
	if opt.Settle == 0 {
		opt.Settle = 5 * time.Second
	}
	return HoldWith(ctx, opt, addr, gw.Open, gw.Pairs, start, fn)
}

// HoldWith is Hold over a transport open can open: for other transports and for tests.
func HoldWith(ctx context.Context, opt Options, addr string, open watch.Opener, pairs []int, start time.Time,
	fn func(ctx context.Context, h *Held) error) (Result, error) {
	res := Result{Address: addr, Battery: noBattery}
	if opt.Logger == nil {
		opt.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if err := os.MkdirAll(opt.DataDir, 0o700); err != nil {
		return res, err
	}
	wopt := watchOptions(opt)
	wopt.KeepAlive = true
	d, err := dial(ctx, opt.DataDir, addr, open, pairs, wopt)
	res.Attempts = d.tries
	if err != nil {
		return res, err
	}
	conn := d.conn
	defer d.closer.Close()
	defer conn.Close()
	res.Handshake = time.Since(start)
	res.Device, res.Pair, res.Reliable, res.Client = conn.Device, d.pair, conn.GFDI.Reliable(), d.client
	res.Features = conn.Features
	if err := Save(opt.DataDir, addr, recordOf(conn.Device, d.pair, d.client)); err != nil {
		return res, err
	}
	h := newHeld(addr, conn, res, opt)
	defer h.close()

	fctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stale := false
	var smu sync.Mutex
	staleAfter := opt.StaleAfter
	if staleAfter <= 0 {
		staleAfter = StaleAfter
	}
	go func() {
		t := time.NewTicker(min(staleAfter/3, 10*time.Second))
		defer t.Stop()
		for {
			select {
			case <-fctx.Done():
				return
			case <-conn.Done():
				cancel()
				return
			case <-t.C:
				if conn.Stale(staleAfter) {
					smu.Lock()
					stale = true
					smu.Unlock()
					opt.Logger.Info("syncnode: the watch went silent", "watch", addr, "last_heard", conn.LastHeard())
					cancel()
					return
				}
			}
		}
	}()
	err = fn(fctx, h)
	smu.Lock()
	wasStale := stale
	smu.Unlock()
	switch {
	case ctx.Err() != nil:
		return res, err
	case wasStale:
		return res, ErrStale
	case fctx.Err() != nil && conn.Err() != nil && !errors.Is(conn.Err(), context.Canceled):
		return res, conn.Err()
	}
	return res, err
}
