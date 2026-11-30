// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package api

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/micavoss/goarmin/internal/calfeed"
	"github.com/micavoss/goarmin/internal/store"
	"github.com/micavoss/goarmin/pkg/garmin/smart"
)

// maxCalendarAccounts bounds one user's CalDAV accounts.
const maxCalendarAccounts = 10

// calendarWait bounds signing in and fetching an account while the request waits.
const calendarWait = 90 * time.Second

// calendarAccountJSON is an account as the dashboard shows it. The app password never leaves
// the server.
func (s *Server) calendarAccountJSON(ctx context.Context, a store.CalendarAccount) (map[string]any, error) {
	srcs, err := s.st.CalendarSources(ctx, a.ID)
	if err != nil {
		return nil, err
	}
	cals := []map[string]any{}
	for _, c := range srcs {
		cals = append(cals, map[string]any{"id": c.ID, "name": c.Name, "color": c.Color, "enabled": c.Enabled, "read_only": c.ReadOnly,
			"events": c.Events})
	}
	return map[string]any{"id": a.ID, "url": a.URL, "username": a.Username, "created_at": a.Created.Unix(),
		"synced_at": unix(a.SyncedAt), "ok_at": unix(a.OKAt), "error": a.Error, "calendars": cals}, nil
}

func (s *Server) writeCalendarAccount(w http.ResponseWriter, r *http.Request, status int, user, id int64) {
	a, err := s.st.CalendarAccount(r.Context(), user, id)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	j, err := s.calendarAccountJSON(r.Context(), a)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, status, j)
}

// calendarOff answers 503 on a server without calendar accounts.
func (s *Server) calendarOff(w http.ResponseWriter) bool {
	if s.opt.Calendar == nil {
		writeError(w, http.StatusServiceUnavailable, "calendar accounts are off on this server")
		return true
	}
	return false
}

func (s *Server) calendarAccount(w http.ResponseWriter, r *http.Request, u store.User) (store.CalendarAccount, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusNotFound, "no such calendar account")
		return store.CalendarAccount{}, false
	}
	a, err := s.st.CalendarAccount(r.Context(), u.ID, id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "no such calendar account")
		return a, false
	}
	if err != nil {
		s.internalError(w, r, err)
		return a, false
	}
	return a, true
}

// calendarAccounts lists the user's CalDAV accounts with their calendars (GET
// /api/calendar/accounts).
func (s *Server) calendarAccounts(w http.ResponseWriter, r *http.Request, u store.User) {
	accts, err := s.st.CalendarAccounts(r.Context(), u.ID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := []map[string]any{}
	for _, a := range accts {
		j, err := s.calendarAccountJSON(r.Context(), a)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		out = append(out, j)
	}
	writeJSON(w, http.StatusOK, out)
}

type calendarAccountBody struct {
	URL      *string `json:"url"`
	Username *string `json:"username"`
	Password *string `json:"password"`
}

// connect signs in to check an account before it is kept; a refusal is the user's to fix (400).
func (s *Server) connect(w http.ResponseWriter, ctx context.Context, a calfeed.Account) ([]calfeed.Calendar, bool) {
	cals, err := s.opt.Calendar.Connect(ctx, a)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return nil, false
	}
	return cals, true
}

func sources(cals []calfeed.Calendar) []store.CalendarSource {
	out := make([]store.CalendarSource, len(cals))
	for i, c := range cals {
		out[i] = store.CalendarSource{Href: c.Href, Name: c.Name, Color: c.Color, ReadOnly: c.ReadOnly}
	}
	return out
}

