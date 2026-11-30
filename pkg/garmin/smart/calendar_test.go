// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package smart

import (
	"testing"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/encoding/protowire"
)

// fenixCalendarRequest is the request a Fenix 8 sends, field for field as in the Garmin Connect
// captures (the next 7 days, 16 events, titles 34, locations 68, descriptions 127 bytes), for a
// range starting at start.
func fenixCalendarRequest(start int64) Envelope {
	req := cat(vfield(1, uint64(start)), vfield(2, uint64(start+7*86400)),
		vfield(4, 1), vfield(5, 1), vfield(6, 1), vfield(7, 1), vfield(8, 1), vfield(9, 1),
		vfield(11, 34), vfield(12, 68), vfield(13, 127), vfield(14, 16))
	return Envelope{Service: ServiceCalendar, Payload: lfield(1, req)}
}

func TestParseCalendarEventsRequest(t *testing.T) {
	now := time.Now().Unix()
	env := fenixCalendarRequest(now)
	if n := len(env.Marshal()); n != 36 {
		t.Fatalf("the Smart message is %d bytes, Garmin Connect's is 36", n)
	}
	req, ok, err := ParseCalendarEventsRequest(env)
	if err != nil || !ok {
		t.Fatalf("%v %v", ok, err)
	}
	want := CalendarRequest{Start: uint64(now), End: uint64(now + 7*86400), Title: true, Location: true, Description: true,
		AllDay: true, MaxTitle: 34, MaxLocation: 68, MaxDesc: 127, MaxEvents: 16}
	if req != want {
		t.Fatalf("request %+v\nwant    %+v", req, want)
	}
	// The schema's defaults when the watch sends only a range.
	req, ok, _ = ParseCalendarEventsRequest(Envelope{Service: ServiceCalendar, Payload: lfield(1, vfield(1, 1), vfield(2, 2))})
	if !ok || !req.Title || !req.Location || req.Description || req.AllDay || req.MaxEvents != 100 || req.MaxTitle != 0 {
		t.Fatalf("defaults %+v", req)
	}
	if _, ok, _ := ParseCalendarEventsRequest(Envelope{Service: ServiceCalendar, Payload: lfield(3, vfield(1, 1))}); ok {
		t.Fatal("a CalendarRequest was read as a CalendarEventsRequest")
	}
	if _, ok, _ := ParseCalendarEventsRequest(Envelope{Service: ServiceCore, Payload: env.Payload}); ok {
		t.Fatal("another service was read as calendar")
	}
}

type decodedEvent struct {
	title, location, description string
	hasLocation, hasDescription  bool
	start, end                   uint64
	allDay                       bool
}

func decodeCalendarReply(t *testing.T, b []byte) (status uint64, events []decodedEvent) {
	t.Helper()
	num, typ, n := protowire.ConsumeTag(b)
	if num != ServiceCalendar || typ != protowire.BytesType {
		t.Fatalf("not a calendar envelope: %x", b)
	}
	svc, _ := protowire.ConsumeBytes(b[n:])
	err := walk("CalendarService", svc, nil, func(f *field) (bool, error) {
		if f.num != calEventsResponse {
			t.Fatalf("service field %d", f.num)
		}
		return true, walk("CalendarEventsResponse", f.data, nil, func(g *field) (bool, error) {
			switch g.num {
			case 1:
				status = g.u
			case 2:
				var e decodedEvent
				err := walk("CalendarEvent", g.data, nil, func(h *field) (bool, error) {
					switch h.num {
					case 2:
						e.title = string(h.data)
					case 3:
						e.location, e.hasLocation = string(h.data), true
					case 4:
						e.description, e.hasDescription = string(h.data), true
					case 5:
						e.start = h.u
					case 6:
						e.end = h.u
					case 7:
						e.allDay = h.u != 0
					default:
						t.Fatalf("event field %d", h.num)
					}
					return true, nil
				})
				events = append(events, e)
				return true, err
			}
			return true, nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	return status, events
}

func TestCalendarEventsReply(t *testing.T) {
	now := time.Now()
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local).AddDate(0, 0, 2)
	at := func(d time.Duration) uint64 { return uint64(now.Add(d).Unix()) }
	long := "Geburtstag von Jürgen Müller-Lüdenscheidt im Café"
	events := []CalendarEvent{
		{Title: "Dentist", Location: "Main Street 1", Description: "bring the card", Start: at(26 * time.Hour), End: at(27 * time.Hour)},
		{Title: long, Start: uint64(day.Unix()), End: uint64(day.AddDate(0, 0, 1).Unix()), AllDay: true},
		{Title: "Past", Start: at(-48 * time.Hour), End: at(-47 * time.Hour)},
		{Title: "Too late", Start: at(9 * 24 * time.Hour), End: at(9*24*time.Hour + time.Hour)},
		{Title: "Run club", Start: at(2 * time.Hour), End: at(3 * time.Hour)},
	}
	req, _, _ := ParseCalendarEventsRequest(fenixCalendarRequest(now.Unix()))
	if req != FenixCalendarRequest(time.Unix(now.Unix(), 0)) {
		t.Fatalf("FenixCalendarRequest %+v\nparsed %+v", FenixCalendarRequest(now), req)
	}
	status, got := decodeCalendarReply(t, first(CalendarEventsReply(req, events)))
	if status != CalendarStatusOK || len(got) != 3 {
		t.Fatalf("status %d, %d events: %+v", status, len(got), got)
	}
	if got[0].title != "Run club" || got[1].title != "Dentist" || !got[2].allDay {
		t.Fatalf("order %+v", got)
	}
	if d := got[1]; d.location != "Main Street 1" || d.description != "bring the card" || d.start != at(26*time.Hour) || d.end != at(27*time.Hour) {
		t.Fatalf("dentist %+v", d)
	}
	// Cut to 34 bytes of UTF-8 on a character boundary.
	if ti := got[2].title; len(ti) > 34 || !utf8.ValidString(ti) || ti != long[:len(ti)] || len(ti) < 32 {
		t.Fatalf("title %q (%d bytes)", ti, len(ti))
	}
	if got[2].start != uint64(day.Unix()) {
		t.Fatalf("all-day start %d, want local midnight %d", got[2].start, day.Unix())
	}

	// Without location, description and all-day events, and at most one event.
	req.Location, req.Description, req.AllDay, req.MaxEvents = false, false, false, 1
	_, got = decodeCalendarReply(t, first(CalendarEventsReply(req, events)))
	if len(got) != 1 || got[0].title != "Run club" || got[0].hasLocation || got[0].hasDescription {
		t.Fatalf("narrow %+v", got)
	}
	// Nothing to send is still OK.
	status, got = decodeCalendarReply(t, first(CalendarEventsReply(req, nil)))
	if status != CalendarStatusOK || len(got) != 0 {
		t.Fatalf("empty: %d %+v", status, got)
	}
	status, _ = decodeCalendarReply(t, CalendarUnknownReply())
	if status != CalendarStatusUnknown {
		t.Fatalf("unknown reply status %d", status)
	}
}

func first(b []byte, _ int) []byte { return b }
