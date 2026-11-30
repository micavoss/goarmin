// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package calfeed

import (
	"context"
	"sort"
	"time"

	"github.com/micavoss/goarmin/internal/store"
	"github.com/micavoss/goarmin/pkg/garmin/smart"
)

// WatchBack and WatchAhead span what a sync node gets for a watch: the watch asks for the next
// 7 days, and the node may serve a cached list for a while.
const (
	WatchBack  = 24 * time.Hour
	WatchAhead = 14 * 24 * time.Hour
)

// Zone is user's time zone (the server's when unset).
func Zone(ctx context.Context, st *store.Store, user int64) *time.Location {
	u, err := st.User(ctx, user)
	if err == nil && u.Timezone != "" {
		if loc, err := time.LoadLocation(u.Timezone); err == nil {
			return loc
		}
	}
	return time.Local
}

// WatchEvents turns stored entries into events as the watch takes them: timed ones by instant,
// all-day ones from midnight to midnight in loc, in start order.
func WatchEvents(entries []store.CalendarEntry, loc *time.Location) []smart.CalendarEvent {
	out := make([]smart.CalendarEvent, 0, len(entries))
	for _, e := range entries {
		ev := smart.CalendarEvent{Title: e.Title, Location: e.Location, Description: e.Description, AllDay: e.AllDay}
		if e.AllDay {
			first, err1 := time.ParseInLocation(time.DateOnly, e.StartDay, loc)
			end, err2 := time.ParseInLocation(time.DateOnly, e.EndDay, loc)
			if err1 != nil || err2 != nil {
				continue
			}
			ev.Start, ev.End = uint64(first.Unix()), uint64(end.Unix())
		} else {
			ev.Start, ev.End = uint64(e.Start.Unix()), uint64(e.End.Unix())
		}
		out = append(out, ev)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Start < out[j].Start })
	return out
}

// ForWatch is what a watch of user gets now: the events of the switched-on calendars from
// WatchBack before now to WatchAhead after it. ok is false when user has no calendar account,
// so the watch keeps what it shows.
func ForWatch(ctx context.Context, st *store.Store, user int64, now time.Time) (events []smart.CalendarEvent, ok bool, err error) {
	accts, err := st.CalendarAccounts(ctx, user)
	if err != nil || len(accts) == 0 {
		return nil, false, err
	}
	loc := Zone(ctx, st, user)
	from, to := now.Add(-WatchBack), now.Add(WatchAhead)
	entries, err := st.CalendarEntries(ctx, user, from, to, from.In(loc).Format(time.DateOnly), to.In(loc).Format(time.DateOnly))
	if err != nil {
		return nil, false, err
	}
	return WatchEvents(entries, loc), true, nil
}
