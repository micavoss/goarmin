// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

// TestCalendarFeeds: an account with two calendars, events stored per calendar and read back by
// span (timed by instant, all-day by date), a calendar switched off, a calendar gone from the
// account, a failed and a good fetch, and the account deleted with everything it held; another
// account sees none of it.
func TestCalendarFeeds(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	now := time.Now().Truncate(time.Second)
	st.SetClock(func() time.Time { return now })
	a := person(t, st, "a@example.invalid")
	b := person(t, st, "b@example.invalid")

	id, err := st.AddCalendarAccount(ctx, CalendarAccount{UserID: a.ID, URL: "https://dav.example.invalid/", Username: "a", Secret: []byte{1, 2, 3}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CalendarAccount(ctx, b.ID, id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another account reads it: %v", err)
	}
	if err := st.SetCalendarSources(ctx, id, []CalendarSource{{Href: "/cal/work/", Name: "Work", Color: "#3366ff"}, {Href: "/cal/home/", Name: "Home"}}); err != nil {
		t.Fatal(err)
	}
	srcs, err := st.CalendarSources(ctx, id)
	if err != nil || len(srcs) != 2 || srcs[0].Name != "Home" || !srcs[0].Enabled || srcs[1].Color != "#3366ff" {
		t.Fatalf("sources %+v %v", srcs, err)
	}
	home, work := srcs[0].ID, srcs[1].ID
	day := func(d int) string { return now.AddDate(0, 0, d).Format(time.DateOnly) }
	if err := st.ReplaceCalendarEvents(ctx, work, []CalendarEntry{
		{UID: "w1", Title: "Standup", Start: now.Add(2 * time.Hour), End: now.Add(150 * time.Minute)},
		{UID: "w2", Title: "Past", Start: now.Add(-72 * time.Hour), End: now.Add(-71 * time.Hour)},
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.ReplaceCalendarEvents(ctx, home, []CalendarEntry{{UID: "h1", Title: "Holiday", AllDay: true, StartDay: day(1), EndDay: day(3)}}); err != nil {
		t.Fatal(err)
	}
	got, err := st.CalendarEntries(ctx, a.ID, now, now.AddDate(0, 0, 7), day(0), day(7))
	if err != nil || len(got) != 2 || got[0].Title != "Holiday" || got[0].Calendar != "Home" || got[1].Title != "Standup" ||
		!got[1].Start.Equal(now.Add(2*time.Hour)) || got[1].Color != "#3366ff" {
		t.Fatalf("entries %+v %v", got, err)
	}
	// The all-day event's last day is the day before end_day.
	if got, _ := st.CalendarEntries(ctx, a.ID, now.AddDate(0, 0, 3), now.AddDate(0, 0, 4), day(3), day(3)); len(got) != 0 {
		t.Fatalf("past the all-day end: %+v", got)
	}
	if got, _ := st.CalendarEntries(ctx, b.ID, now, now.AddDate(0, 0, 7), day(0), day(7)); len(got) != 0 {
		t.Fatalf("another account sees %+v", got)
	}
	// Switched off, a calendar's events are not read; replacing them clears the old ones.
	if acc, err := st.SetCalendarSourceEnabled(ctx, a.ID, home, false); err != nil || acc != id {
		t.Fatalf("switch off: %d %v", acc, err)
	}
	if _, err := st.SetCalendarSourceEnabled(ctx, b.ID, work, false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another account switches it: %v", err)
	}
	if got, _ := st.CalendarEntries(ctx, a.ID, now, now.AddDate(0, 0, 7), day(0), day(7)); len(got) != 1 {
		t.Fatalf("with home off: %+v", got)
	}
	// A rediscovery keeps the switch and drops the calendar that went away.
	if err := st.SetCalendarSources(ctx, id, []CalendarSource{{Href: "/cal/home/", Name: "Home again"}}); err != nil {
		t.Fatal(err)
	}
	srcs, _ = st.CalendarSources(ctx, id)
	if len(srcs) != 1 || srcs[0].Name != "Home again" || srcs[0].Enabled || srcs[0].Events != 1 {
		t.Fatalf("after rediscovery %+v", srcs)
	}
	if err := st.MarkCalendarSync(ctx, id, errors.New("401 Unauthorized")); err != nil {
		t.Fatal(err)
	}
	acc, _ := st.CalendarAccount(ctx, a.ID, id)
	if acc.Error != "401 Unauthorized" || !acc.OKAt.IsZero() || !acc.SyncedAt.Equal(now) {
		t.Fatalf("after a failure %+v", acc)
	}
	_ = st.MarkCalendarSync(ctx, id, nil)
	acc, _ = st.CalendarAccount(ctx, a.ID, id)
	if acc.Error != "" || !acc.OKAt.Equal(now) {
		t.Fatalf("after a good fetch %+v", acc)
	}
	if err := st.DeleteCalendarAccount(ctx, b.ID, id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another account deletes it: %v", err)
	}
	if err := st.DeleteCalendarAccount(ctx, a.ID, id); err != nil {
		t.Fatal(err)
	}
	var n int
	_ = st.db.R.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM calendar_sources) + (SELECT COUNT(*) FROM calendar_events)`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d rows left after the delete", n)
	}
}

// TestCalendarObjects: an occurrence keeps the object it came from, whether it is part of a
// series and whether its calendar is read-only; looking one up by its object checks the owner.
func TestCalendarObjects(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	now := time.Now().Truncate(time.Second)
	a := person(t, st, "a@example.invalid")
	b := person(t, st, "b@example.invalid")
	id, _ := st.AddCalendarAccount(ctx, CalendarAccount{UserID: a.ID, URL: "https://dav.example.invalid/", Username: "a", Secret: []byte{1}})
	_ = st.SetCalendarSources(ctx, id, []CalendarSource{{Href: "/c/home/", Name: "Home"}, {Href: "/c/birthdays/", Name: "Birthdays", ReadOnly: true}})
	srcs, _ := st.CalendarSources(ctx, id)
	if srcs[0].Name != "Birthdays" || !srcs[0].ReadOnly || srcs[1].ReadOnly {
		t.Fatalf("sources %+v", srcs)
	}
	home := srcs[1].ID
	if err := st.ReplaceCalendarEvents(ctx, home, []CalendarEntry{
		{UID: "x", Title: "Weekly", Start: now.Add(time.Hour), End: now.Add(2 * time.Hour), Href: "/c/home/x.ics", ETag: `"e1"`, Recurring: true},
		{UID: "y", Title: "Once", Start: now.Add(3 * time.Hour), End: now.Add(4 * time.Hour), Href: "/c/home/y.ics", ETag: `"e2"`},
	}); err != nil {
		t.Fatal(err)
	}
	e, err := st.CalendarEntryByHref(ctx, a.ID, home, "/c/home/y.ics")
	if err != nil || e.Title != "Once" || e.ETag != `"e2"` || e.Recurring || e.ReadOnly || e.SourceID != home {
		t.Fatalf("by href %+v %v", e, err)
	}
	if e, _ := st.CalendarEntryByHref(ctx, a.ID, home, "/c/home/x.ics"); !e.Recurring {
		t.Fatalf("series %+v", e)
	}
	if _, err := st.CalendarEntryByHref(ctx, b.ID, home, "/c/home/y.ics"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another account: %v", err)
	}
	if _, err := st.CalendarEntryByHref(ctx, a.ID, home, "/c/home/z.ics"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no such object: %v", err)
	}
	if c, err := st.CalendarSourceOf(ctx, a.ID, home); err != nil || c.Href != "/c/home/" || c.AccountID != id {
		t.Fatalf("source %+v %v", c, err)
	}
	if _, err := st.CalendarSourceOf(ctx, b.ID, home); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another account's source: %v", err)
	}
}
