// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package calfeed

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/micavoss/goarmin/internal/calfeed/caltest"
)

func unfold(s string) string { return strings.ReplaceAll(s, "\r\n ", "") }

// TestWrite: a new event lands on the server with a fresh UID; an edit keeps the object's alarm,
// attendee and zone and counts SEQUENCE up; a change made on the server meanwhile is a
// conflict; a repeating event and a read-only calendar are refused; a delete removes it.
func TestWrite(t *testing.T) {
	ctx := context.Background()
	loc := berlin(t)
	now := time.Now()
	start := now.Add(26 * time.Hour).Truncate(time.Minute)
	at := func(d time.Duration) string { return start.Add(d).In(loc).Format(local) }
	srv := caltest.Start(t, "anna", "app-pass", []string{"home", "birthdays"}, map[string]caltest.Calendar{
		"home": {Name: "Home", Objects: []string{
			strings.Join([]string{"BEGIN:VCALENDAR", "VERSION:2.0", "PRODID:-//other//other//EN", "BEGIN:VEVENT", "UID:kept-uid",
				"DTSTAMP:" + utc(now), "SEQUENCE:2", "SUMMARY:Dentist", "ATTENDEE;CN=Dr Who:mailto:dr@example.invalid",
				"DTSTART;TZID=Europe/Berlin:" + at(0), "DTEND;TZID=Europe/Berlin:" + at(time.Hour),
				"BEGIN:VALARM", "ACTION:DISPLAY", "TRIGGER:-PT30M", "DESCRIPTION:Reminder", "END:VALARM",
				"END:VEVENT", "END:VCALENDAR", ""}, "\r\n"),
			strings.Join([]string{"BEGIN:VCALENDAR", "VERSION:2.0", "PRODID:-//other//other//EN", "BEGIN:VEVENT", "UID:series",
				"DTSTAMP:" + utc(now), "SUMMARY:Choir", "DTSTART:" + utc(start), "DTEND:" + utc(start.Add(time.Hour)), "RRULE:FREQ=WEEKLY",
				"END:VEVENT", "END:VCALENDAR", ""}, "\r\n"),
		}},
		"birthdays": {Name: "Birthdays", ReadOnly: true},
	})
	acct := Account{URL: srv.URL, Username: "anna", Password: "app-pass"}

	// Create.
	d := Draft{Title: "Run club, 10 km", Location: "Park; north gate", Start: start.Add(3 * time.Hour), End: start.Add(4 * time.Hour)}
	href, err := Create(ctx, acct, nil, "/u/calendars/home/", d, now)
	if err != nil {
		t.Fatal(err)
	}
	text, _, ok := srv.Object(href)
	text = unfold(text)
	if !ok || !strings.Contains(text, `SUMMARY:Run club\, 10 km`) || !strings.Contains(text, `LOCATION:Park\; north gate`) ||
		!strings.Contains(text, "DTSTART:"+utc(d.Start)) || !strings.Contains(text, "SEQUENCE:0") {
		t.Fatalf("created %s:\n%s", href, text)
	}
	uid := strings.TrimSuffix(href[strings.LastIndex(href, "/")+1:], ".ics")
	if !strings.Contains(text, "UID:"+uid) || len(uid) != 36 {
		t.Fatalf("uid %q in\n%s", uid, text)
	}
	day := start.In(loc).Format(time.DateOnly)
	allDay := Draft{Title: "Trip", AllDay: true, FirstDay: day, EndDay: start.In(loc).AddDate(0, 0, 2).Format(time.DateOnly)}
	h2, err := Create(ctx, acct, nil, "/u/calendars/home/", allDay, now)
	if err != nil {
		t.Fatal(err)
	}
	if text, _, _ := srv.Object(h2); !strings.Contains(text, "DTSTART;VALUE=DATE:"+strings.ReplaceAll(day, "-", "")) {
		t.Fatalf("all-day:\n%s", text)
	}

	// Update keeps what goarmin does not show.
	entries, err := Fetch(ctx, acct, nil, "/u/calendars/home/", now, now.AddDate(0, 0, 7), loc)
	if err != nil {
		t.Fatal(err)
	}
	var dentist, choir struct{ href, etag string }
	for _, e := range entries {
		switch e.Title {
		case "Dentist":
			dentist.href, dentist.etag = e.Href, e.ETag
			if e.Recurring {
				t.Fatal("a single event counts as repeating")
			}
		case "Choir":
			choir.href, choir.etag = e.Href, e.ETag
		}
	}
	if dentist.href == "" || dentist.etag == "" || choir.href == "" {
		t.Fatalf("entries %+v", entries)
	}
	moved := Change{Times: &Draft{Start: start.Add(2 * time.Hour), End: start.Add(150 * time.Minute)}}
	if err := Update(ctx, acct, nil, dentist.href, dentist.etag, moved, now); err != nil {
		t.Fatal(err)
	}
	text, newTag, _ := srv.Object(dentist.href)
	text = unfold(text)
	for _, want := range []string{"UID:kept-uid", "SEQUENCE:3", "SUMMARY:Dentist", "ATTENDEE;CN=Dr Who:mailto:dr@example.invalid", "TRIGGER:-PT30M",
		"DTSTART;TZID=Europe/Berlin:" + at(2*time.Hour), "DTEND;TZID=Europe/Berlin:" + at(150*time.Minute)} {
		if !strings.Contains(text, want) {
			t.Fatalf("after the edit, %q is missing:\n%s", want, text)
		}
	}
	// The ETag goarmin had is stale now: a second edit with it is a conflict, and so is one
	// after a change on the server.
	if err := Update(ctx, acct, nil, dentist.href, dentist.etag, moved, now); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale etag: %v", err)
	}
	srv.Edit(dentist.href, func(s string) string {
		return strings.Replace(s, "SUMMARY:Dentist", "SUMMARY:Dentist (moved by phone)", 1)
	})
	if err := Update(ctx, acct, nil, dentist.href, newTag, moved, now); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed on the server: %v", err)
	}
	title := "Choir"
	if err := Update(ctx, acct, nil, choir.href, choir.etag, Change{Title: &title}, now); !errors.Is(err, ErrRecurring) {
		t.Fatalf("series: %v", err)
	}
	if err := Delete(ctx, acct, nil, choir.href, choir.etag); !errors.Is(err, ErrRecurring) {
		t.Fatalf("delete a series: %v", err)
	}
	if _, err := Create(ctx, acct, nil, "/u/calendars/birthdays/", d, now); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("read-only: %v", err)
	}
	for _, bad := range []Draft{{Title: " ", Start: start, End: start.Add(time.Hour)}, {Title: "x", Start: start, End: start},
		{Title: "x", AllDay: true, FirstDay: day, EndDay: day}, {Title: "x", Start: start, End: start.AddDate(2, 0, 0)}} {
		if _, err := Create(ctx, acct, nil, "/u/calendars/home/", bad, now); !errors.Is(err, ErrDraft) {
			t.Fatalf("draft %+v: %v", bad, err)
		}
	}

	// Delete, with the current ETag; a second delete finds it gone and is fine.
	_, tag, _ := srv.Object(href)
	if err := Delete(ctx, acct, nil, href, tag); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := srv.Object(href); ok {
		t.Fatal("still on the server")
	}
	if err := Delete(ctx, acct, nil, href, tag); err != nil {
		t.Fatalf("delete again: %v", err)
	}
}

func utc(t time.Time) string { return t.UTC().Format("20060102T150405Z") }
