// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package watch_test

import (
	"testing"
	"time"

	"github.com/micavoss/goarmin/pkg/garmin/fakewatch"
	"github.com/micavoss/goarmin/pkg/garmin/watch"
)

// TestHeldLink: with KeepAlive the watch's keep-alives keep LastHeard fresh; once the watch goes
// silent the link turns stale; without the option nothing is registered.
func TestHeldLink(t *testing.T) {
	w := fakewatch.New(fakewatch.Options{KeepAlivePeriod: 40 * time.Millisecond})
	c, err := watch.Handshake(ctxT(t), serve(t, w), watch.Options{KeepAlive: true})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	deadline := time.Now().Add(5 * time.Second)
	for c.KeepAlives() < 3 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if c.KeepAlives() < 3 {
		t.Fatalf("%d keep-alives", c.KeepAlives())
	}
	if c.Stale(200 * time.Millisecond) {
		t.Fatalf("stale while the watch sends keep-alives (last heard %s ago)", time.Since(c.LastHeard()))
	}
	w.GoSilent()
	deadline = time.Now().Add(5 * time.Second)
	for !c.Stale(200*time.Millisecond) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if !c.Stale(200 * time.Millisecond) {
		t.Fatal("a silent watch never turned stale")
	}

	w2 := fakewatch.New(fakewatch.Options{KeepAlivePeriod: 20 * time.Millisecond})
	c2, err := watch.Handshake(ctxT(t), serve(t, w2), watch.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()
	time.Sleep(100 * time.Millisecond)
	if c2.KeepAlives() != 0 || w2.Stats().KeepAlives != 0 {
		t.Fatal("keep-alives without the option")
	}
}

// TestTriggers: a sync request, the Sync control and the wellness threshold each reach the
// holder of the link.
func TestTriggers(t *testing.T) {
	ctx := ctxT(t)
	w := fakewatch.New(fakewatch.Options{})
	c, err := watch.Handshake(ctx, serve(t, w), watch.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	next := func() watch.Trigger {
		t.Helper()
		select {
		case tr := <-c.Triggers():
			return tr
		case <-time.After(5 * time.Second):
			t.Fatal("no trigger")
		}
		return watch.Trigger{}
	}
	if err := w.SendSyncRequest(ctx); err != nil {
		t.Fatal(err)
	}
	if tr := next(); tr.Kind != watch.TriggerSyncRequest || tr.Detail != "manual" || tr.At.IsZero() {
		t.Fatalf("sync request %+v", tr)
	}
	if err := w.PressSyncButton(ctx); err != nil {
		t.Fatal(err)
	}
	if tr := next(); tr.Kind != watch.TriggerSyncButton {
		t.Fatalf("sync button %+v", tr)
	}
	if err := w.WellnessThreshold(ctx); err != nil {
		t.Fatal(err)
	}
	if tr := next(); tr.Kind != watch.TriggerWellness {
		t.Fatalf("wellness %+v", tr)
	}
}
