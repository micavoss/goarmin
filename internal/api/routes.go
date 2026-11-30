// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package api

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/muktihari/fit/profile/typedef"

	"github.com/micavoss/goarmin/internal/outbox"
	"github.com/micavoss/goarmin/internal/store"
	"github.com/micavoss/goarmin/pkg/fitwatch"
	"github.com/micavoss/goarmin/pkg/geo"
	"github.com/micavoss/goarmin/pkg/gpx"
)

// Planned routes (docs/api.md, "Routes"): courses of goarmin's own, drawn on the map, imported
// from GPX or taken from an activity, and sent to a watch as FIT courses at its next sync.

// Limits of a planned route.
const (
	maxRoutePoints   = 5000 // a GPX or an activity is thinned to this many points
	maxRouteFromAct  = 2000 // an activity's track becomes a route of at most this many points
	maxRouteGPXBytes = 16 << 20
)

// routeWatch is a route's state on one watch.
type routeWatch struct {
	DeviceID int64  `json:"device_id"`
	Want     bool   `json:"want"`
	State    string `json:"state"` // waiting, on_watch, older_on_watch, refused, failed, none
	At       *int64 `json:"at,omitempty"`
	Error    string `json:"error,omitempty"`
}

func routeState(cur string, x store.RouteSend) routeWatch {
	out := routeWatch{DeviceID: x.DeviceID, Want: x.Want, State: "none"}
	if x.Sent {
		at := x.At.Unix()
		out.At = &at
	}
	switch {
	case x.Sent && x.SHA256 == cur && x.OK:
		out.State = "on_watch"
	case x.Sent && x.SHA256 == cur && x.Refused:
		out.State, out.Error = "refused", x.Err
	case x.Want && x.Sent && x.SHA256 == cur:
		out.State, out.Error = "failed", x.Err // tried again at the next sync
	case x.Want:
		out.State = "waiting"
	case x.Sent && x.OK:
		out.State = "older_on_watch"
	}
	return out
}

func boundsJSON(b *geo.Bounds) any {
	if b == nil {
		return nil
	}
	return map[string]float64{"min_lat": b.MinLat, "min_lon": b.MinLon, "max_lat": b.MaxLat, "max_lon": b.MaxLon}
}

// routeJSON is a route as the API shows it; withPoints adds its points (a single route).
func (s *Server) routeJSON(r *http.Request, u store.User, rt store.Route, withPoints bool) (map[string]any, error) {
	full := rt
	if rt.Points == nil {
		var err error
		if full, err = s.st.Route(r.Context(), u.ID, rt.ID); err != nil {
			return nil, err
		}
	}
	data, err := outbox.RouteFile(full)
	if err != nil {
		return nil, err
	}
	cur := outbox.SHA256(data)
	sends, err := s.st.RouteSends(r.Context(), u.ID, rt.ID)
	if err != nil {
		return nil, err
	}
	watches := []routeWatch{}
	for _, x := range sends {
		watches = append(watches, routeState(cur, x))
	}
	out := map[string]any{"id": rt.ID, "name": rt.Name, "sport": rt.Sport, "distance_m": math.Round(rt.Distance*10) / 10,
		"ascent_m": math.Round(rt.Ascent), "descent_m": math.Round(rt.Descent), "bounds": boundsJSON(rt.Bounds), "polyline": rt.Polyline,
		"marks": rt.Marks, "created_at": rt.Created.Unix(), "updated_at": rt.Updated.Unix(), "watches": watches}
	if withPoints {
		out["points"] = full.Points
	}
	return out, nil
}

// routeBody is what a client sends to create or change a route; a PATCH may leave fields out.
type routeBody struct {
	Name   *string                 `json:"name"`
	Sport  *string                 `json:"sport"`
	Points *[]fitwatch.RoutePoint  `json:"points"`
	Marks  *[]fitwatch.CoursePoint `json:"marks"`
}

// checkRoute says what is wrong with rt, in words for the person drawing it ("" if nothing).
func checkRoute(rt store.Route) string {
	switch n := utf8.RuneCountInString(strings.TrimSpace(rt.Name)); {
	case n == 0 || n > fitwatch.MaxCourseName:
		return fmt.Sprintf("a route needs a name of 1 to %d characters", fitwatch.MaxCourseName)
	case strings.ContainsAny(rt.Name, "\x00\r\n"):
		return "the name must be on one line"
	}
	if _, _, ok := fitwatch.RouteSport(rt.Sport); !ok {
		return "sport must be one of " + strings.Join(fitwatch.RouteSports, ", ")
	}
	if len(rt.Points) < 2 || len(rt.Points) > maxRoutePoints {
		return fmt.Sprintf("a route needs 2 to %d points", maxRoutePoints)
	}
	for _, p := range rt.Points {
		if !(geo.Point{Lat: p.Lat, Lon: p.Lon}).Valid() || (p.AltM != nil && (math.IsNaN(*p.AltM) || math.Abs(*p.AltM) > 10000)) {
			return "a point is off the map"
		}
	}
	if len(rt.Marks) > fitwatch.MaxCourseMarks {
		return fmt.Sprintf("a route takes at most %d marks", fitwatch.MaxCourseMarks)
	}
	types := fitwatch.CourseMarkTypes()
	for _, m := range rt.Marks {
		if !slices.Contains(types, m.Type) {
			return "a mark's type must be one of " + strings.Join(types, ", ")
		}
		if utf8.RuneCountInString(m.Name) > 30 || !(geo.Point{Lat: m.Lat, Lon: m.Lon}).Valid() {
			return "a mark needs a place on the map and a name of at most 30 characters"
		}
	}
	return ""
}

