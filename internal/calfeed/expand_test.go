// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package calfeed

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-ical"
)

func berlin(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip("no tzdata:", err)
	}
	return loc
}

// ics builds an iCalendar text from VEVENT bodies (lines without BEGIN/END).
func ics(t *testing.T, events ...string) *ical.Calendar {
	t.Helper()
	var b strings.Builder
	b.WriteString("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//test//test//EN\r\n")
	for _, e := range events {
		b.WriteString("BEGIN:VEVENT\r\n")
		for _, l := range strings.Split(strings.TrimSpace(e), "\n") {
			b.WriteString(strings.TrimSpace(l) + "\r\n")
		}
		b.WriteString("END:VEVENT\r\n")
	}
	b.WriteString("END:VCALENDAR\r\n")
	cal, err := ical.NewDecoder(strings.NewReader(b.String())).Decode()
	if err != nil {
		t.Fatal(err)
	}
	return cal
}

const local = "20060102T150405"
const date = "20060102"

// minute is a time to the minute (time.DateTime without seconds).
var minute = time.DateTime[:len(time.DateTime)-3]

// TestExpand: a weekly series with an exception and a moved instance, an all-day event over two
// days, a cancelled event, an Outlook zone name, an all-day series and an event outside the
// window; all dates come from the clock.
func TestExpand(t *testing.T) {
	loc := berlin(t)
	now := time.Now().In(loc)
	base := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	at := func(days, hour int) time.Time {
		return time.Date(base.Year(), base.Month(), base.Day()+days, hour, 0, 0, 0, loc)
	}
	stamp := "DTSTAMP:" + now.UTC().Format("20060102T150405Z")
	cal := ics(t,
		`UID:weekly
		`+stamp+`
		SUMMARY:Choir
		LOCATION:Town hall
		DTSTART;TZID=Europe/Berlin:`+at(-21, 9).Format(local)+`
		DTEND;TZID=Europe/Berlin:`+at(-21, 10).Format(local)+`
		RRULE:FREQ=WEEKLY
		EXDATE;TZID=Europe/Berlin:`+at(7, 9).Format(local),
		`UID:weekly
		`+stamp+`
		RECURRENCE-ID;TZID=Europe/Berlin:`+at(14, 9).Format(local)+`
		SUMMARY:Choir (moved)
		DTSTART;TZID=Europe/Berlin:`+at(14, 11).Format(local)+`
		DTEND;TZID=Europe/Berlin:`+at(14, 12).Format(local),
		`UID:trip
		`+stamp+`
		SUMMARY:Trip
		DTSTART;VALUE=DATE:`+at(3, 0).Format(date)+`
		DTEND;VALUE=DATE:`+at(5, 0).Format(date),
		`UID:off
		`+stamp+`
		SUMMARY:Called off
		STATUS:CANCELLED
		DTSTART:`+at(2, 8).UTC().Format("20060102T150405Z")+`
		DTEND:`+at(2, 9).UTC().Format("20060102T150405Z"),
		`UID:outlook
		`+stamp+`
		SUMMARY:Review
		DTSTART;TZID="W. Europe Standard Time":`+at(1, 15).Format(local)+`
		DURATION:PT30M`,
		`UID:fair
		`+stamp+`
		SUMMARY:Fair
		DTSTART;VALUE=DATE:`+at(8, 0).Format(date)+`
		RRULE:FREQ=DAILY;COUNT=3`,
		`UID:later
		`+stamp+`
		SUMMARY:Next year
		DTSTART:`+at(200, 9).UTC().Format("20060102T150405Z")+`
		DTEND:`+at(200, 10).UTC().Format("20060102T150405Z"),
	)
	got := Expand(cal, base, at(28, 0), loc)
	var lines []string
	for _, e := range got {
		if e.AllDay {
			lines = append(lines, e.Title+" "+e.StartDay+".."+e.EndDay)
		} else {
			lines = append(lines, e.Title+" "+e.Start.In(loc).Format(minute)+"-"+e.End.In(loc).Format("15:04"))
		}
	}
	d := func(days int) string { return at(days, 0).Format(time.DateOnly) }
	h := func(days, hour, endHour, endMin int) string {
		return at(days, hour).Format(minute) + "-" + fmt.Sprintf("%02d:%02d", endHour, endMin)
	}
	want := []string{
		"Choir " + h(0, 9, 10, 0),
		"Review " + h(1, 15, 15, 30),
		"Trip " + d(3) + ".." + d(5),
		"Fair " + d(8) + ".." + d(9),
		"Fair " + d(9) + ".." + d(10),
		"Fair " + d(10) + ".." + d(11),
		"Choir (moved) " + h(14, 11, 12, 0),
		"Choir " + h(21, 9, 10, 0),
	}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got\n%s\nwant\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
	if got[0].Location != "Town hall" || got[0].UID != "weekly" || !got[0].Recurring || got[1].Recurring {
		t.Fatalf("first %+v, second %+v", got[0], got[1])
	}
	for _, e := range got {
		if want := e.UID == "weekly" || e.UID == "fair"; e.Recurring != want {
			t.Fatalf("%s recurring %v", e.Title, e.Recurring)
		}
	}
	// An occurrence that began before the window and runs into it counts.
	got = Expand(cal, at(4, 12), at(4, 13), loc)
	if len(got) != 1 || got[0].Title != "Trip" {
		t.Fatalf("inside the trip: %+v", got)
	}
}