// addCalendarAccount signs in to a CalDAV account, keeps it with its calendars (all on) and
// fetches their events (POST /api/calendar/accounts {url, username, password}).
func (s *Server) addCalendarAccount(w http.ResponseWriter, r *http.Request, u store.User) {
	if s.calendarOff(w) {
		return
	}
	var b calendarAccountBody
	if !decode(w, r, &b) {
		return
	}
	if b.URL == nil || b.Username == nil || b.Password == nil || strings.TrimSpace(*b.Username) == "" || *b.Password == "" {
		writeError(w, http.StatusBadRequest, "url, username and password are needed")
		return
	}
	addr, err := calfeed.CheckURL(*b.URL)
	if err != nil {
		writeError(w, http.StatusBadRequest, "the address must be an http or https URL without a user name or password in it")
		return
	}
	if accts, err := s.st.CalendarAccounts(r.Context(), u.ID); err != nil {
		s.internalError(w, r, err)
		return
	} else if len(accts) >= maxCalendarAccounts {
		writeError(w, http.StatusConflict, "at most 10 calendar accounts")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), calendarWait)
	defer cancel()
	acct := calfeed.Account{URL: addr, Username: strings.TrimSpace(*b.Username), Password: *b.Password}
	cals, ok := s.connect(w, ctx, acct)
	if !ok {
		return
	}
	id, err := s.st.AddCalendarAccount(ctx, store.CalendarAccount{UserID: u.ID, URL: acct.URL, Username: acct.Username,
		Secret: s.opt.Calendar.Seal(acct.Password)})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if err := s.st.SetCalendarSources(ctx, id, sources(cals)); err != nil {
		s.internalError(w, r, err)
		return
	}
	if a, err := s.st.CalendarAccount(ctx, u.ID, id); err == nil {
		_ = s.opt.Calendar.Refresh(ctx, a) // its outcome is on the account
	}
	s.log.Info("api: calendar account added", "user", u.ID, "account", id, "calendars", len(cals))
	s.writeCalendarAccount(w, r, http.StatusCreated, u.ID, id)
}

// patchCalendarAccount changes an account's address, user name or app password; the new
// sign-in is checked first (PATCH /api/calendar/accounts/{id}).
func (s *Server) patchCalendarAccount(w http.ResponseWriter, r *http.Request, u store.User) {
	if s.calendarOff(w) {
		return
	}
	a, ok := s.calendarAccount(w, r, u)
	if !ok {
		return
	}
	var b calendarAccountBody
	if !decode(w, r, &b) {
		return
	}
	acct := calfeed.Account{URL: a.URL, Username: a.Username}
	if b.URL != nil {
		addr, err := calfeed.CheckURL(*b.URL)
		if err != nil {
			writeError(w, http.StatusBadRequest, "the address must be an http or https URL without a user name or password in it")
			return
		}
		acct.URL = addr
	}
	if b.Username != nil {
		if strings.TrimSpace(*b.Username) == "" {
			writeError(w, http.StatusBadRequest, "the user name is empty")
			return
		}
		acct.Username = strings.TrimSpace(*b.Username)
	}
	switch {
	case b.Password != nil && *b.Password != "":
		acct.Password = *b.Password
	default:
		pw, err := s.opt.Calendar.Open(a.Secret)
		if err != nil {
			writeError(w, http.StatusBadRequest, calfeed.ErrSecret.Error())
			return
		}
		acct.Password = pw
	}
	ctx, cancel := context.WithTimeout(r.Context(), calendarWait)
	defer cancel()
	cals, ok := s.connect(w, ctx, acct)
	if !ok {
		return
	}
	a.URL, a.Username, a.Secret = acct.URL, acct.Username, s.opt.Calendar.Seal(acct.Password)
	if err := s.st.UpdateCalendarAccount(ctx, a); err != nil {
		s.internalError(w, r, err)
		return
	}
	if err := s.st.SetCalendarSources(ctx, a.ID, sources(cals)); err != nil {
		s.internalError(w, r, err)
		return
	}
	_ = s.opt.Calendar.Refresh(ctx, a)
	s.writeCalendarAccount(w, r, http.StatusOK, u.ID, a.ID)
}

// deleteCalendarAccount removes an account with its calendars and events (DELETE
// /api/calendar/accounts/{id}).
func (s *Server) deleteCalendarAccount(w http.ResponseWriter, r *http.Request, u store.User) {
	a, ok := s.calendarAccount(w, r, u)
	if !ok {
		return
	}
	if err := s.st.DeleteCalendarAccount(r.Context(), u.ID, a.ID); err != nil {
		s.internalError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// refreshCalendarAccount fetches an account now and answers it with the outcome (POST
// /api/calendar/accounts/{id}/refresh).
func (s *Server) refreshCalendarAccount(w http.ResponseWriter, r *http.Request, u store.User) {
	if s.calendarOff(w) {
		return
	}
	a, ok := s.calendarAccount(w, r, u)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), calendarWait)
	defer cancel()
	_ = s.opt.Calendar.Refresh(ctx, a)
	s.writeCalendarAccount(w, r, http.StatusOK, u.ID, a.ID)
}

