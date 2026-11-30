// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package calfeed

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/emersion/go-ical"
	"github.com/emersion/go-webdav"
	"github.com/emersion/go-webdav/caldav"
)

// Writing events back (docs/data.md "Calendars"): goarmin adds single events to a calendar and
// changes or deletes single events, always against the ETag it last saw, so a change made in
// the calendar app meanwhile is never overwritten. Everything else in an object (alarms,
// attendees, categories, the UID) stays as it is.

var (
	// ErrConflict: the event changed on the server since goarmin fetched it.
	ErrConflict = errors.New("the event was changed in the calendar meanwhile; here it is as it is now")
	// ErrReadOnly: the calendar does not let the user write to it.
	ErrReadOnly = errors.New("this calendar is read-only")
	// ErrRecurring: a repeating event, which goarmin does not change.
	ErrRecurring = errors.New("a repeating event: change it in your calendar app")
	// ErrGone: the event is no longer on the server.
	ErrGone = errors.New("the event is no longer in the calendar")
	// ErrDraft: the event as given cannot be written.
	ErrDraft = errors.New("calfeed: the event is not complete")
)

// MaxTitle bounds an event's title (characters).
const MaxTitle = 500

// Draft is an event as goarmin writes it: timed (Start, End) or all-day (FirstDay to EndDay,
// exclusive, as dates).
type Draft struct {
	Title, Location, Description string
	AllDay                       bool
	Start, End                   time.Time
	FirstDay, EndDay             string
}

// Check validates d: a title, an end after the start, at most 366 days.
func (d Draft) Check() error {
	if err := checkTitle(d.Title); err != nil {
		return err
	}
	return d.checkTimes()
}

func checkTitle(t string) error {
	if n := utf8.RuneCountInString(strings.TrimSpace(t)); n == 0 || n > MaxTitle {
		return fmt.Errorf("%w: a title of 1 to %d characters", ErrDraft, MaxTitle)
	}
	return nil
}

func (d Draft) checkTimes() error {
	if d.AllDay {
		first, err1 := time.Parse(time.DateOnly, d.FirstDay)
		end, err2 := time.Parse(time.DateOnly, d.EndDay)
		if err1 != nil || err2 != nil || !end.After(first) {
			return fmt.Errorf("%w: an all-day event needs its first day and the day after its last", ErrDraft)
		}
		if end.Sub(first) > 366*24*time.Hour {
			return fmt.Errorf("%w: at most 366 days", ErrDraft)
		}
		return nil
	}
	if d.Start.IsZero() || !d.End.After(d.Start) {
		return fmt.Errorf("%w: the end must come after the start", ErrDraft)
	}
	if d.End.Sub(d.Start) > 366*24*time.Hour {
		return fmt.Errorf("%w: at most 366 days", ErrDraft)
	}
	return nil
}

// Change is what an edit sets; nil fields stay as they are in the calendar. Times, if set,
// replaces the start and end (only its AllDay, Start, End, FirstDay and EndDay are read).
type Change struct {
	Title, Location, Description *string
	Times                        *Draft
}

// Check validates the fields c sets.
func (c Change) Check() error {
	if c.Title != nil {
		if err := checkTitle(*c.Title); err != nil {
			return err
		}
	}
	if c.Times != nil {
		return c.Times.checkTimes()
	}
	return nil
}

// writeErr turns a failed write into ErrConflict, ErrReadOnly, ErrGone or a sentence.
func writeErr(err error) error {
	if err == nil {
		return nil
	}
	if m := statusRE.FindStringSubmatch(err.Error()); m != nil {
		switch code, _ := strconv.Atoi(m[1]); code {
		case http.StatusPreconditionFailed:
			return ErrConflict
		case http.StatusForbidden:
			return ErrReadOnly
		case http.StatusNotFound, http.StatusGone:
			return ErrGone
		}
	}
	return friendly(err)
}

func uuid() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func setText(c *ical.Component, name, v string) {
	if v = strings.TrimSpace(v); v == "" {
		c.Props.Del(name)
		return
	}
	c.Props.SetText(name, v)
}

// setTimes writes d's start and end into an event: dates for an all-day event; for a timed one
// the zone of the event's own TZID if Go knows it (zone), else UTC.
func setTimes(c *ical.Component, d Draft, zone *time.Location) {
	c.Props.Del(ical.PropDuration)
	if d.AllDay {
		first, _ := time.Parse(time.DateOnly, d.FirstDay)
		end, _ := time.Parse(time.DateOnly, d.EndDay)
		c.Props.SetDate(ical.PropDateTimeStart, first)
		c.Props.SetDate(ical.PropDateTimeEnd, end)
		return
	}
	if zone == nil {
		zone = time.UTC
	}
	c.Props.SetDateTime(ical.PropDateTimeStart, d.Start.In(zone))
	c.Props.SetDateTime(ical.PropDateTimeEnd, d.End.In(zone))
}

// setSequence writes SEQUENCE as the integer it is (SetText would mark it as text).
func setSequence(c *ical.Component, n int) {
	p := ical.NewProp(ical.PropSequence)
	p.Value = strconv.Itoa(n)
	c.Props.Set(p)
}

