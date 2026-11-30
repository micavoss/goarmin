// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package outbox

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/micavoss/goarmin/internal/store"
	"github.com/micavoss/goarmin/pkg/fitwatch"
)

// TestRouteOutbox: a route switched on for a watch goes out as a course once; after the watch
// took it, not again; after an edit, again (a new course); a refused course waits for an edit.
func TestRouteOutbox(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "goarmin.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now().Truncate(time.Second)
	st.SetClock(func() time.Time { return now })
	u, err := st.EnsureUser(ctx, "a@example.invalid", "")
	if err != nil {
		t.Fatal(err)
	}
	const watch = 7
	r, err := st.SaveRoute(ctx, u.ID, store.Route{Name: "Loop", Sport: "running",
		Points: []fitwatch.RoutePoint{{Lat: 51.0, Lon: 7.0}, {Lat: 51.005, Lon: 7.005}, {Lat: 51.0, Lon: 7.01}}})
	if err != nil {
		t.Fatal(err)
	}
	courses := func() []File {
		t.Helper()
		files, err := Build(ctx, st, nil, u.ID, watch)
		if err != nil {
			t.Fatal(err)
		}
		var out []File
		for _, f := range files {
			if f.Type == CourseType {
				out = append(out, f)
			}
		}
		return out
	}
	if got := courses(); len(got) != 0 {
		t.Fatalf("a route nobody switched on went out: %+v", got)
	}
	if err := st.SetRouteTarget(ctx, u.ID, watch, r.ID, true); err != nil {
		t.Fatal(err)
	}
	got := courses()
	if len(got) != 1 || !got[0].Announce || got[0].Key != Key(store.SendReasonRoute, "1") {
		t.Fatalf("outbox %+v", got)
	}
	if f, err := fitwatch.Decode(got[0].Data); err != nil || f.Course == nil || f.Course.Name != "Loop" || f.Course.Sport != "running" {
		t.Fatalf("the course file: %v %v", f, err)
	}
	if again := courses(); string(again[0].Data) != string(got[0].Data) {
		t.Fatal("the same route version gave different bytes")
	}

	took := Result{Key: got[0].Key, SHA256: SHA256(got[0].Data), UID: "456c372a00000062-010000000000048c"}
	if err := Record(ctx, st, u.ID, watch, []Result{took}, now); err != nil {
		t.Fatal(err)
	}
	if left := courses(); len(left) != 0 {
		t.Fatalf("sent again after the watch took it: %+v", left)
	}

	r.Name = "Loop, longer"
	if _, err := st.SaveRoute(ctx, u.ID, r); err != nil {
		t.Fatal(err)
	}
	edited := courses()
	if len(edited) != 1 || string(edited[0].Data) == string(got[0].Data) {
		t.Fatalf("an edited route did not go out as a new course: %+v", edited)
	}
	refused := Result{Key: edited[0].Key, SHA256: SHA256(edited[0].Data), Err: "refused", Refused: true}
	if err := Record(ctx, st, u.ID, watch, []Result{refused}, now); err != nil {
		t.Fatal(err)
	}
	if left := courses(); len(left) != 0 {
		t.Fatalf("a refused course was retried: %+v", left)
	}
	sends, err := st.RouteSends(ctx, u.ID, r.ID)
	if err != nil || len(sends) != 1 || !sends[0].Refused || sends[0].OK {
		t.Fatalf("sends %+v %v", sends, err)
	}
}