func (s *Server) userRoute(w http.ResponseWriter, r *http.Request, u store.User) (store.Route, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusNotFound, "no such route")
		return store.Route{}, false
	}
	rt, err := s.st.Route(r.Context(), u.ID, id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "no such route")
		return rt, false
	}
	if err != nil {
		s.internalError(w, r, err)
		return rt, false
	}
	return rt, true
}

// saveRoute checks rt, saves it and answers with it (status code on success).
func (s *Server) saveRoute(w http.ResponseWriter, r *http.Request, u store.User, rt store.Route, code int) {
	rt.Name = strings.TrimSpace(rt.Name)
	if msg := checkRoute(rt); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	saved, err := s.st.SaveRoute(r.Context(), u.ID, rt)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out, err := s.routeJSON(r, u, saved, true)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, code, out)
}

func (s *Server) listRoutes(w http.ResponseWriter, r *http.Request, u store.User) {
	list, err := s.st.Routes(r.Context(), u.ID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := []map[string]any{}
	for _, rt := range list {
		j, err := s.routeJSON(r, u, rt, false)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		out = append(out, j)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) getRoute(w http.ResponseWriter, r *http.Request, u store.User) {
	rt, ok := s.userRoute(w, r, u)
	if !ok {
		return
	}
	out, err := s.routeJSON(r, u, rt, true)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) createRoute(w http.ResponseWriter, r *http.Request, u store.User) {
	var b routeBody
	if !decode(w, r, &b) {
		return
	}
	rt := store.Route{Sport: "hiking"}
	applyRouteBody(&rt, b)
	s.saveRoute(w, r, u, rt, http.StatusCreated)
}

func applyRouteBody(rt *store.Route, b routeBody) {
	if b.Name != nil {
		rt.Name = *b.Name
	}
	if b.Sport != nil {
		rt.Sport = *b.Sport
	}
	if b.Points != nil {
		rt.Points = *b.Points
	}
	if b.Marks != nil {
		rt.Marks = *b.Marks
	}
}

func (s *Server) patchRoute(w http.ResponseWriter, r *http.Request, u store.User) {
	rt, ok := s.userRoute(w, r, u)
	if !ok {
		return
	}
	var b routeBody
	if !decode(w, r, &b) {
		return
	}
	applyRouteBody(&rt, b)
	s.saveRoute(w, r, u, rt, http.StatusOK)
}

func (s *Server) deleteRoute(w http.ResponseWriter, r *http.Request, u store.User) {
	rt, ok := s.userRoute(w, r, u)
	if !ok {
		return
	}
	if err := s.st.DeleteRoute(r.Context(), u.ID, rt.ID); err != nil {
		s.internalError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// setRouteWatch switches a route on or off for one of the account's watches. On, the watch gets
// the route's course at its next sync, which starts now; off, nothing more is sent, and what the
// watch has stays there (a watch takes no deletes).
func (s *Server) setRouteWatch(w http.ResponseWriter, r *http.Request, u store.User) {
	rt, ok := s.userRoute(w, r, u)
	if !ok {
		return
	}
	dev, err := strconv.ParseInt(r.PathValue("device"), 10, 64)
	if err != nil || dev <= 0 {
		writeError(w, http.StatusNotFound, "no such watch")
		return
	}
	d, err := s.st.OwnedDevice(r.Context(), u.ID, dev)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "no such watch of yours")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if notWatch(w, d) {
		return
	}
	var req struct {
		On *bool `json:"on"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.On == nil {
		writeError(w, http.StatusBadRequest, `say {"on": true} or {"on": false}`)
		return
	}
	if err := s.st.SetRouteTarget(r.Context(), u.ID, d.ID, rt.ID, *req.On); err != nil {
		s.internalError(w, r, err)
		return
	}
	if *req.On && s.opt.Node != nil && d.Address != "" {
		if err := s.opt.Node.Sync(nodehubRequest(d.Address)); err != nil {
			s.log.Info("api: the watch gets the route at its next sync", "device", d.ID, "err", err)
		}
	}
	out, err := s.routeJSON(r, u, rt, true)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// thinRoute keeps at most max points of pts, evenly spaced, with both ends.
func thinRoute(pts []fitwatch.RoutePoint, max int) []fitwatch.RoutePoint {
	if len(pts) <= max {
		return pts
	}
	out := make([]fitwatch.RoutePoint, 0, max)
	step := float64(len(pts)-1) / float64(max-1)
	for i := 0; i < max; i++ {
		out = append(out, pts[int(math.Round(float64(i)*step))])
	}
	return out
}

// importRoute makes a route of a GPX file in the body: its first track (else route), its
// waypoints as marks; ?sport= names the sport (hiking by default), ?name= overrides the name.
func (s *Server) importRoute(w http.ResponseWriter, r *http.Request, u store.User) {
	f, err := gpx.Read(http.MaxBytesReader(w, r.Body, maxRouteGPXBytes))
	if err != nil {
		writeError(w, http.StatusBadRequest, "not a GPX file with a track or route: "+strings.TrimPrefix(err.Error(), "gpx: "))
		return
	}
	rt := store.Route{Name: f.Name, Sport: "hiking"}
	if v := r.URL.Query().Get("sport"); v != "" {
		rt.Sport = v
	}
	if v := strings.TrimSpace(r.URL.Query().Get("name")); v != "" {
		rt.Name = v
	}
	if rt.Name == "" {
		rt.Name = "Imported route"
	}
	if n := []rune(rt.Name); len(n) > fitwatch.MaxCourseName {
		rt.Name = strings.TrimSpace(string(n[:fitwatch.MaxCourseName]))
	}
	for _, p := range f.Points {
		rt.Points = append(rt.Points, fitwatch.RoutePoint{Lat: p.Lat, Lon: p.Lon, AltM: p.Ele})
	}
	rt.Points = thinRoute(rt.Points, maxRoutePoints)
	for _, p := range f.Waypoints {
		if len(rt.Marks) == fitwatch.MaxCourseMarks {
			break
		}
		name := []rune(p.Name)
		if len(name) > 30 {
			name = name[:30]
		}
		rt.Marks = append(rt.Marks, fitwatch.CoursePoint{Type: "generic", Name: string(name), Lat: p.Lat, Lon: p.Lon})
	}
	s.saveRoute(w, r, u, rt, http.StatusCreated)
}

// routeGPX serves a route as a GPX 1.1 track with its marks as waypoints.
func (s *Server) routeGPX(w http.ResponseWriter, r *http.Request, u store.User) {
	rt, ok := s.userRoute(w, r, u)
	if !ok {
		return
	}
	var pts, wpts []gpx.Point
	for _, p := range rt.Points {
		pts = append(pts, gpx.Point{Lat: p.Lat, Lon: p.Lon, Ele: p.AltM})
	}
	for _, m := range rt.Marks {
		wpts = append(wpts, gpx.Point{Lat: m.Lat, Lon: m.Lon, Name: m.Name})
	}
	var buf bytes.Buffer
	if err := gpx.Write(&buf, rt.Name, pts, wpts); err != nil {
		s.internalError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/gpx+xml")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="route-%d.gpx"`, rt.ID))
	_, _ = w.Write(buf.Bytes())
}

// routeSportOf is the route sport closest to an activity's.
func routeSportOf(sport, sub int) string {
	switch typedef.Sport(sport) {
	case typedef.SportRunning:
		if typedef.SubSport(sub) == typedef.SubSportTrail {
			return "trail_running"
		}
		return "running"
	case typedef.SportCycling, typedef.SportEBiking:
		if typedef.SubSport(sub) == typedef.SubSportMountain {
			return "mountain_biking"
		}
		return "cycling"
	case typedef.SportWalking:
		return "walking"
	}
	return "hiking"
}

// activityRoute makes a route of an activity's recorded track, thinned to 2,000 points, named
// after it, for the same sport.
func (s *Server) activityRoute(w http.ResponseWriter, r *http.Request, u store.User) {
	a, ok := s.userActivity(w, r, u)
	if !ok {
		return
	}
	_, data, err := s.st.Stream(r.Context(), u.ID, a.ID)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusConflict, "this activity has no recorded track")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	var cols struct {
		Lat, Lon, Alt []*float64
	}
	if err := json.NewDecoder(io.LimitReader(zr, 256<<20)).Decode(&cols); err != nil {
		s.internalError(w, r, err)
		return
	}
	var pts []fitwatch.RoutePoint
	for i := range cols.Lat {
		if i >= len(cols.Lon) || cols.Lat[i] == nil || cols.Lon[i] == nil {
			continue
		}
		p := fitwatch.RoutePoint{Lat: *cols.Lat[i], Lon: *cols.Lon[i]}
		if i < len(cols.Alt) {
			p.AltM = cols.Alt[i]
		}
		pts = append(pts, p)
	}
	if len(pts) < 2 {
		writeError(w, http.StatusConflict, "this activity has no recorded track")
		return
	}
	name := strings.TrimSpace(a.Name)
	if name == "" {
		name = "Route of " + time.Unix(a.Start, 0).Format(time.DateOnly)
	}
	if n := []rune(name); len(n) > fitwatch.MaxCourseName {
		name = strings.TrimSpace(string(n[:fitwatch.MaxCourseName]))
	}
	s.saveRoute(w, r, u, store.Route{Name: name, Sport: routeSportOf(a.Sport, a.SubSport), Points: thinRoute(pts, maxRouteFromAct)},
		http.StatusCreated)
}
