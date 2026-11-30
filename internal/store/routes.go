// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/micavoss/goarmin/pkg/fitwatch"
	"github.com/micavoss/goarmin/pkg/geo"
)

// Planned routes: courses of goarmin's own, drawn on the map, imported from GPX or taken from an
// activity, and sent to a watch as FIT courses (docs/data.md, "Routes"). They are kept apart from
// the courses read off a watch (courses).

// Route is a planned route.
type Route struct {
	ID       int64
	Name     string
	Sport    string // fitwatch.RouteSports
	Points   []fitwatch.RoutePoint
	Marks    []fitwatch.CoursePoint
	Distance float64 // m
	Ascent   float64 // m, from the points' altitudes
	Descent  float64
	Bounds   *geo.Bounds
	Polyline string // simplified, for lists and previews
	Created  time.Time
	Updated  time.Time
}

// routeStats fills r's distance, climb, bounds and preview line from its points.
func routeStats(r *Route) {
	r.Distance, r.Ascent, r.Descent = 0, 0, 0
	pts := make([]geo.Point, len(r.Points))
	for i, p := range r.Points {
		pts[i] = geo.Point{Lat: p.Lat, Lon: p.Lon}
		if i == 0 {
			continue
		}
		r.Distance += geo.Distance(pts[i-1], pts[i])
		if a, b := r.Points[i-1].AltM, p.AltM; a != nil && b != nil {
			if d := *b - *a; d > 0 {
				r.Ascent += d
			} else {
				r.Descent -= d
			}
		}
	}
	r.Bounds = nil
	if b, ok := geo.BoundsOf(pts); ok {
		r.Bounds = &b
	}
	r.Polyline = geo.EncodePolyline(geo.SimplifyTo(pts, 500))
}

