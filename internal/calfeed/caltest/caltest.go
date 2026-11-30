// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

// Package caltest is an in-memory CalDAV server for tests: one user with a password and a few
// calendars of iCalendar texts, served by go-webdav's own CalDAV handler. Objects carry ETags;
// writes honour If-Match and If-None-Match, and a read-only calendar refuses them (403).
package caltest

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/emersion/go-ical"
	"github.com/emersion/go-webdav"
	"github.com/emersion/go-webdav/caldav"
)

// Calendar is one calendar of the server: a name, a colour, whether the user may only read it,
// and its objects (iCalendar texts).
type Calendar struct {
	Name, Color string
	ReadOnly    bool
	Objects     []string
}

type object struct {
	text string
	etag string
}

// Server is a running fake CalDAV server.
type Server struct {
	URL      string
	mu       sync.Mutex
	cals     map[string]Calendar          // by path segment; Objects unused once started
	objs     map[string]map[string]object // calendar segment -> object file name -> object
	order    []string
	requests int
	nextTag  int
}

// Requests counts the requests the server got, signed in or not.
func (s *Server) Requests() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requests
}

func (s *Server) tagLocked() string {
	s.nextTag++
	return "etag-" + strconv.Itoa(s.nextTag)
}

// SetObjects replaces a calendar's objects (named a.ics, b.ics, ... in order).
func (s *Server) SetObjects(cal string, objects ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := map[string]object{}
	for i, text := range objects {
		m[string(rune('a'+i))+".ics"] = object{text: text, etag: s.tagLocked()}
	}
	s.objs[cal] = m
}

// Object returns an object's text and ETag by its path, and whether it exists.
func (s *Server) Object(path string) (text, etag string, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cal, name := split(path)
	o, ok := s.objs[cal][name]
	return o.text, o.etag, ok
}

// Edit changes an object on the server, as another client would (a new ETag).
func (s *Server) Edit(path string, fn func(text string) string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cal, name := split(path)
	o := s.objs[cal][name]
	s.objs[cal][name] = object{text: fn(o.text), etag: s.tagLocked()}
}

// Paths lists the object paths of a calendar.
func (s *Server) Paths(cal string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for name := range s.objs[cal] {
		out = append(out, "/u/calendars/"+cal+"/"+name)
	}
	return out
}

// Remove takes a calendar away.
func (s *Server) Remove(cal string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.cals, cal)
	delete(s.objs, cal)
}

// split turns /u/calendars/<cal>/<name> into its calendar and file name.
func split(path string) (cal, name string) {
	p := strings.Trim(strings.TrimPrefix(path, "/u/calendars/"), "/")
	cal, name, _ = strings.Cut(p, "/")
	return cal, name
}

