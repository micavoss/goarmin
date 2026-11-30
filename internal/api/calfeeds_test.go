// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/micavoss/goarmin/internal/calfeed"
	"github.com/micavoss/goarmin/internal/calfeed/caltest"
	"github.com/micavoss/goarmin/internal/nodeproto"
	"github.com/micavoss/goarmin/internal/nodes"
	"github.com/micavoss/goarmin/internal/sealed"
	"github.com/micavoss/goarmin/internal/store"
	"github.com/micavoss/goarmin/pkg/auth"
)

func icsEvent(uid, title string, lines ...string) string {
	return strings.Join(append(append([]string{"BEGIN:VCALENDAR", "VERSION:2.0", "PRODID:-//test//test//EN", "BEGIN:VEVENT",
		"UID:" + uid, "DTSTAMP:" + time.Now().UTC().Format("20060102T150405Z"), "SUMMARY:" + title}, lines...),
		"END:VEVENT", "END:VCALENDAR", ""), "\r\n")
}

func utc(t time.Time) string { return t.UTC().Format("20060102T150405Z") }

// TestCalendarAccounts: an account is checked before it is kept, its calendars and events land
// at once, the password never comes back, the Calendar page and the watch preview show the
// events, a calendar switched off hides its events, a wrong new password changes nothing, a sync
// node gets the owner's events for the watch, and another account reaches none of it.
func TestCalendarAccounts(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	tomorrow := now.AddDate(0, 0, 1)
	srv := caltest.Start(t, "anna", "app-pass", []string{"work", "home"}, map[string]caltest.Calendar{
		"work": {Name: "Work", Color: "#3366ff", Objects: []string{icsEvent("w1", "Standup", "DTSTART:"+utc(now.Add(3*time.Hour)), "DTEND:"+utc(now.Add(4*time.Hour)))}},
		"home": {Name: "Home", Objects: []string{icsEvent("h1", "Holiday", "DTSTART;VALUE=DATE:"+tomorrow.Format("20060102"),
			"DTEND;VALUE=DATE:"+tomorrow.AddDate(0, 0, 1).Format("20060102"))}},
	})
	reg := nodes.New(nodes.Options{CallTimeout: 2 * time.Second})
	e := newEnvPrep(t, Options{Node: reg, Nodes: reg}, func(st *store.Store, dir string, opt *Options) {
		box, err := sealed.Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		opt.Calendar = calfeed.New(calfeed.Options{Store: st, Box: box})
	})
	admin := e.admin()

	admin.want(400, "POST", "/api/calendar/accounts", map[string]string{"url": srv.URL, "username": "anna", "password": "wrong"})
	admin.want(400, "POST", "/api/calendar/accounts", map[string]string{"url": "ftp://x", "username": "anna", "password": "app-pass"})
	admin.want(400, "POST", "/api/calendar/accounts", map[string]string{"url": srv.URL, "username": "anna"})
	body := admin.want(201, "POST", "/api/calendar/accounts", map[string]string{"url": srv.URL, "username": "anna", "password": "app-pass"})
	if strings.Contains(string(body), "app-pass") {
		t.Fatalf("the password came back: %s", body)
	}
	acct := decodeJSON[map[string]any](t, body)
	cals := acct["calendars"].([]any)
	if len(cals) != 2 || acct["error"] != "" || acct["ok_at"] == nil {
		t.Fatalf("account %v", acct)
	}
	id := fmt.Sprint(acct["id"])
	var homeID string
	for _, c := range cals {
		c := c.(map[string]any)
		if c["events"] != float64(1) {
			t.Fatalf("calendar %v", c)
		}
		if c["name"] == "Home" {
			homeID = fmt.Sprint(c["id"])
		}
	}
	if list := decodeJSON[[]map[string]any](t, admin.want(200, "GET", "/api/calendar/accounts", nil)); len(list) != 1 {
		t.Fatalf("accounts %v", list)
	}

	// The Calendar page and the watch preview.
	q := "/api/calendar?from=" + now.Format(time.DateOnly) + "&to=" + now.AddDate(0, 0, 6).Format(time.DateOnly)
	page := decodeJSON[map[string]any](t, admin.want(200, "GET", q, nil))
	var titles []string
	for _, d := range page["days"].([]any) {
		for _, ev := range d.(map[string]any)["events"].([]any) {
			titles = append(titles, ev.(map[string]any)["title"].(string))
		}
	}
	if len(titles) != 2 {
		t.Fatalf("Calendar page events %v", titles)
	}
	prev := decodeJSON[map[string]any](t, admin.want(200, "GET", "/api/calendar/watch-preview", nil))
	if prev["known"] != true || len(prev["events"].([]any)) != 2 {
		t.Fatalf("preview %v", prev)
	}

	// Home switched off.
	admin.want(200, "PATCH", "/api/calendar/sources/"+homeID, map[string]bool{"enabled": false})
	prev = decodeJSON[map[string]any](t, admin.want(200, "GET", "/api/calendar/watch-preview", nil))
	if ev := prev["events"].([]any); len(ev) != 1 || ev[0].(map[string]any)["title"] != "Standup" {
		t.Fatalf("preview with home off %v", prev)
	}

	// A wrong new password is refused and changes nothing; a refresh still works.
	admin.want(400, "PATCH", "/api/calendar/accounts/"+id, map[string]string{"password": "wrong"})
	acct = decodeJSON[map[string]any](t, admin.want(200, "POST", "/api/calendar/accounts/"+id+"/refresh", nil))
	if acct["error"] != "" {
		t.Fatalf("after refusing a wrong password: %v", acct)
	}
	admin.want(200, "PATCH", "/api/calendar/accounts/"+id, map[string]string{"username": "anna"})

	// A sync node gets the owner's events for the watch.
	dev, err := e.st.EnsureDevice(ctx, store.Device{UnitID: 3_912_345_678, Product: 4536, Address: "C0:FF:EE:12:34:56"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.ClaimDevice(ctx, dev.ID, 1); err != nil {
		t.Fatal(err)
	}
	node := e.nodeLogin("admin@example.invalid")
	e.nodeDo(node.Token, http.MethodPost, "/hello", nodeproto.HelloRequest{Watches: []nodeproto.Watch{
		{Address: "C0:FF:EE:12:34:56", Unit: 3_912_345_678, Product: 4536}}}, nil)
	var cr nodeproto.CalendarResponse
	if code := e.nodeDo(node.Token, http.MethodGet, "/calendar?unit=3912345678", nil, &cr); code != 200 || !cr.Known || len(cr.Events) != 1 ||
		cr.Events[0].Title != "Standup" || cr.Events[0].Start != uint64(now.Add(3*time.Hour).Unix()) {
		t.Fatalf("node calendar %d %+v", code, cr)
	}

	// Another account.
	bob, err := e.st.EnsureUser(ctx, "bob@example.invalid", "Bob")
	if err != nil {
		t.Fatal(err)
	}
	hash, _ := auth.HashPassword(password)
	_ = e.st.SetPassword(ctx, bob.ID, hash)
	b := e.client()
	b.want(200, "POST", "/api/auth/login", map[string]string{"email": "bob@example.invalid", "password": password})
	if list := decodeJSON[[]map[string]any](t, b.want(200, "GET", "/api/calendar/accounts", nil)); len(list) != 0 {
		t.Fatalf("Bob sees %v", list)
	}
	b.want(404, "POST", "/api/calendar/accounts/"+id+"/refresh", nil)
	b.want(404, "PATCH", "/api/calendar/sources/"+homeID, map[string]bool{"enabled": true})
	b.want(404, "DELETE", "/api/calendar/accounts/"+id, nil)
	if prev := decodeJSON[map[string]any](t, b.want(200, "GET", "/api/calendar/watch-preview", nil)); prev["known"] != false {
		t.Fatalf("Bob's preview %v", prev)
	}

	admin.want(204, "DELETE", "/api/calendar/accounts/"+id, nil)
	cr = nodeproto.CalendarResponse{}
	e.nodeDo(node.Token, http.MethodGet, "/calendar?unit=3912345678", nil, &cr)
	if cr.Known {
		t.Fatalf("after the delete the node still gets %+v", cr)
	}
}

// TestCalendarAccountsOff: a server without the calendar answers 503 to adding an account.
func TestCalendarAccountsOff(t *testing.T) {
	e := newEnv(t)
	admin := e.admin()
	admin.want(503, "POST", "/api/calendar/accounts", map[string]string{"url": "https://dav.example.invalid/", "username": "a", "password": "b"})
	admin.want(200, "GET", "/api/calendar/accounts", nil)
}

// TestCalendarEventWrites: an event added from goarmin lands in the CalDAV calendar and on the
// Calendar page; an edit changes only what was sent; a change made in the calendar app meanwhile
// is a 409 with the event as it is now; a repeating event, a read-only calendar and another
// account's event are refused; a delete removes it everywhere.
func TestCalendarEventWrites(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	start := now.Add(26 * time.Hour).Truncate(time.Minute)
	srv := caltest.Start(t, "anna", "app-pass", []string{"home", "birthdays"}, map[string]caltest.Calendar{
		"home": {Name: "Home", Objects: []string{icsEvent("s1", "Choir", "DTSTART:"+utc(start.Add(2*time.Hour)),
			"DTEND:"+utc(start.Add(3*time.Hour)), "RRULE:FREQ=WEEKLY")}},
		"birthdays": {Name: "Birthdays", ReadOnly: true, Objects: []string{icsEvent("b1", "Ada", "DTSTART;VALUE=DATE:"+start.Format("20060102"),
			"DTEND;VALUE=DATE:"+start.AddDate(0, 0, 1).Format("20060102"))}},
	})
	e := newEnvPrep(t, Options{}, func(st *store.Store, dir string, opt *Options) {
		box, err := sealed.Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		opt.Calendar = calfeed.New(calfeed.Options{Store: st, Box: box})
	})
	admin := e.admin()
	acct := decodeJSON[map[string]any](t, admin.want(201, "POST", "/api/calendar/accounts", map[string]string{"url": srv.URL, "username": "anna", "password": "app-pass"}))
	var homeID, bdayID string
	for _, c := range acct["calendars"].([]any) {
		c := c.(map[string]any)
		switch c["name"] {
		case "Home":
			homeID = fmt.Sprint(c["id"])
		case "Birthdays":
			bdayID = fmt.Sprint(c["id"])
			if c["read_only"] != true {
				t.Fatalf("birthdays %v", c)
			}
		}
	}
	page := func() map[string]map[string]any {
		q := "/api/calendar?from=" + now.Format(time.DateOnly) + "&to=" + now.AddDate(0, 0, 6).Format(time.DateOnly)
		out := map[string]map[string]any{}
		for _, d := range decodeJSON[map[string]any](t, admin.want(200, "GET", q, nil))["days"].([]any) {
			for _, ev := range d.(map[string]any)["events"].([]any) {
				ev := ev.(map[string]any)
				out[ev["title"].(string)] = ev
			}
		}
		return out
	}
	got := page()
	if got["Choir"]["editable"] != false || !strings.Contains(fmt.Sprint(got["Choir"]["why_not"]), "repeating") ||
		got["Ada"]["editable"] != false || got["Ada"]["why_not"] != "a read-only calendar" {
		t.Fatalf("before: %v", got)
	}

	// Add.
	ev := decodeJSON[map[string]any](t, admin.want(201, "POST", "/api/calendar/sources/"+homeID+"/events",
		map[string]any{"title": "Dentist", "location": "Main Street 1", "description": "bring the card", "start": start.Unix(), "end": start.Add(time.Hour).Unix()}))
	ref := ev["ref"].(string)
	if ev["editable"] != true || ev["start"] != float64(start.Unix()) {
		t.Fatalf("added %v", ev)
	}
	if got := page(); got["Dentist"] == nil {
		t.Fatalf("not on the page: %v", got)
	}
	paths := srv.Paths("home")
	if len(paths) != 2 {
		t.Fatalf("server holds %v", paths)
	}
	admin.want(400, "POST", "/api/calendar/sources/"+bdayID+"/events", map[string]any{"title": "x", "start": start.Unix(), "end": start.Add(time.Hour).Unix()})
	admin.want(400, "POST", "/api/calendar/sources/"+homeID+"/events", map[string]any{"title": "x"})
	admin.want(400, "POST", "/api/calendar/sources/"+homeID+"/events", map[string]any{"title": "x", "start": start.Unix(), "end": start.Unix()})

	// Edit: only the time; the description on the server stays.
	ev = decodeJSON[map[string]any](t, admin.want(200, "PATCH", "/api/calendar/events/"+ref,
		map[string]any{"start": start.Add(time.Hour).Unix(), "end": start.Add(2 * time.Hour).Unix()}))
	if ev["start"] != float64(start.Add(time.Hour).Unix()) || ev["description"] != "bring the card" {
		t.Fatalf("edited %v", ev)
	}
	var objPath string
	for _, p := range srv.Paths("home") {
		if text, _, _ := srv.Object(p); strings.Contains(text, "SUMMARY:Dentist") {
			objPath = p
			if !strings.Contains(text, "DESCRIPTION:bring the card") || !strings.Contains(text, "SEQUENCE:1") {
				t.Fatalf("on the server:\n%s", text)
			}
		}
	}
	// Changed in the calendar app meanwhile: 409 with the event as it is now.
	srv.Edit(objPath, func(s string) string { return strings.Replace(s, "SUMMARY:Dentist", "SUMMARY:Dentist (phone)", 1) })
	conflict := decodeJSON[map[string]any](t, admin.want(409, "PATCH", "/api/calendar/events/"+ref, map[string]any{"title": "Dentist again"}))
	if cur, _ := conflict["event"].(map[string]any); cur == nil || cur["title"] != "Dentist (phone)" {
		t.Fatalf("conflict %v", conflict)
	}

	// Refused: a series, a read-only calendar's event, another account.
	admin.want(400, "PATCH", "/api/calendar/events/"+got["Choir"]["ref"].(string), map[string]any{"title": "x"})
	admin.want(400, "DELETE", "/api/calendar/events/"+got["Ada"]["ref"].(string), nil)
	admin.want(404, "DELETE", "/api/calendar/events/nonsense", nil)
	bob, _ := e.st.EnsureUser(ctx, "bob@example.invalid", "Bob")
	hash, _ := auth.HashPassword(password)
	_ = e.st.SetPassword(ctx, bob.ID, hash)
	b := e.client()
	b.want(200, "POST", "/api/auth/login", map[string]string{"email": "bob@example.invalid", "password": password})
	b.want(404, "DELETE", "/api/calendar/events/"+ref, nil)
	b.want(404, "POST", "/api/calendar/sources/"+homeID+"/events", map[string]any{"title": "x", "start": start.Unix(), "end": start.Add(time.Hour).Unix()})

	// Delete.
	admin.want(204, "DELETE", "/api/calendar/events/"+ref, nil)
	if _, _, ok := srv.Object(objPath); ok {
		t.Fatal("still on the server")
	}
	if got := page(); got["Dentist (phone)"] != nil {
		t.Fatalf("still on the page: %v", got)
	}
}