// SaveRoute creates r for user (r.ID 0) or replaces user's route r.ID; ErrNotFound if user has no
// such route. Distance, climb, bounds and the preview line are worked out from the points.
func (s *Store) SaveRoute(ctx context.Context, user int64, r Route) (Route, error) {
	routeStats(&r)
	if r.Marks == nil {
		r.Marks = []fitwatch.CoursePoint{}
	}
	pts, err := json.Marshal(r.Points)
	if err != nil {
		return r, err
	}
	marks, err := json.Marshal(r.Marks)
	if err != nil {
		return r, err
	}
	var minLat, minLon, maxLat, maxLon any
	if b := r.Bounds; b != nil {
		minLat, minLon, maxLat, maxLon = b.MinLat, b.MinLon, b.MaxLat, b.MaxLon
	}
	now := s.now().Truncate(time.Second)
	if r.ID == 0 {
		res, err := s.db.W.ExecContext(ctx, `INSERT INTO routes (user_id, name, sport, points, marks, distance_m, ascent_m, descent_m,
			min_lat, min_lon, max_lat, max_lon, polyline, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			user, r.Name, r.Sport, string(pts), string(marks), r.Distance, r.Ascent, r.Descent, minLat, minLon, maxLat, maxLon, r.Polyline,
			now.Unix(), now.Unix())
		if err != nil {
			return r, err
		}
		r.ID, _ = res.LastInsertId()
		r.Created, r.Updated = now, now
		return r, nil
	}
	old, err := s.Route(ctx, user, r.ID)
	if err != nil {
		return r, err
	}
	// The update time names the course file, so an edit within the same second still makes a
	// new one.
	if !now.After(old.Updated) {
		now = old.Updated.Add(time.Second)
	}
	if _, err := s.db.W.ExecContext(ctx, `UPDATE routes SET name = ?, sport = ?, points = ?, marks = ?, distance_m = ?, ascent_m = ?,
		descent_m = ?, min_lat = ?, min_lon = ?, max_lat = ?, max_lon = ?, polyline = ?, updated_at = ? WHERE id = ? AND user_id = ?`,
		r.Name, r.Sport, string(pts), string(marks), r.Distance, r.Ascent, r.Descent, minLat, minLon, maxLat, maxLon, r.Polyline,
		now.Unix(), r.ID, user); err != nil {
		return r, err
	}
	r.Created, r.Updated = old.Created, now
	return r, nil
}

const routeCols = `id, name, sport, points, marks, distance_m, ascent_m, descent_m, min_lat, min_lon, max_lat, max_lon, polyline,
	created_at, updated_at`

func scanRoute(sc interface{ Scan(...any) error }, withPoints bool) (Route, error) {
	var r Route
	var pts, marks string
	var minLat, minLon, maxLat, maxLon sql.NullFloat64
	var created, updated int64
	if err := sc.Scan(&r.ID, &r.Name, &r.Sport, &pts, &marks, &r.Distance, &r.Ascent, &r.Descent, &minLat, &minLon, &maxLat, &maxLon,
		&r.Polyline, &created, &updated); err != nil {
		return r, err
	}
	r.Created, r.Updated = time.Unix(created, 0), time.Unix(updated, 0)
	if minLat.Valid {
		r.Bounds = &geo.Bounds{MinLat: minLat.Float64, MinLon: minLon.Float64, MaxLat: maxLat.Float64, MaxLon: maxLon.Float64}
	}
	if err := json.Unmarshal([]byte(marks), &r.Marks); err != nil {
		return r, err
	}
	if withPoints {
		if err := json.Unmarshal([]byte(pts), &r.Points); err != nil {
			return r, err
		}
	}
	return r, nil
}

// Route returns user's route id with its points; ErrNotFound if user has none of that id.
func (s *Store) Route(ctx context.Context, user, id int64) (Route, error) {
	r, err := scanRoute(s.db.R.QueryRowContext(ctx, `SELECT `+routeCols+` FROM routes WHERE id = ? AND user_id = ?`, id, user), true)
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, err
}

// Routes returns user's routes, the newest change first, without their points.
func (s *Store) Routes(ctx context.Context, user int64) ([]Route, error) {
	rows, err := s.db.R.QueryContext(ctx, `SELECT `+routeCols+` FROM routes WHERE user_id = ? ORDER BY updated_at DESC, id DESC`, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Route
	for rows.Next() {
		r, err := scanRoute(rows, false)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// DeleteRoute removes user's route id and its switches; ErrNotFound if user has none. A course
// already sent stays on the watch (a watch takes no deletes).
func (s *Store) DeleteRoute(ctx context.Context, user, id int64) error {
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM routes WHERE id = ? AND user_id = ?`, id, user)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM route_targets WHERE user_id = ? AND route_id = ?`, user, id)
		return err
	})
}

// SetRouteTarget switches user's route on or off for a watch: on, the next sync sends the route's
// current course if the watch has not got it; off, nothing more is sent (what was sent stays).
func (s *Store) SetRouteTarget(ctx context.Context, user, device, route int64, want bool) error {
	_, err := s.db.W.ExecContext(ctx, `INSERT INTO route_targets (user_id, device_id, route_id, want, updated_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (user_id, device_id, route_id) DO UPDATE SET want = excluded.want, updated_at = excluded.updated_at`,
		user, device, route, want, s.now().Unix())
	return err
}

// RouteSend is a route's standing with one watch: whether it is wanted there and the last push of it.
type RouteSend struct {
	DeviceID int64
	Want     bool
	// The last push, if any: its bytes, whether it went through, and why not.
	SHA256  string
	OK      bool
	Refused bool
	Err     string
	At      time.Time
	Sent    bool // there was a push
}

// RouteSends returns route id's standing with each watch it was wanted on or sent to.
func (s *Store) RouteSends(ctx context.Context, user, id int64) ([]RouteSend, error) {
	key := strconv.FormatInt(id, 10)
	rows, err := s.db.R.QueryContext(ctx, `SELECT d.device_id, COALESCE(t.want, 0), COALESCE(w.sha256, ''), COALESCE(w.ok, 0),
			COALESCE(w.refused, 0), COALESCE(w.error, ''), COALESCE(w.at, 0), w.at IS NOT NULL
		FROM (SELECT device_id FROM route_targets WHERE user_id = ? AND route_id = ?
			UNION SELECT device_id FROM watch_sends WHERE user_id = ? AND reason = ? AND entry_key = ?) d
		LEFT JOIN route_targets t ON t.user_id = ? AND t.route_id = ? AND t.device_id = d.device_id
		LEFT JOIN watch_sends w ON w.user_id = ? AND w.reason = ? AND w.entry_key = ? AND w.device_id = d.device_id
		ORDER BY d.device_id`, user, id, user, SendReasonRoute, key, user, id, user, SendReasonRoute, key)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RouteSend
	for rows.Next() {
		var x RouteSend
		var at int64
		if err := rows.Scan(&x.DeviceID, &x.Want, &x.SHA256, &x.OK, &x.Refused, &x.Err, &at, &x.Sent); err != nil {
			return nil, err
		}
		if x.Sent {
			x.At = time.Unix(at, 0)
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// WantedRoutes returns user's routes switched on for device, with their points and the last push
// of each to it, for the outbox to send those whose current course the watch has not got.
func (s *Store) WantedRoutes(ctx context.Context, user, device int64) ([]Route, map[int64]RouteSend, error) {
	rows, err := s.db.R.QueryContext(ctx, `SELECT r.id FROM routes r JOIN route_targets t ON t.route_id = r.id AND t.user_id = r.user_id
		WHERE r.user_id = ? AND t.device_id = ? AND t.want = 1 ORDER BY t.updated_at, r.id`, user, device)
	if err != nil {
		return nil, nil, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	var out []Route
	last := map[int64]RouteSend{}
	for _, id := range ids {
		r, err := s.Route(ctx, user, id)
		if err != nil {
			return nil, nil, err
		}
		out = append(out, r)
		sends, err := s.RouteSends(ctx, user, id)
		if err != nil {
			return nil, nil, err
		}
		for _, x := range sends {
			if x.DeviceID == device {
				last[id] = x
			}
		}
	}
	return out, last, nil
}
