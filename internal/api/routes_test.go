// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package api

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/micavoss/goarmin/internal/outbox"
	"github.com/micavoss/goarmin/internal/store"
)

// TestRoutesAPI: a route is planned, checked, listed, changed and switched on for a watch (a sync
// starts); a recorded push shows it on the watch; GPX goes in and out; an activity becomes a
// route; another account sees nothing, and a scale takes no route.
func TestRoutesAPI(t *testing.T) {
	node := &stubNode{}
	e := newEnvWith(t, node)
	admin := e.admin()
	e.healthData("admin@example.invalid")
	ctx := context.Background()
	a, _ := e.st.UserByEmail(ctx, "admin@example.invalid")
	devs, _ := e.st.UserDevices(ctx, a.ID)
	watch := devs[0]
	if _, err := e.st.EnsureDevice(ctx, store.Device{UnitID: watch.UnitID, Address: "aa:bb:cc:dd:ee:03"}); err != nil {
		t.Fatal(err)
	}

	pts := []map[string]any{{"lat": 47.0, "lon": 11.0, "alt": 900}, {"lat": 47.01, "lon": 11.0, "alt": 1100}, {"lat": 47.02, "lon": 11.0}}
	admin.want(400, "POST", "/api/routes", map[string]any{"name": "One", "sport": "hiking", "points": pts[:1]})
	admin.want(400, "POST", "/api/routes", map[string]any{"name": "Bad", "sport": "skydiving", "points": pts})
	admin.want(400, "POST", "/api/routes", map[string]any{"name": "Marks", "sport": "hiking", "points": pts,
		"marks": []map[string]any{{"type": "dragon", "lat": 47.01, "lon": 11.0}}})
	rt := decodeJSON[map[string]any](t, admin.want(201, "POST", "/api/routes", map[string]any{"name": " Ridge ", "sport": "hiking",
		"points": pts, "marks": []map[string]any{{"type": "summit", "name": "Top", "lat": 47.01, "lon": 11.0}}}))
	id := fmt.Sprint(rt["id"])
	if rt["name"] != "Ridge" || rt["ascent_m"] != float64(200) || len(rt["points"].([]any)) != 3 || len(rt["watches"].([]any)) != 0 {
		t.Fatalf("created %v", rt)
	}
	list := decodeJSON[[]map[string]any](t, admin.want(200, "GET", "/api/routes", nil))
	if len(list) != 1 || list[0]["points"] != nil || list[0]["polyline"] == "" {
		t.Fatalf("list %v", list)
	}
	ch := decodeJSON[map[string]any](t, admin.want(200, "PATCH", "/api/routes/"+id, map[string]any{"name": "Ridge loop"}))
	if ch["name"] != "Ridge loop" || ch["sport"] != "hiking" || len(ch["points"].([]any)) != 3 || ch["updated_at"].(float64) <= rt["updated_at"].(float64) {
		t.Fatalf("patched %v", ch)
	}

	on := decodeJSON[map[string]any](t, admin.want(200, "PUT", "/api/routes/"+id+"/watches/"+fmt.Sprint(watch.ID), map[string]bool{"on": true}))
	w0 := on["watches"].([]any)[0].(map[string]any)
	if w0["state"] != "waiting" || w0["want"] != true || len(node.synced) != 1 {
		t.Fatalf("switched on: %v, syncs %v", on["watches"], node.synced)
	}
	files, err := outbox.Build(ctx, e.st, nil, a.ID, watch.ID)
	if err != nil || len(files) != 1 || files[0].Type != outbox.CourseType {
		t.Fatalf("outbox %+v %v", files, err)
	}
	if err := outbox.Record(ctx, e.st, a.ID, watch.ID, []outbox.Result{{Key: files[0].Key, SHA256: outbox.SHA256(files[0].Data), UID: "u1"}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	got := decodeJSON[map[string]any](t, admin.want(200, "GET", "/api/routes/"+id, nil))
	if s := got["watches"].([]any)[0].(map[string]any); s["state"] != "on_watch" || s["at"] == nil {
		t.Fatalf("after the push: %v", s)
	}
	ch = decodeJSON[map[string]any](t, admin.want(200, "PATCH", "/api/routes/"+id, map[string]any{"sport": "trail_running"}))
	if s := ch["watches"].([]any)[0].(map[string]any); s["state"] != "waiting" {
		t.Fatalf("after an edit: %v", s)
	}

	gpxDoc := `<gpx version="1.1"><wpt lat="51.05" lon="7.05"><name>Water</name></wpt><trk><name>From GPX</name><trkseg>
		<trkpt lat="51.0" lon="7.0"><ele>100</ele></trkpt><trkpt lat="51.1" lon="7.1"><ele>120</ele></trkpt></trkseg></trk></gpx>`
	imp := decodeJSON[map[string]any](t, admin.want(201, "POST", "/api/routes/import?sport=walking", []byte(gpxDoc)))
	if imp["name"] != "From GPX" || imp["sport"] != "walking" || len(imp["marks"].([]any)) != 1 {
		t.Fatalf("imported %v", imp)
	}
	admin.want(400, "POST", "/api/routes/import", []byte("not xml"))
	out := string(admin.want(200, "GET", "/api/routes/"+fmt.Sprint(imp["id"])+"/gpx", nil))
	if !strings.Contains(out, `<name>From GPX</name>`) || strings.Count(out, "<trkpt") != 2 || !strings.Contains(out, "<name>Water</name>") {
		t.Fatalf("gpx export:\n%s", out)
	}

	acts := decodeJSON[map[string]any](t, admin.want(200, "GET", "/api/activities", nil))
	items := acts["items"].([]any)
	act := fmt.Sprint(items[0].(map[string]any)["id"])
	fromAct := decodeJSON[map[string]any](t, admin.want(201, "POST", "/api/activities/"+act+"/route", nil))
	if fromAct["sport"] != "running" || len(fromAct["points"].([]any)) != 30 {
		t.Fatalf("route from the activity %v", fromAct)
	}

	inv := decodeJSON[map[string]any](t, admin.want(201, "POST", "/api/admin/invites", map[string]string{}))
	b := e.client()
	b.want(201, "POST", "/api/invites/"+strings.TrimPrefix(inv["url"].(string), public+"/invite/")+"/accept",
		map[string]string{"email": "b@example.invalid", "password": password})
	b.want(404, "GET", "/api/routes/"+id, nil)
	b.want(404, "PATCH", "/api/routes/"+id, map[string]any{"name": "Mine"})
	b.want(404, "PUT", "/api/routes/"+id+"/watches/"+fmt.Sprint(watch.ID), map[string]bool{"on": true})
	b.want(404, "DELETE", "/api/routes/"+id, nil)
	if l := decodeJSON[[]map[string]any](t, b.want(200, "GET", "/api/routes", nil)); len(l) != 0 {
		t.Fatalf("another account lists %v", l)
	}

	scale, err := e.st.EnsureDevice(ctx, store.Device{UnitID: 4244, Product: 3461})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.AssignIfUnowned(ctx, scale.ID, a.ID); err != nil {
		t.Fatal(err)
	}
	admin.want(409, "PUT", "/api/routes/"+id+"/watches/"+fmt.Sprint(scale.ID), map[string]bool{"on": true})
	admin.want(204, "DELETE", "/api/routes/"+id, nil)
	admin.want(404, "GET", "/api/routes/"+id, nil)
}