// Start serves calendars (by path segment, in the order given) to user with password; any
// other sign-in gets 401.
func Start(t *testing.T, user, password string, names []string, cals map[string]Calendar) *Server {
	t.Helper()
	s := &Server{cals: map[string]Calendar{}, objs: map[string]map[string]object{}, order: names}
	for k, v := range cals {
		s.cals[k] = v
		m := map[string]object{}
		for i, text := range v.Objects {
			m[string(rune('a'+i))+".ics"] = object{text: text, etag: s.tagLocked()}
		}
		s.objs[k] = m
	}
	h := &caldav.Handler{Backend: backend{s}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.requests++
		s.mu.Unlock()
		if u, p, ok := r.BasicAuth(); !ok || u != user || p != password {
			w.Header().Set("WWW-Authenticate", `Basic realm="test"`)
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodDelete { // go-webdav passes no preconditions for a DELETE
			if code := s.deleteCheck(r); code != 0 {
				http.Error(w, http.StatusText(code), code)
				return
			}
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	s.URL = srv.URL + "/"
	return s
}

func (s *Server) deleteCheck(r *http.Request) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	cal, name := split(r.URL.Path)
	if s.cals[cal].ReadOnly {
		return http.StatusForbidden
	}
	o, ok := s.objs[cal][name]
	if !ok {
		return http.StatusNotFound
	}
	if m := webdav.ConditionalMatch(r.Header.Get("If-Match")); m.IsSet() {
		if want, err := m.ETag(); err != nil || want != o.etag {
			return http.StatusPreconditionFailed
		}
	}
	return 0
}

type backend struct{ s *Server }

var errReadOnly = errors.New("caltest: read-only")

func (b backend) CurrentUserPrincipal(context.Context) (string, error) { return "/u/", nil }
func (b backend) CalendarHomeSetPath(context.Context) (string, error)  { return "/u/calendars/", nil }
func (b backend) CreateCalendar(context.Context, *caldav.Calendar) error {
	return errReadOnly
}

func (b backend) calendar(name string, c Calendar) caldav.Calendar {
	return caldav.Calendar{Path: "/u/calendars/" + name + "/", Name: c.Name, Color: c.Color, ReadOnly: c.ReadOnly,
		SupportedComponentSet: []string{"VEVENT"}}
}

func (b backend) ListCalendars(context.Context) ([]caldav.Calendar, error) {
	b.s.mu.Lock()
	defer b.s.mu.Unlock()
	var out []caldav.Calendar
	for _, n := range b.s.order {
		if c, ok := b.s.cals[n]; ok {
			out = append(out, b.calendar(n, c))
		}
	}
	return out, nil
}

func notFound(what string) error {
	return webdav.NewHTTPError(http.StatusNotFound, errors.New("caltest: no such "+what))
}

func (b backend) GetCalendar(_ context.Context, path string) (*caldav.Calendar, error) {
	b.s.mu.Lock()
	defer b.s.mu.Unlock()
	n, _ := split(path)
	c, ok := b.s.cals[n]
	if !ok {
		return nil, notFound("calendar")
	}
	cal := b.calendar(n, c)
	return &cal, nil
}

func decode(text string) (*ical.Calendar, error) {
	return ical.NewDecoder(strings.NewReader(text)).Decode()
}

func (b backend) objects(path string) ([]caldav.CalendarObject, error) {
	b.s.mu.Lock()
	defer b.s.mu.Unlock()
	n, _ := split(path)
	if _, ok := b.s.cals[n]; !ok {
		return nil, notFound("calendar")
	}
	var out []caldav.CalendarObject
	for name, o := range b.s.objs[n] {
		cal, err := decode(o.text)
		if err != nil {
			return nil, err
		}
		out = append(out, caldav.CalendarObject{Path: "/u/calendars/" + n + "/" + name, ETag: o.etag, Data: cal})
	}
	return out, nil
}

func (b backend) GetCalendarObject(_ context.Context, path string, _ *caldav.CalendarCompRequest) (*caldav.CalendarObject, error) {
	b.s.mu.Lock()
	defer b.s.mu.Unlock()
	n, name := split(path)
	o, ok := b.s.objs[n][name]
	if !ok {
		return nil, notFound("object")
	}
	cal, err := decode(o.text)
	if err != nil {
		return nil, err
	}
	return &caldav.CalendarObject{Path: path, ETag: o.etag, Data: cal}, nil
}

func (b backend) ListCalendarObjects(_ context.Context, path string, _ *caldav.CalendarCompRequest) ([]caldav.CalendarObject, error) {
	return b.objects(path)
}

// QueryCalendarObjects returns every object: goarmin expands and filters by its window itself.
func (b backend) QueryCalendarObjects(_ context.Context, path string, _ *caldav.CalendarQuery) ([]caldav.CalendarObject, error) {
	return b.objects(path)
}

func (b backend) PutCalendarObject(_ context.Context, path string, cal *ical.Calendar, opts *caldav.PutCalendarObjectOptions) (*caldav.CalendarObject, error) {
	b.s.mu.Lock()
	defer b.s.mu.Unlock()
	n, name := split(path)
	c, ok := b.s.cals[n]
	if !ok {
		return nil, notFound("calendar")
	}
	if c.ReadOnly {
		return nil, webdav.NewHTTPError(http.StatusForbidden, errReadOnly)
	}
	old, exists := b.s.objs[n][name]
	if opts != nil && opts.IfNoneMatch.IsWildcard() && exists {
		return nil, webdav.NewHTTPError(http.StatusPreconditionFailed, errors.New("caltest: the object exists"))
	}
	if opts != nil && opts.IfMatch.IsSet() {
		if want, err := opts.IfMatch.ETag(); err != nil || !exists || want != old.etag {
			return nil, webdav.NewHTTPError(http.StatusPreconditionFailed, errors.New("caltest: the object changed"))
		}
	}
	var buf bytes.Buffer
	if err := ical.NewEncoder(&buf).Encode(cal); err != nil {
		return nil, err
	}
	o := object{text: buf.String(), etag: b.s.tagLocked()}
	b.s.objs[n][name] = o
	return &caldav.CalendarObject{Path: path, ETag: o.etag, Data: cal}, nil
}

func (b backend) DeleteCalendarObject(_ context.Context, path string) error {
	b.s.mu.Lock()
	defer b.s.mu.Unlock()
	n, name := split(path)
	if _, ok := b.s.objs[n][name]; !ok {
		return notFound("object")
	}
	delete(b.s.objs[n], name)
	return nil
}
