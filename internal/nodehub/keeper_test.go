// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package nodehub

import (
	"context"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/muktihari/fit/profile/typedef"

	"github.com/micavoss/goarmin/internal/store"
	"github.com/micavoss/goarmin/internal/syncnode"
	"github.com/micavoss/goarmin/pkg/fitid/fittest"
	"github.com/micavoss/goarmin/pkg/garmin/fakewatch"
	"github.com/micavoss/goarmin/pkg/garmin/multilink"
	"github.com/micavoss/goarmin/pkg/garmin/multilink/memlink"
)

// heldHub is a hub whose held links go to a fake watch over memlink; drop cuts the current link.
func heldHub(t *testing.T) (*Hub, *fake, *store.Store, *fakewatch.Watch, func()) {
	t.Helper()
	h, f, st := newHub(t)
	if _, err := st.ClaimSetup(context.Background(), "admin@example.invalid", "", "x"); err != nil {
		t.Fatal(err)
	}
	w := fakewatch.New(fakewatch.Options{KeepAlivePeriod: 50 * time.Millisecond})
	var mu sync.Mutex
	var current *memlink.Link
	open := func(_ context.Context, _ int) (multilink.Link, io.Closer, error) {
		a, b := memlink.Pipe(memlink.Options{})
		mu.Lock()
		current = a
		mu.Unlock()
		go func() { _ = w.Serve(context.Background(), b) }()
		return a, a, nil
	}
	h.opt.Hold = func(ctx context.Context, opt syncnode.Options, fn func(ctx context.Context, held *syncnode.Held) error) (syncnode.Result, error) {
		opt.Settle = 50 * time.Millisecond
		return syncnode.HoldWith(ctx, opt, addr, open, []int{0}, time.Now(), fn)
	}
	h.opt.PassGap, h.opt.KeepRetry = 200*time.Millisecond, 50*time.Millisecond
	drop := func() {
		mu.Lock()
		defer mu.Unlock()
		if current != nil {
			current.Close()
		}
	}
	return h, f, st, w, drop
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out: %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestStayConnected: with the switch on the hub holds the link and syncs over it at connect, on
// Sync now and when the watch asks (no sooner than the pass gap); Bluetooth counts as free while
// the link idles; a live view goes over the held link; a dropped link is connected again; the
// switch off lets the link go, and Run's end closes it.
func TestStayConnected(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h, f, st, w, drop := heldHub(t)
	now := time.Now()
	w.AddFile("FIT_TYPE_32", fittest.File(typedef.FileMonitoringB, unit, now.Add(-time.Hour), 40))

	watches, _ := h.opt.Watches()
	dw, err := h.be.Watch(ctx, addr, watches[addr])
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetStayConnected(ctx, dw.DeviceID, true); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		h.Run(ctx)
		close(done)
	}()
	eventually(t, "the link is held", func() bool { return h.Status(addr).Connected })
	eventually(t, "the pass at connect pulled the file", func() bool { return w.Stats().Pulls == 1 && !h.Status(addr).Running })
	if st := h.Status(addr); st.ConnectedSince.IsZero() || st.LastHeard.IsZero() || !st.LastOK {
		t.Fatalf("status %+v", st)
	}
	if _, busy := h.Busy(); busy {
		t.Fatal("an idle held link counts as Bluetooth in use")
	}
	if len(f.syncs) != 0 {
		t.Fatal("a scheduled short sync ran beside the held link")
	}

	// Sync now: a pass over the same link.
	listings := w.Stats().Listings
	if err := h.Sync(Request{Addr: addr, By: store.StartedByManual}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "Sync now listed again", func() bool { return w.Stats().Listings > listings })

	// The watch asks: a pass, once the gap since the last one has passed.
	w.AddFile("FIT_TYPE_32", fittest.File(typedef.FileMonitoringB, unit, now.Add(-time.Minute), 41))
	if err := w.SendSyncRequest(ctx); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the watch's request pulled the new file", func() bool { return w.Stats().Pulls == 2 })
	if n := w.Stats().Connections; n != 1 {
		t.Fatalf("%d connections for three passes", n)
	}

	// A live view goes over the held link, not through opt.Live.
	v, err := h.Live(ctx, addr)
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "the live view runs", func() bool { return h.Status(addr).Live })
	if f.liveRuns.Load() != 0 || w.Stats().Connections != 1 {
		t.Fatal("the live view opened its own link")
	}
	v.Stop()
	eventually(t, "the live view ended", func() bool { return !h.Status(addr).Live })

	// The link drops: connected again.
	drop()
	eventually(t, "connected again", func() bool { return w.Stats().Connections == 2 && h.Status(addr).Connected })

	// Switched off: the link goes.
	if err := st.SetStayConnected(ctx, dw.DeviceID, false); err != nil {
		t.Fatal(err)
	}
	h.Reconcile()
	eventually(t, "the link let go", func() bool { return !h.Status(addr).Connected })

	// On again, then Run ends: the hold closes before Run returns.
	_ = st.SetStayConnected(ctx, dw.DeviceID, true)
	h.Reconcile()
	eventually(t, "held again", func() bool { return h.Status(addr).Connected })
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return with a held link")
	}
	if h.Status(addr).Connected {
		t.Fatal("still held after Run returned")
	}
}