// patchCalendarSource switches one calendar on or off (PATCH /api/calendar/sources/{id}
// {enabled}); switched on, it is fetched soon.
func (s *Server) patchCalendarSource(w http.ResponseWriter, r *http.Request, u store.User) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusNotFound, "no such calendar")
		return
	}
	var b struct {
		Enabled *bool `json:"enabled"`
	}
	if !decode(w, r, &b) {
		return
	}
	if b.Enabled == nil {
		writeError(w, http.StatusBadRequest, "enabled is needed")
		return
	}
	account, err := s.st.SetCalendarSourceEnabled(r.Context(), u.ID, id, *b.Enabled)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "no such calendar")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if *b.Enabled && s.opt.Calendar != nil {
		s.opt.Calendar.Kick(account)
	}
	s.writeCalendarAccount(w, r, http.StatusOK, u.ID, account)
}

// calendarWatchPreview is what the user's watches get when they ask for their calendar now, as
// a Fenix 8 asks (GET /api/calendar/watch-preview): the next 7 days, 16 events, strings cut to
// what the watch shows. known is false without a calendar account.
func (s *Server) calendarWatchPreview(w http.ResponseWriter, r *http.Request, u store.User) {
	now := time.Now()
	events, known, err := calfeed.ForWatch(r.Context(), s.st, u.ID, now)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := []map[string]any{}
	for _, e := range smart.SelectCalendarEvents(smart.FenixCalendarRequest(now), events) {
		out = append(out, map[string]any{"title": e.Title, "location": e.Location, "description": e.Description,
			"start": e.Start, "end": e.End, "all_day": e.AllDay})
	}
	writeJSON(w, http.StatusOK, map[string]any{"known": known, "events": out})
}

// --- Writing events back ---

// eventRef names an event's CalDAV object in the API: "<calendar id>.<base64url(path)>". It
// stays the same across fetches.
func eventRef(source int64, href string) string {
	return strconv.FormatInt(source, 10) + "." + base64.RawURLEncoding.EncodeToString([]byte(href))
}

func parseEventRef(ref string) (source int64, href string, ok bool) {
	a, b, found := strings.Cut(ref, ".")
	if !found {
		return 0, "", false
	}
	id, err := strconv.ParseInt(a, 10, 64)
	h, err2 := base64.RawURLEncoding.DecodeString(b)
	if err != nil || err2 != nil || len(h) == 0 {
		return 0, "", false
	}
	return id, string(h), true
}

// calendarEventJSON is an event as the Calendar page shows it, with whether goarmin may change it.
func calendarEventJSON(e store.CalendarEntry) map[string]any {
	ev := map[string]any{"title": e.Title, "all_day": e.AllDay, "location": e.Location, "description": e.Description,
		"calendar": e.Calendar, "color": e.Color, "editable": false}
	if e.AllDay {
		ev["first_day"], ev["end_day"] = e.StartDay, e.EndDay
	} else {
		ev["start"], ev["end"] = e.Start.Unix(), e.End.Unix()
	}
	if e.Href != "" {
		ev["ref"] = eventRef(e.SourceID, e.Href)
	}
	switch {
	case e.ReadOnly:
		ev["why_not"] = "a read-only calendar"
	case e.Recurring:
		ev["why_not"] = "a repeating event: change it in your calendar app"
	case e.Href == "":
		ev["why_not"] = "fetch the calendar again first"
	default:
		ev["editable"] = true
	}
	return ev
}

