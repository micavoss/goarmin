// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package nodehub

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/micavoss/goarmin/internal/store"
	"github.com/micavoss/goarmin/internal/syncnode"
	"github.com/micavoss/goarmin/pkg/garmin/multilink"
	"github.com/micavoss/goarmin/pkg/garmin/realtime"
	"github.com/micavoss/goarmin/pkg/garmin/smart"
)

// calendarDown is the in-process backend with its calendar out of reach.
type calendarDown struct{ Local }

func (calendarDown) Calendar(context.Context, Watch) ([]smart.CalendarEvent, bool, error) {
	return nil, false, errors.New("server away")
}

// TestCalendarWithTheSync: each sync fetches the owner's calendar and the watch is answered with
// it, on the sync and on a live link; a failed fetch keeps the last list; without a calendar
// account the watch is not answered.
func TestCalendarWithTheSync(t *testing.T) {
	ctx := context.Background()
	h, f, st := newHub(t)
	u, err := st.ClaimSetup(ctx, "admin@example.invalid", "", "x")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	acct, err := st.AddCalendarAccount(ctx, store.CalendarAccount{UserID: u.ID, URL: "https://dav.example.invalid/", Username: "a", Secret: []byte{1}})
	if err != nil {
		t.Fatal(err)
	}
	_ = st.SetCalendarSources(ctx, acct, []store.CalendarSource{{Href: "/c/", Name: "Home"}})
	srcs, _ := st.CalendarSources(ctx, acct)
	_ = st.ReplaceCalendarEvents(ctx, srcs[0].ID, []store.CalendarEntry{{UID: "e", Title: "Dentist", Start: now.Add(5 * time.Hour), End: now.Add(6 * time.Hour)}})

	scheduled(h, ctx)
	if len(f.syncs) != 1 || f.syncs[0].Calendar == nil {
		t.Fatalf("the sync got no calendar: %d syncs", len(f.syncs))
	}
	if ev := f.syncs[0].Calendar(); len(ev) != 1 || ev[0].Title != "Dentist" || ev[0].Start != uint64(now.Add(5*time.Hour).Unix()) {
		t.Fatalf("events %+v", ev)
	}

	// A live link answers with the same list.
	var liveCal func() []smart.CalendarEvent
	h.opt.Live = func(ctx context.Context, opt syncnode.Options, _ []multilink.Service, _ func(realtime.Reading)) (syncnode.Result, error) {
		liveCal = opt.Calendar
		f.liveEnded <- struct{}{}
		return syncnode.Result{}, nil
	}
	v, err := h.Live(ctx, addr)
	if err != nil {
		t.Fatal(err)
	}
	<-f.liveEnded
	v.Stop()
	if liveCal == nil || len(liveCal()) != 1 {
		t.Fatal("the live link got no calendar")
	}

	// The server away: the list from before stays.
	local := h.be.(Local)
	h.be = calendarDown{local}
	scheduled(h, ctx)
	if c := f.syncs[1].Calendar; c == nil || len(c()) != 1 {
		t.Fatal("a failed fetch dropped the calendar")
	}

	// No calendar account any more: the watch is not answered.
	h.be = local
	if err := st.DeleteCalendarAccount(ctx, u.ID, acct); err != nil {
		t.Fatal(err)
	}
	scheduled(h, ctx)
	if f.syncs[2].Calendar != nil {
		t.Fatal("a watch without a calendar is answered")
	}
}
