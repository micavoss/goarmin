// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package calfeed

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/micavoss/goarmin/internal/calfeed/caltest"
	"github.com/micavoss/goarmin/internal/sealed"
	"github.com/micavoss/goarmin/internal/store"
)

// object is one iCalendar text with one event at start, lasting an hour.
func object(uid, title string, start time.Time) string {
	return strings.Join([]string{"BEGIN:VCALENDAR", "VERSION:2.0", "PRODID:-//test//test//EN", "BEGIN:VEVENT",
		"UID:" + uid, "DTSTAMP:" + start.UTC().Format("20060102T150405Z"), "SUMMARY:" + title,
		"DTSTART:" + start.UTC().Format("20060102T150405Z"), "DTEND:" + start.Add(time.Hour).UTC().Format("20060102T150405Z"),
		"END:VEVENT", "END:VCALENDAR", ""}, "\r\n")
}

func refreshEnv(t *testing.T) (*store.Store, *Refresher, store.User) {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "goarmin.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	u, err := st.ClaimSetup(ctx, "a@example.invalid", "", "x")
	if err != nil {
		t.Fatal(err)
	}
	box, err := sealed.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return st, New(Options{Store: st, Box: box}), u
}

// TestRefresh: discovery lists the calendars with their colours, a fetch stores each calendar's
// events of the window, a calendar switched off is not fetched, one taken away is dropped, and a
// wrong password is a clear error that keeps the events.
func TestRefresh(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	srv := caltest.Start(t, "anna", "app-pass", []string{"work", "home"}, map[string]caltest.Calendar{
		"work": {Name: "Work", Color: "#3366FFFF", Objects: []string{object("w1", "Standup", now.Add(3*time.Hour)), object("w2", "Far", now.AddDate(1, 0, 0))}},
		"home": {Name: "Home", Objects: []string{object("h1", "Dinner", now.Add(30*time.Hour))}},
	})
	st, r, u := refreshEnv(t)

	if _, err := r.Connect(ctx, Account{URL: srv.URL, Username: "anna", Password: "wrong"}); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("wrong password: %v", err)
	}
	cals, err := r.Connect(ctx, Account{URL: srv.URL, Username: "anna", Password: "app-pass"})
	if err != nil || len(cals) != 2 || cals[0].Name != "Work" || cals[0].Color != "#3366ff" || cals[1].Href != "/u/calendars/home/" {
		t.Fatalf("calendars %+v %v", cals, err)
	}
	id, err := st.AddCalendarAccount(ctx, store.CalendarAccount{UserID: u.ID, URL: srv.URL, Username: "anna", Secret: r.Seal("app-pass")})
	if err != nil {
		t.Fatal(err)
	}
	acct, _ := st.CalendarAccount(ctx, u.ID, id)
	if err := r.Refresh(ctx, acct); err != nil {
		t.Fatal(err)
	}
	got, _ := st.CalendarEntries(ctx, u.ID, now, now.AddDate(0, 0, 7), now.Format(time.DateOnly), now.AddDate(0, 0, 7).Format(time.DateOnly))
	if len(got) != 2 || got[0].Title != "Standup" || got[0].Color != "#3366ff" || got[1].Title != "Dinner" {
		t.Fatalf("entries %+v", got)
	}
	acct, _ = st.CalendarAccount(ctx, u.ID, id)
	if acct.Error != "" || acct.OKAt.IsZero() {
		t.Fatalf("account after a good fetch %+v", acct)
	}

	// Home switched off keeps its stored events out of reads; work is taken away on the server.
	srcs, _ := st.CalendarSources(ctx, id)
	for _, s := range srcs {
		if s.Name == "Home" {
			_, _ = st.SetCalendarSourceEnabled(ctx, u.ID, s.ID, false)
		}
	}
	srv.Remove("work")
	if err := r.Refresh(ctx, acct); err != nil {
		t.Fatal(err)
	}
	srcs, _ = st.CalendarSources(ctx, id)
	if len(srcs) != 1 || srcs[0].Name != "Home" || srcs[0].Enabled {
		t.Fatalf("sources %+v", srcs)
	}

	// A changed password on the server: the error is kept, the events stay.
	_, _ = st.SetCalendarSourceEnabled(ctx, u.ID, srcs[0].ID, true)
	acct.Secret = r.Seal("old-pass")
	if err := r.Refresh(ctx, acct); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("refresh with a wrong password: %v", err)
	}
	acct, _ = st.CalendarAccount(ctx, u.ID, id)
	if !strings.Contains(acct.Error, "app password") {
		t.Fatalf("account error %q", acct.Error)
	}
	if got, _ := st.CalendarEntries(ctx, u.ID, now, now.AddDate(0, 0, 7), now.Format(time.DateOnly), now.AddDate(0, 0, 7).Format(time.DateOnly)); len(got) != 1 {
		t.Fatalf("events after a failed fetch: %+v", got)
	}
	// A secret sealed with another key asks for the password again.
	other, _ := sealed.Open(t.TempDir())
	acct.Secret = other.Seal("app-pass")
	if err := r.Refresh(ctx, acct); err != ErrSecret {
		t.Fatalf("foreign secret: %v", err)
	}
}

func TestCheckURL(t *testing.T) {
	for in, ok := range map[string]bool{
		"https://cloud.example.invalid/remote.php/dav": true,
		" http://10.0.0.5:5232/ ":                      true,
		"ftp://cloud.example.invalid/":                 false,
		"https://anna:secret@cloud.example.invalid/":   false,
		"cloud.example.invalid/remote.php/dav":         true,
		"":                                             false,
	} {
		if _, err := CheckURL(in); (err == nil) != ok {
			t.Errorf("%q: %v", in, err)
		}
	}
}
