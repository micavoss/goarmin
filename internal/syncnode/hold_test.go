// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package syncnode

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/muktihari/fit/profile/typedef"

	"github.com/micavoss/goarmin/pkg/fitid/fittest"
	"github.com/micavoss/goarmin/pkg/garmin/fakewatch"
	"github.com/micavoss/goarmin/pkg/garmin/multilink"
	"github.com/micavoss/goarmin/pkg/garmin/multilink/memlink"
	"github.com/micavoss/goarmin/pkg/garmin/watch"
)

func heldOpener(w *fakewatch.Watch) watch.Opener {
	return func(_ context.Context, _ int) (multilink.Link, io.Closer, error) {
		a, b := memlink.Pipe(memlink.Options{})
		go func() { _ = w.Serve(context.Background(), b) }()
		return a, a, nil
	}
}

// TestHoldPasses: three passes over one held link. A file of a type the watch already named on
// this link (it spells type names out only once per connection) is still pulled in a later
// pass; the watch's sync request reaches the holder; one connection serves it all.
func TestHoldPasses(t *testing.T) {
	now := time.Now()
	serial := uint32(3_500_000_001)
	w := fakewatch.New(fakewatch.Options{KeepAlivePeriod: 50 * time.Millisecond})
	w.AddFile("FIT_TYPE_32", fittest.File(typedef.FileMonitoringB, serial, now.Add(-2*time.Hour), 40))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	opt := Options{DataDir: t.TempDir()}
	pulled := []int{}
	_, err := HoldWith(ctx, opt, addr, heldOpener(w), []int{0}, now, func(ctx context.Context, h *Held) error {
		for i := range 3 {
			if i > 0 {
				w.AddFile("FIT_TYPE_32", fittest.File(typedef.FileMonitoringB, serial, now.Add(-time.Duration(i)*time.Minute), 40+i))
			}
			res, err := h.Pass(ctx, Options{})
			if err != nil {
				return err
			}
			pulled = append(pulled, res.Report.Pulled)
		}
		if err := w.SendSyncRequest(ctx); err != nil {
			return err
		}
		// The files added between passes were announced as new items first.
		kinds := map[watch.TriggerKind]bool{}
		for !kinds[watch.TriggerSyncRequest] {
			select {
			case tr := <-h.Triggers():
				kinds[tr.Kind] = true
			case <-time.After(5 * time.Second):
				t.Errorf("the sync request did not reach the holder (got %v)", kinds)
				return nil
			}
		}
		if !kinds[watch.TriggerItemAdded] {
			t.Errorf("no item_added between passes: %v", kinds)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(pulled) != 3 || pulled[0] != 1 || pulled[1] != 1 || pulled[2] != 1 {
		t.Fatalf("pulled per pass %v", pulled)
	}
	if n := w.Stats().Connections; n != 1 {
		t.Fatalf("%d connections for three passes", n)
	}
}

// TestHoldEndsWhenSilent: a watch that stops sending (no keep-alives) ends the hold with
// ErrStale; the holder's context ends with it.
func TestHoldEndsWhenSilent(t *testing.T) {
	w := fakewatch.New(fakewatch.Options{KeepAlivePeriod: 30 * time.Millisecond})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	opt := Options{DataDir: t.TempDir(), StaleAfter: 300 * time.Millisecond}
	ended := make(chan struct{})
	start := time.Now()
	_, err := HoldWith(ctx, opt, addr, heldOpener(w), []int{0}, start, func(ctx context.Context, h *Held) error {
		time.Sleep(600 * time.Millisecond)
		if ctx.Err() != nil {
			t.Error("the hold ended while the watch sent keep-alives")
		}
		w.GoSilent()
		<-ctx.Done()
		close(ended)
		return nil
	})
	if !errors.Is(err, ErrStale) {
		t.Fatalf("hold: %v", err)
	}
	select {
	case <-ended:
	default:
		t.Fatal("the holder's context did not end")
	}
}
