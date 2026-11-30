// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package store

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/micavoss/goarmin/pkg/fitwatch"
)

func alt(m float64) *float64 { return &m }

// TestRoutes: a route is saved with its distance, climb, bounds and preview worked out, read back
// whole, listed without points, edited (a later update time), switched on for a watch, and
// deleted with its switches; another account sees none of it.
func TestRoutes(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	now := time.Now().Truncate(time.Second)
	st.SetClock(func() time.Time { return now })
	a := person(t, st, "a@example.invalid")
	b := person(t, st, "b@example.invalid")

	r, err := st.SaveRoute(ctx, a.ID, Route{Name: "Ridge", Sport: "hiking",
		Points: []fitwatch.RoutePoint{{Lat: 47.0, Lon: 11.0, AltM: alt(900)}, {Lat: 47.01, Lon: 11.0, AltM: alt(1100)}, {Lat: 47.02, Lon: 11.0, AltM: alt(1000)}},
		Marks:  []fitwatch.CoursePoint{{Type: "summit", Name: "Top", Lat: 47.01, Lon: 11.0}}})
	if err != nil {
		t.Fatal(err)
	}
	if r.ID == 0 || math.Abs(r.Distance-2223.9) > 1 || r.Ascent != 200 || r.Descent != 100 || r.Bounds == nil || r.Bounds.MaxLat != 47.02 ||
		r.Polyline == "" || !r.Updated.Equal(now) {
		t.Fatalf("saved %+v", r)
	}
	got, err := st.Route(ctx, a.ID, r.ID)
	if err != nil || len(got.Points) != 3 || *got.Points[1].AltM != 1100 || len(got.Marks) != 1 || got.Marks[0].Name != "Top" {
		t.Fatalf("read back %+v %v", got, err)
	}
	if _, err := st.Route(ctx, b.ID, r.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another account read it: %v", err)
	}
	list, err := st.Routes(ctx, a.ID)
	if err != nil || len(list) != 1 || list[0].Points != nil || list[0].Name != "Ridge" {
		t.Fatalf("list %+v %v", list, err)
	}

	// An edit in the same second still moves the update time on: it names the course file.
	r.Name = "Ridge loop"
	edited, err := st.SaveRoute(ctx, a.ID, r)
	if err != nil || !edited.Updated.After(r.Updated) || !edited.Created.Equal(r.Created) {
		t.Fatalf("edited %+v %v", edited, err)
	}
	if _, err := st.SaveRoute(ctx, b.ID, r); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another account edited it: %v", err)
	}

	if err := st.SetRouteTarget(ctx, a.ID, 9, r.ID, true); err != nil {
		t.Fatal(err)
	}
	sends, err := st.RouteSends(ctx, a.ID, r.ID)
	if err != nil || len(sends) != 1 || sends[0].DeviceID != 9 || !sends[0].Want || sends[0].Sent {
		t.Fatalf("sends %+v %v", sends, err)
	}
	if err := st.DeleteRoute(ctx, b.ID, r.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another account deleted it: %v", err)
	}
	if err := st.DeleteRoute(ctx, a.ID, r.ID); err != nil {
		t.Fatal(err)
	}
	if sends, _ := st.RouteSends(ctx, a.ID, r.ID); len(sends) != 0 {
		t.Fatalf("switches left after the delete: %+v", sends)
	}
}