// eventBody is an event as the dashboard sends it: times in Unix seconds, all-day ones as dates
// (end_day the day after the last).
type eventBody struct {
	Title       *string `json:"title"`
	Location    *string `json:"location"`
	Description *string `json:"description"`
	AllDay      *bool   `json:"all_day"`
	Start       *int64  `json:"start"`
	End         *int64  `json:"end"`
	FirstDay    *string `json:"first_day"`
	EndDay      *string `json:"end_day"`
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// times is the body's start and end, or nil when it sets none. A body that switches between
// timed and all-day must give the new times.
func (b eventBody) times() (*calfeed.Draft, error) {
	if b.AllDay == nil && b.Start == nil && b.End == nil && b.FirstDay == nil && b.EndDay == nil {
		return nil, nil
	}
	d := &calfeed.Draft{}
	if b.AllDay != nil && *b.AllDay {
		d.AllDay, d.FirstDay, d.EndDay = true, str(b.FirstDay), str(b.EndDay)
		return d, nil
	}
	if b.Start == nil || b.End == nil {
		return nil, fmt.Errorf("%w: give start and end (or all_day with first_day and end_day)", calfeed.ErrDraft)
	}
	d.Start, d.End = time.Unix(*b.Start, 0), time.Unix(*b.End, 0)
	return d, nil
}

// calendarWriteError answers a failed write: 409 for a conflict (with the event as it is now,
// once fetched again), 400 for what goarmin does not write, 404 for an event gone.
func (s *Server) calendarWriteError(w http.ResponseWriter, r *http.Request, err error, u store.User, source int64, href string) {
	switch {
	case errors.Is(err, calfeed.ErrConflict):
		out := map[string]any{"error": calfeed.ErrConflict.Error(), "event": nil}
		if e, gerr := s.st.CalendarEntryByHref(r.Context(), u.ID, source, href); gerr == nil {
			out["event"] = calendarEventJSON(e)
		}
		writeJSON(w, http.StatusConflict, out)
	case errors.Is(err, calfeed.ErrDraft):
		writeError(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), "calfeed: "))
	case errors.Is(err, calfeed.ErrReadOnly), errors.Is(err, calfeed.ErrRecurring), errors.Is(err, calfeed.ErrSecret):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, calfeed.ErrGone):
		writeError(w, http.StatusNotFound, err.Error())
	default:
		writeError(w, http.StatusBadGateway, err.Error())
	}
}

// writeTarget finds the user's calendar and its account for a write.
func (s *Server) writeTarget(w http.ResponseWriter, r *http.Request, u store.User, source int64) (store.CalendarSource, store.CalendarAccount, calfeed.Account, bool) {
	src, err := s.st.CalendarSourceOf(r.Context(), u.ID, source)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "no such calendar")
		return src, store.CalendarAccount{}, calfeed.Account{}, false
	}
	if err != nil {
		s.internalError(w, r, err)
		return src, store.CalendarAccount{}, calfeed.Account{}, false
	}
	a, err := s.st.CalendarAccount(r.Context(), u.ID, src.AccountID)
	if err != nil {
		s.internalError(w, r, err)
		return src, a, calfeed.Account{}, false
	}
	acct, err := s.opt.Calendar.Account(a)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return src, a, acct, false
	}
	return src, a, acct, true
}

// afterWrite fetches the calendar again so the page and the watch see the change; a failure
// there is logged (the write itself went through).
func (s *Server) afterWrite(ctx context.Context, a store.CalendarAccount, src store.CalendarSource) {
	if err := s.opt.Calendar.RefreshSource(ctx, a, src); err != nil {
		s.log.Warn("api: fetching a calendar after a write", "calendar", src.ID, "err", err)
	}
}

// addCalendarEvent writes a new event into one of the user's calendars (POST
// /api/calendar/sources/{id}/events).
func (s *Server) addCalendarEvent(w http.ResponseWriter, r *http.Request, u store.User) {
	if s.calendarOff(w) {
		return
	}
	source, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusNotFound, "no such calendar")
		return
	}
	var b eventBody
	if !decode(w, r, &b) {
		return
	}
	src, a, acct, ok := s.writeTarget(w, r, u, source)
	if !ok {
		return
	}
	if src.ReadOnly || !src.Enabled {
		writeError(w, http.StatusBadRequest, "goarmin writes only to calendars that are switched on and not read-only")
		return
	}
	t, err := b.times()
	if err == nil && t == nil {
		err = fmt.Errorf("%w: give start and end (or all_day with first_day and end_day)", calfeed.ErrDraft)
	}
	if err != nil {
		s.calendarWriteError(w, r, err, u, source, "")
		return
	}
	d := *t
	d.Title, d.Location, d.Description = str(b.Title), str(b.Location), str(b.Description)
	ctx, cancel := context.WithTimeout(r.Context(), calendarWait)
	defer cancel()
	href, err := calfeed.Create(ctx, acct, s.opt.Calendar.Base(), src.Href, d, s.opt.Calendar.Now())
	if err != nil {
		s.calendarWriteError(w, r, err, u, source, "")
		return
	}
	s.afterWrite(ctx, a, src)
	s.log.Info("api: calendar event added", "user", u.ID, "calendar", src.ID)
	if e, err := s.st.CalendarEntryByHref(ctx, u.ID, source, href); err == nil {
		writeJSON(w, http.StatusCreated, calendarEventJSON(e))
		return
	}
	// Outside the fetched window: written, but not shown.
	writeJSON(w, http.StatusCreated, map[string]any{"ref": eventRef(source, href), "title": d.Title})
}

