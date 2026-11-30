// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

// Package calfeed reads the user's own calendars over CalDAV (docs/data.md "Calendars"): it
// finds an account's calendars, fetches their events of a window around now, expands
// recurring ones, and keeps them in the store for goarmin's Calendar page and the watch
// (docs/protocol/10). A refresher fetches every account every 15 minutes.
package calfeed

import (
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/emersion/go-ical"
	"github.com/teambition/rrule-go"

	"github.com/micavoss/goarmin/internal/store"
)

// MaxText bounds a stored title, location or description (bytes); the watch shows far less.
const MaxText = 2000

// maxPerSeries bounds the occurrences one recurring event yields in a window.
const maxPerSeries = 1000

func clip(s string) string {
	s = strings.TrimSpace(s)
	if len(s) <= MaxText {
		return s
	}
	b := s[:MaxText]
	for len(b) > 0 && !utf8.ValidString(b) {
		b = b[:len(b)-1]
	}
	return b
}

// isDate reports whether a DTSTART-like property holds a date, not a date-time.
func isDate(p *ical.Prop) bool {
	if p.ValueType() == ical.ValueDate {
		return true
	}
	return p.ValueType() == ical.ValueDefault && len(strings.TrimSpace(p.Value)) == len("20060102")
}

// zoneOf is the zone a property's floating or TZID time is in: its TZID if Go knows it, else
// loc (a TZID such as Outlook's "W. Europe Standard Time" is no IANA name).
func zoneOf(p *ical.Prop, loc *time.Location) *time.Location {
	if tzid := p.Params.Get(ical.PropTimezoneID); tzid != "" {
		if z, err := time.LoadLocation(strings.Trim(tzid, `"`)); err == nil {
			return z
		}
	}
	return loc
}

// parseOne reads one date or date-time value of p: dates at midnight in loc, UTC times as UTC,
// others in their TZID's zone or loc.
func parseOne(p *ical.Prop, v string, loc *time.Location) (time.Time, bool, error) {
	v = strings.TrimSpace(v)
	if p.ValueType() == ical.ValueDate || (p.ValueType() == ical.ValueDefault && len(v) == len("20060102")) {
		t, err := time.ParseInLocation("20060102", v, loc)
		return t, true, err
	}
	if strings.HasSuffix(v, "Z") {
		t, err := time.ParseInLocation("20060102T150405Z", v, time.UTC)
		return t, false, err
	}
	t, err := time.ParseInLocation("20060102T150405", v, zoneOf(p, loc))
	return t, false, err
}

// times reads every value of p (EXDATE and RDATE may list several, comma-separated).
func times(p *ical.Prop, loc *time.Location) []time.Time {
	var out []time.Time
	for _, v := range strings.Split(p.Value, ",") {
		if t, _, err := parseOne(p, v, loc); err == nil {
			out = append(out, t)
		}
	}
	return out
}

func text(c *ical.Component, name string) string {
	t, err := c.Props.Text(name)
	if err != nil {
		if p := c.Props.Get(name); p != nil {
			return clip(p.Value)
		}
		return ""
	}
	return clip(t)
}

func cancelled(c *ical.Component) bool {
	p := c.Props.Get(ical.PropStatus)
	return p != nil && strings.EqualFold(strings.TrimSpace(p.Value), "CANCELLED")
}

// span is one VEVENT's own start, length and kind.
type span struct {
	start  time.Time
	allDay bool
	days   int           // an all-day event's length in days
	dur    time.Duration // a timed event's length
}

func spanOf(c *ical.Component, loc *time.Location) (span, bool) {
	sp := c.Props.Get(ical.PropDateTimeStart)
	if sp == nil {
		return span{}, false
	}
	start, allDay, err := parseOne(sp, sp.Value, loc)
	if err != nil {
		return span{}, false
	}
	s := span{start: start, allDay: allDay}
	var end time.Time
	if ep := c.Props.Get(ical.PropDateTimeEnd); ep != nil {
		end, _, err = parseOne(ep, ep.Value, loc)
		if err != nil {
			end = time.Time{}
		}
	} else if dp := c.Props.Get(ical.PropDuration); dp != nil {
		if d, err := dp.Duration(); err == nil {
			end = start.Add(d)
		}
	}
	if allDay {
		s.days = 1
		if !end.IsZero() {
			// Count calendar days in loc, so a DST change in between does not shorten it.
			sy, sm, sd := start.Date()
			ey, em, ed := end.In(loc).Date()
			n := int(time.Date(ey, em, ed, 0, 0, 0, 0, time.UTC).Sub(time.Date(sy, sm, sd, 0, 0, 0, 0, time.UTC)) / (24 * time.Hour))
			if n > 1 {
				s.days = n
			}
		}
		return s, true
	}
	if !end.IsZero() && end.After(start) {
		s.dur = end.Sub(start)
	}
	return s, true
}

// entry is one occurrence starting at at.
func entry(c *ical.Component, uid string, sp span, at time.Time, loc *time.Location) store.CalendarEntry {
	e := store.CalendarEntry{UID: uid, AllDay: sp.allDay, Title: text(c, ical.PropSummary),
		Location: text(c, ical.PropLocation), Description: text(c, ical.PropDescription)}
	if e.Title == "" {
		e.Title = "(no title)"
	}
	if sp.allDay {
		y, m, d := at.In(loc).Date()
		first := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
		e.StartDay, e.EndDay = first.Format(time.DateOnly), first.AddDate(0, 0, sp.days).Format(time.DateOnly)
		return e
	}
	e.Start, e.End = at, at.Add(sp.dur)
	return e
}