func stamp(c *ical.Component, now time.Time) {
	c.Props.SetDateTime(ical.PropDateTimeStamp, now.UTC())
	c.Props.SetDateTime(ical.PropLastModified, now.UTC())
}

// Create adds d to the calendar at calendarHref as a new object and returns its path.
func Create(ctx context.Context, a Account, base http.RoundTripper, calendarHref string, d Draft, now time.Time) (string, error) {
	if err := d.Check(); err != nil {
		return "", err
	}
	c, err := a.client(base)
	if err != nil {
		return "", friendly(err)
	}
	id := uuid()
	ev := ical.NewEvent()
	ev.Props.SetText(ical.PropUID, id)
	ev.Props.SetDateTime(ical.PropCreated, now.UTC())
	stamp(ev.Component, now)
	setSequence(ev.Component, 0)
	setText(ev.Component, ical.PropSummary, d.Title)
	setText(ev.Component, ical.PropLocation, d.Location)
	setText(ev.Component, ical.PropDescription, d.Description)
	setTimes(ev.Component, d, nil)
	cal := ical.NewCalendar()
	cal.Props.SetText(ical.PropVersion, "2.0")
	cal.Props.SetText(ical.PropProductID, "-//goarmin//goarmin//EN")
	cal.Children = append(cal.Children, ev.Component)
	href := strings.TrimSuffix(calendarHref, "/") + "/" + id + ".ics"
	if _, err := c.PutCalendarObject(ctx, href, cal, &caldav.PutCalendarObjectOptions{IfNoneMatch: "*"}); err != nil {
		return "", writeErr(err)
	}
	return href, nil
}

// current fetches href and checks it is still the version etag (when goarmin knows one).
func current(ctx context.Context, c *caldav.Client, href, etag string) (*caldav.CalendarObject, error) {
	co, err := c.GetCalendarObject(ctx, href)
	if err != nil {
		return nil, writeErr(err)
	}
	if etag != "" && co.ETag != "" && co.ETag != etag {
		return nil, ErrConflict
	}
	return co, nil
}

// single returns the one VEVENT of an object that holds a single event, or ErrRecurring.
func single(cal *ical.Calendar) (*ical.Component, error) {
	var ev *ical.Component
	for _, c := range cal.Children {
		if c.Name != ical.CompEvent {
			continue
		}
		if ev != nil || c.Props.Get(ical.PropRecurrenceID) != nil || c.Props.Get(ical.PropRecurrenceRule) != nil ||
			c.Props.Get(ical.PropRecurrenceDates) != nil {
			return nil, ErrRecurring
		}
		ev = c
	}
	if ev == nil {
		return nil, ErrGone
	}
	return ev, nil
}

// Update applies ch to the single event at href, which goarmin last saw as etag. Only what ch
// sets changes (goarmin keeps shortened texts, so it never writes back what it did not edit);
// everything else in the object stays, and its SEQUENCE goes up.
func Update(ctx context.Context, a Account, base http.RoundTripper, href, etag string, ch Change, now time.Time) error {
	if err := ch.Check(); err != nil {
		return err
	}
	c, err := a.client(base)
	if err != nil {
		return friendly(err)
	}
	co, err := current(ctx, c, href, etag)
	if err != nil {
		return err
	}
	ev, err := single(co.Data)
	if err != nil {
		return err
	}
	if ch.Title != nil {
		setText(ev, ical.PropSummary, *ch.Title)
	}
	if ch.Location != nil {
		setText(ev, ical.PropLocation, *ch.Location)
	}
	if ch.Description != nil {
		setText(ev, ical.PropDescription, *ch.Description)
	}
	if ch.Times != nil {
		var zone *time.Location
		if p := ev.Props.Get(ical.PropDateTimeStart); p != nil && !isDate(p) {
			zone = zoneOf(p, nil)
		}
		setTimes(ev, *ch.Times, zone)
	}
	seq := 0
	if p := ev.Props.Get(ical.PropSequence); p != nil {
		seq, _ = strconv.Atoi(strings.TrimSpace(p.Value))
	}
	setSequence(ev, seq+1)
	stamp(ev, now)
	opts := &caldav.PutCalendarObjectOptions{}
	if co.ETag != "" {
		opts.IfMatch = webdav.ConditionalMatch(strconv.Quote(co.ETag))
	}
	if _, err := c.PutCalendarObject(ctx, href, co.Data, opts); err != nil {
		return writeErr(err)
	}
	return nil
}

// Delete removes the single event at href, which goarmin last saw as etag. An event already
// gone counts as deleted.
func Delete(ctx context.Context, a Account, base http.RoundTripper, href, etag string) error {
	c, err := a.client(base)
	if err != nil {
		return friendly(err)
	}
	co, err := current(ctx, c, href, etag)
	if errors.Is(err, ErrGone) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := single(co.Data); err != nil {
		return err
	}
	opts := &webdav.RemoveAllOptions{}
	if co.ETag != "" {
		opts.IfMatch = webdav.ConditionalMatch(strconv.Quote(co.ETag))
	}
	if err := c.RemoveAll(ctx, href, opts); err != nil {
		if err = writeErr(err); errors.Is(err, ErrGone) {
			return nil
		}
		return err
	}
	return nil
}