// calendarEvent finds the event a write names, with its calendar and account.
func (s *Server) calendarEvent(w http.ResponseWriter, r *http.Request, u store.User) (store.CalendarEntry, store.CalendarSource, store.CalendarAccount, calfeed.Account, bool) {
	source, href, ok := parseEventRef(r.PathValue("ref"))
	var e store.CalendarEntry
	if !ok {
		writeError(w, http.StatusNotFound, "no such event")
		return e, store.CalendarSource{}, store.CalendarAccount{}, calfeed.Account{}, false
	}
	e, err := s.st.CalendarEntryByHref(r.Context(), u.ID, source, href)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "no such event")
		return e, store.CalendarSource{}, store.CalendarAccount{}, calfeed.Account{}, false
	}
	if err != nil {
		s.internalError(w, r, err)
		return e, store.CalendarSource{}, store.CalendarAccount{}, calfeed.Account{}, false
	}
	src, a, acct, ok := s.writeTarget(w, r, u, source)
	if !ok {
		return e, src, a, acct, false
	}
	switch {
	case e.ReadOnly:
		writeError(w, http.StatusBadRequest, calfeed.ErrReadOnly.Error())
		return e, src, a, acct, false
	case e.Recurring:
		writeError(w, http.StatusBadRequest, calfeed.ErrRecurring.Error())
		return e, src, a, acct, false
	}
	return e, src, a, acct, true
}

// patchCalendarEvent changes an event in the user's calendar: only the fields sent (PATCH
// /api/calendar/events/{ref}).
func (s *Server) patchCalendarEvent(w http.ResponseWriter, r *http.Request, u store.User) {
	if s.calendarOff(w) {
		return
	}
	var b eventBody
	if !decode(w, r, &b) {
		return
	}
	e, src, a, acct, ok := s.calendarEvent(w, r, u)
	if !ok {
		return
	}
	t, err := b.times()
	if err != nil {
		s.calendarWriteError(w, r, err, u, src.ID, e.Href)
		return
	}
	ch := calfeed.Change{Title: b.Title, Location: b.Location, Description: b.Description, Times: t}
	ctx, cancel := context.WithTimeout(r.Context(), calendarWait)
	defer cancel()
	err = calfeed.Update(ctx, acct, s.opt.Calendar.Base(), e.Href, e.ETag, ch, s.opt.Calendar.Now())
	if errors.Is(err, calfeed.ErrConflict) || err == nil {
		s.afterWrite(ctx, a, src)
	}
	if err != nil {
		s.calendarWriteError(w, r, err, u, src.ID, e.Href)
		return
	}
	if e, err := s.st.CalendarEntryByHref(ctx, u.ID, src.ID, e.Href); err == nil {
		writeJSON(w, http.StatusOK, calendarEventJSON(e))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ref": eventRef(src.ID, e.Href)})
}

// deleteCalendarEvent removes an event from the user's calendar (DELETE
// /api/calendar/events/{ref}).
func (s *Server) deleteCalendarEvent(w http.ResponseWriter, r *http.Request, u store.User) {
	if s.calendarOff(w) {
		return
	}
	e, src, a, acct, ok := s.calendarEvent(w, r, u)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), calendarWait)
	defer cancel()
	err := calfeed.Delete(ctx, acct, s.opt.Calendar.Base(), e.Href, e.ETag)
	if errors.Is(err, calfeed.ErrConflict) || err == nil {
		s.afterWrite(ctx, a, src)
	}
	if err != nil {
		s.calendarWriteError(w, r, err, u, src.ID, e.Href)
		return
	}
	s.log.Info("api: calendar event deleted", "user", u.ID, "calendar", src.ID)
	w.WriteHeader(http.StatusNoContent)
}