// overlaps reports whether e touches [from, to): an all-day one by its days in loc.
func overlaps(e store.CalendarEntry, from, to time.Time, loc *time.Location) bool {
	if !e.AllDay {
		if e.End.Equal(e.Start) {
			return !e.Start.Before(from) && e.Start.Before(to)
		}
		return e.End.After(from) && e.Start.Before(to)
	}
	first, err1 := time.ParseInLocation(time.DateOnly, e.StartDay, loc)
	end, err2 := time.ParseInLocation(time.DateOnly, e.EndDay, loc)
	return err1 == nil && err2 == nil && end.After(from) && first.Before(to)
}

// recurrence builds the set of a recurring VEVENT's starts, or nil if it does not recur.
func recurrence(c *ical.Component, sp span, loc *time.Location) *rrule.Set {
	rp := c.Props.Get(ical.PropRecurrenceRule)
	rdates := c.Props.Values(ical.PropRecurrenceDates)
	if rp == nil && len(rdates) == 0 {
		return nil
	}
	set := &rrule.Set{}
	if rp != nil {
		opt, err := rrule.StrToROptionInLocation(rp.Value, sp.start.Location())
		if err != nil {
			return nil
		}
		opt.Dtstart = sp.start
		r, err := rrule.NewRRule(*opt)
		if err != nil {
			return nil
		}
		set.RRule(r)
	}
	set.DTStart(sp.start)
	set.RDate(sp.start)
	for i := range rdates {
		for _, t := range times(&rdates[i], loc) {
			set.RDate(t)
		}
	}
	exdates := c.Props.Values(ical.PropExceptionDates)
	for i := range exdates {
		for _, t := range times(&exdates[i], loc) {
			if sp.allDay { // an all-day series' exception date is that day's midnight
				y, m, d := t.In(loc).Date()
				t = time.Date(y, m, d, 0, 0, 0, 0, sp.start.Location())
			}
			set.ExDate(t)
		}
	}
	return set
}

// Expand returns the occurrences of cal's events that overlap [from, to). Floating times and
// dates are in loc. A recurring event yields one entry per occurrence (RRULE, RDATE, EXDATE);
// an instance moved or changed on its own (RECURRENCE-ID) replaces its occurrence; cancelled
// events and instances are left out.
func Expand(cal *ical.Calendar, from, to time.Time, loc *time.Location) []store.CalendarEntry {
	if cal == nil {
		return nil
	}
	if loc == nil {
		loc = time.UTC
	}
	masters := map[string]*ical.Component{}
	overrides := map[string][]*ical.Component{}
	var order []string
	for _, c := range cal.Children {
		if c.Name != ical.CompEvent {
			continue
		}
		uid := ""
		if p := c.Props.Get(ical.PropUID); p != nil {
			uid = strings.TrimSpace(p.Value)
		}
		if c.Props.Get(ical.PropRecurrenceID) != nil {
			overrides[uid] = append(overrides[uid], c)
			continue
		}
		if _, ok := masters[uid]; !ok {
			order = append(order, uid)
		}
		masters[uid] = c
	}
	var out []store.CalendarEntry
	add := func(e store.CalendarEntry) {
		if overlaps(e, from, to, loc) {
			out = append(out, e)
		}
	}
	for _, uid := range order {
		m := masters[uid]
		if cancelled(m) {
			continue
		}
		sp, ok := spanOf(m, loc)
		if !ok {
			continue
		}
		set := recurrence(m, sp, loc)
		if set == nil {
			e := entry(m, uid, sp, sp.start, loc)
			e.Recurring = len(overrides[uid]) > 0
			add(e)
			continue
		}
		moved := map[int64]bool{}
		for _, o := range overrides[uid] {
			for _, t := range times(o.Props.Get(ical.PropRecurrenceID), loc) {
				moved[t.Unix()] = true
			}
		}
		// Look back by the event's length, so an occurrence that began before from but runs
		// into the window counts.
		back := sp.dur + time.Duration(sp.days)*24*time.Hour
		for i, at := range set.Between(from.Add(-back), to, true) {
			if i >= maxPerSeries {
				break
			}
			if moved[at.Unix()] {
				continue
			}
			e := entry(m, uid, sp, at, loc)
			e.Recurring = true
			add(e)
		}
	}
	for uid, list := range overrides {
		for _, o := range list {
			if cancelled(o) {
				continue
			}
			sp, ok := spanOf(o, loc)
			if !ok {
				continue
			}
			e := entry(o, uid, sp, sp.start, loc)
			e.Recurring = true
			add(e)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return sortKey(out[i], loc).Before(sortKey(out[j], loc)) })
	return out
}

func sortKey(e store.CalendarEntry, loc *time.Location) time.Time {
	if e.AllDay {
		t, _ := time.ParseInLocation(time.DateOnly, e.StartDay, loc)
		return t
	}
	return e.Start
}
