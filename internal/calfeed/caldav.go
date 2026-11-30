// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package calfeed

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-webdav"
	"github.com/emersion/go-webdav/caldav"

	"github.com/micavoss/goarmin/internal/store"
	"github.com/micavoss/goarmin/pkg/httpx"
)

// Account is how goarmin signs in to a CalDAV server.
type Account struct {
	URL, Username, Password string
}

// Calendar is one calendar an account holds; ReadOnly says the server lets the user only read
// it.
type Calendar struct {
	Href, Name, Color string
	ReadOnly          bool
}

// Timeout bounds one request to the CalDAV server.
const Timeout = 30 * time.Second

// ErrURL is returned for a URL goarmin does not use.
var ErrURL = errors.New("calfeed: the CalDAV address must be an http or https URL without a user name or password in it")

// CheckURL checks a CalDAV address as the user typed it and returns it cleaned up; an address
// without a scheme is taken as https.
func CheckURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw != "" && !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return "", ErrURL
	}
	return u.String(), nil
}

func (a Account) client(base http.RoundTripper) (*caldav.Client, error) {
	hc := httpx.NewClientOn(Timeout, base)
	return caldav.NewClient(webdav.HTTPClientWithBasicAuth(hc, a.Username, a.Password), a.URL)
}

var statusRE = regexp.MustCompile(`^(\d{3}) `)

// friendly turns a CalDAV failure into a sentence for the user; the server's own words are kept
// short and the password never appears.
func friendly(err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	if m := statusRE.FindStringSubmatch(msg); m != nil {
		code, _ := strconv.Atoi(m[1])
		switch code {
		case http.StatusUnauthorized:
			return errors.New("the CalDAV server did not accept the user name and app password (401)")
		case http.StatusForbidden:
			return errors.New("the CalDAV server refused access (403)")
		case http.StatusNotFound, http.StatusMethodNotAllowed:
			return fmt.Errorf("no CalDAV service at this address (%d); for Nextcloud it is <host>/remote.php/dav", code)
		}
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		return fmt.Errorf("the CalDAV server cannot be reached: %v", ue.Err)
	}
	if len(msg) > 200 {
		msg = msg[:200] + "…"
	}
	return fmt.Errorf("the CalDAV server answered: %s", msg)
}

// color turns Apple's calendar-color (#rrggbb or #rrggbbaa) into #rrggbb, or "".
func color(c string) string {
	c = strings.TrimSpace(c)
	if len(c) == 9 && c[0] == '#' {
		c = c[:7]
	}
	if len(c) != 7 || c[0] != '#' {
		return ""
	}
	if _, err := strconv.ParseUint(c[1:], 16, 32); err != nil {
		return ""
	}
	return strings.ToLower(c)
}

// Discover signs in and lists the account's calendars that hold events. base is the transport
// under goarmin's User-Agent wrapper (nil: the default).
func Discover(ctx context.Context, a Account, base http.RoundTripper) ([]Calendar, error) {
	c, err := a.client(base)
	if err != nil {
		return nil, friendly(err)
	}
	principal, err := c.FindCurrentUserPrincipal(ctx)
	if err != nil {
		return nil, friendly(err)
	}
	home, err := c.FindCalendarHomeSet(ctx, principal)
	if err != nil {
		return nil, friendly(err)
	}
	cals, err := c.FindCalendars(ctx, home)
	if err != nil {
		return nil, friendly(err)
	}
	var out []Calendar
	for _, cal := range cals {
		if len(cal.SupportedComponentSet) > 0 && !slices.ContainsFunc(cal.SupportedComponentSet, func(s string) bool {
			return strings.EqualFold(s, "VEVENT")
		}) {
			continue // a task list or a journal
		}
		name := strings.TrimSpace(cal.Name)
		if name == "" {
			name = strings.Trim(cal.Path[strings.LastIndex(strings.TrimSuffix(cal.Path, "/"), "/")+1:], "/")
		}
		out = append(out, Calendar{Href: cal.Path, Name: name, Color: color(cal.Color), ReadOnly: cal.ReadOnly})
	}
	if len(out) == 0 {
		return nil, errors.New("the account has no calendar with events")
	}
	return out, nil
}

// Fetch returns the occurrences of the calendar's events that overlap [from, to), with
// floating times and dates in loc.
func Fetch(ctx context.Context, a Account, base http.RoundTripper, href string, from, to time.Time, loc *time.Location) ([]store.CalendarEntry, error) {
	c, err := a.client(base)
	if err != nil {
		return nil, friendly(err)
	}
	objs, err := c.QueryCalendar(ctx, href, &caldav.CalendarQuery{
		CompRequest: caldav.CalendarCompRequest{Name: "VCALENDAR", AllProps: true, AllComps: true},
		CompFilter: caldav.CompFilter{Name: "VCALENDAR", Comps: []caldav.CompFilter{
			{Name: "VEVENT", Start: from.UTC(), End: to.UTC()},
		}},
	})
	if err != nil {
		return nil, friendly(err)
	}
	var out []store.CalendarEntry
	for _, o := range objs {
		for _, e := range Expand(o.Data, from, to, loc) {
			e.Href, e.ETag = o.Path, o.ETag
			out = append(out, e)
		}
	}
	return out, nil
}
