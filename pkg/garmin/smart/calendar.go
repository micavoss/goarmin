// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package smart

import (
	"sort"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/encoding/protowire"
)

// Calendar (Smart field 1, gdi_calendar; docs/protocol/10): the watch asks the host for the
// events of a date range (CalendarEventsRequest) and the host answers with a
// CalendarEventsResponse under the request's id. Dates are Unix seconds. The host never pushes
// events.

// CalendarService fields.
const (
	calEventsRequest  = 1
	calEventsResponse = 2
)

// CalendarEventsResponse status values.
const (
	CalendarStatusUnknown = 0
	CalendarStatusOK      = 1
)

// CalendarRequest is what the watch asks for: events from Start to End (Unix seconds), at most
// MaxEvents, with the fields it wants and the longest string it shows for each (0: no limit was
// sent).
type CalendarRequest struct {
	Start, End                     uint64
	Title, Location, Description   bool
	AllDay                         bool
	MaxTitle, MaxLocation, MaxDesc uint32
	MaxEvents                      uint32
}

// CalendarEvent is one event as the watch gets it: Start and End are Unix seconds; an all-day
// event starts at local midnight and ends that many days later.
type CalendarEvent struct {
	Title, Location, Description string
	Start, End                   uint64
	AllDay                       bool
}

// ParseCalendarEventsRequest reads a CalendarEventsRequest; ok is false for anything else. The
// defaults are the schema's: title, location and the start date on, the rest off, 100 events.
func ParseCalendarEventsRequest(env Envelope) (req CalendarRequest, ok bool, err error) {
	if env.Service != ServiceCalendar {
		return req, false, nil
	}
	req = CalendarRequest{Title: true, Location: true, MaxEvents: 100}
	err = walk("CalendarService", env.Payload, nil, func(f *field) (bool, error) {
		if f.num != calEventsRequest || f.typ != protowire.BytesType {
			return false, nil
		}
		ok = true
		return true, walk("CalendarEventsRequest", f.data, nil, func(g *field) (bool, error) {
			if g.typ != protowire.VarintType {
				return false, nil
			}
			switch g.num {
			case 1:
				req.Start = g.u
			case 2:
				req.End = g.u
			case 3, 7, 8, 10: // organizer, start and end date, organizer length: start and end always go, no organizer
			case 4:
				req.Title = g.u != 0
			case 5:
				req.Location = g.u != 0
			case 6:
				req.Description = g.u != 0
			case 9:
				req.AllDay = g.u != 0
			case 11:
				req.MaxTitle = uint32(g.u)
			case 12:
				req.MaxLocation = uint32(g.u)
			case 13:
				req.MaxDesc = uint32(g.u)
			case 14:
				req.MaxEvents = uint32(g.u)
			default:
				return false, nil
			}
			return true, nil
		})
	})
	return req, ok, err
}

// cut shortens s to at most max bytes of UTF-8 without splitting a character; max 0 keeps s.
func cut(s string, max uint32) string {
	if max == 0 || uint32(len(s)) <= max {
		return s
	}
	b := s[:max]
	for len(b) > 0 && !utf8.ValidString(b) {
		b = b[:len(b)-1]
	}
	return b
}

// FenixCalendarRequest is the request a Fenix 8 sends (Garmin Connect captures): the 7 days
// from now, 16 events, every field, titles 34, locations 68, descriptions 127 bytes. The
// dashboard's preview shows what the watch gets with it.
func FenixCalendarRequest(now time.Time) CalendarRequest {
	return CalendarRequest{Start: uint64(now.Unix()), End: uint64(now.Add(7 * 24 * time.Hour).Unix()), Title: true, Location: true,
		Description: true, AllDay: true, MaxTitle: 34, MaxLocation: 68, MaxDesc: 127, MaxEvents: 16}
}

// SelectCalendarEvents is what the watch gets for req: the events that overlap the asked range,
// soonest first (all-day before timed at the same start), at most MaxEvents, all-day ones only
// if asked for, each string cut to the watch's limit and the fields it did not ask for empty.
func SelectCalendarEvents(req CalendarRequest, events []CalendarEvent) []CalendarEvent {
	in := make([]CalendarEvent, 0, len(events))
	for _, e := range events {
		if e.End < req.Start || (req.End != 0 && e.Start > req.End) {
			continue
		}
		if e.AllDay && !req.AllDay {
			continue
		}
		e.Title = cut(e.Title, req.MaxTitle)
		if req.Location {
			e.Location = cut(e.Location, req.MaxLocation)
		} else {
			e.Location = ""
		}
		if req.Description {
			e.Description = cut(e.Description, req.MaxDesc)
		} else {
			e.Description = ""
		}
		in = append(in, e)
	}
	sort.SliceStable(in, func(i, j int) bool {
		if in[i].Start != in[j].Start {
			return in[i].Start < in[j].Start
		}
		return in[i].AllDay && !in[j].AllDay
	})
	if req.MaxEvents > 0 && uint32(len(in)) > req.MaxEvents {
		in = in[:req.MaxEvents]
	}
	return in
}

// CalendarEventsReply builds the Smart answer to req from events, and says how many it sent:
// status OK and SelectCalendarEvents. Title, start, end and all_day are always set, as Garmin
// Connect and Gadgetbridge do; location and description only when asked for.
func CalendarEventsReply(req CalendarRequest, events []CalendarEvent) (reply []byte, sent int) {
	in := SelectCalendarEvents(req, events)
	resp := encVarint(nil, 1, CalendarStatusOK)
	for _, e := range in {
		ev := encLen(nil, 2, []byte(e.Title))
		if req.Location {
			ev = encLen(ev, 3, []byte(e.Location))
		}
		if req.Description {
			ev = encLen(ev, 4, []byte(e.Description))
		}
		ev = encVarint(ev, 5, e.Start)
		ev = encVarint(ev, 6, e.End)
		allDay := uint64(0)
		if e.AllDay {
			allDay = 1
		}
		ev = encVarint(ev, 7, allDay)
		resp = encLen(resp, 2, ev)
	}
	return Envelope{Service: ServiceCalendar, Payload: encLen(nil, calEventsResponse, resp)}.Marshal(), len(in)
}

// CalendarUnknownReply answers any other calendar message: a CalendarEventsResponse with status
// UNKNOWN_RESPONSE_STATUS, as Gadgetbridge does.
func CalendarUnknownReply() []byte {
	return Envelope{Service: ServiceCalendar,
		Payload: encLen(nil, calEventsResponse, encVarint(nil, 1, CalendarStatusUnknown))}.Marshal()
}
