// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package fitwatch

import (
	"bytes"
	"math"
	"time"

	"github.com/muktihari/fit/encoder"
	"github.com/muktihari/fit/profile/mesgdef"
	"github.com/muktihari/fit/profile/typedef"
	"github.com/muktihari/fit/proto"

	"github.com/micavoss/goarmin/pkg/geo"
)

// Writing a route as a FIT course file, the way Gadgetbridge's GPX converter does
// (GpxRouteFileConverter): the watch lists it under Navigation › Courses and follows it.

// RoutePoint is one point of a route: degrees, and the altitude in metres where known.
type RoutePoint struct {
	Lat  float64  `json:"lat"`
	Lon  float64  `json:"lon"`
	AltM *float64 `json:"alt,omitempty"`
}

// routeSports are the sports a route can be planned for, by name, with the FIT sport and sub
// sport its course carries.
var routeSports = map[string][2]uint8{
	"hiking":          {uint8(typedef.SportHiking), uint8(typedef.SubSportGeneric)},
	"walking":         {uint8(typedef.SportWalking), uint8(typedef.SubSportGeneric)},
	"running":         {uint8(typedef.SportRunning), uint8(typedef.SubSportGeneric)},
	"trail_running":   {uint8(typedef.SportRunning), uint8(typedef.SubSportTrail)},
	"cycling":         {uint8(typedef.SportCycling), uint8(typedef.SubSportGeneric)},
	"mountain_biking": {uint8(typedef.SportCycling), uint8(typedef.SubSportMountain)},
}

// RouteSports lists the sport names RouteSport takes.
var RouteSports = []string{"hiking", "walking", "running", "trail_running", "cycling", "mountain_biking"}

// RouteSport is the FIT sport and sub sport of a route's sport name, false for an unknown one.
func RouteSport(name string) (typedef.Sport, typedef.SubSport, bool) {
	s, ok := routeSports[name]
	return typedef.Sport(s[0]), typedef.SubSport(s[1]), ok
}

// Route is a course to write.
type Route struct {
	Name     string
	Sport    typedef.Sport
	SubSport typedef.SubSport
	Points   []RoutePoint
	// Marks are points along the route the watch announces (a summit, water, a turn); their
	// distance from the start is worked out from the nearest route point.
	Marks []CoursePoint
}

// Limits of a written course.
const (
	MaxCourseName   = 40
	MaxCoursePoints = 20000 // longer routes are thinned to this many points
	MaxCourseMarks  = 200
)

// courseSpeed is the pace a course's record times assume, in m/s: the watch's virtual partner
// runs at it. Gadgetbridge uses a walk (1.4 m/s) for every sport.
func courseSpeed(s typedef.Sport) float64 {
	switch s {
	case typedef.SportRunning:
		return 2.8
	case typedef.SportCycling, typedef.SportEBiking:
		return 5.5
	}
	return 1.4
}

// courseMarkTypes are the mark types a written course takes, by the names Course reads.
var courseMarkTypes = map[string]typedef.CoursePoint{
	"generic": typedef.CoursePointGeneric, "summit": typedef.CoursePointSummit, "valley": typedef.CoursePointValley,
	"water": typedef.CoursePointWater, "food": typedef.CoursePointFood, "danger": typedef.CoursePointDanger,
	"left": typedef.CoursePointLeft, "right": typedef.CoursePointRight, "straight": typedef.CoursePointStraight,
	"first_aid": typedef.CoursePointFirstAid, "sprint": typedef.CoursePointSprint, "segment_start": typedef.CoursePointSegmentStart,
	"segment_end": typedef.CoursePointSegmentEnd, "campsite": typedef.CoursePointCampsite, "aid_station": typedef.CoursePointAidStation,
	"rest_area": typedef.CoursePointRestArea, "shelter": typedef.CoursePointShelter, "toilet": typedef.CoursePointToilet,
	"viewpoint": typedef.CoursePointOverlook, "transport": typedef.CoursePointTransport,
}

// CourseMarkTypes lists the mark types EncodeCourse takes.
func CourseMarkTypes() []string {
	out := make([]string, 0, len(courseMarkTypes))
	for k := range courseMarkTypes {
		out = append(out, k)
	}
	return out
}

// EncodeCourse writes r as a FIT course file, message for message as Gadgetbridge writes one:
// file_id (type course), file_creator, course (name, sport), one lap with the totals, the timer
// start, a record per point (a time at the sport's pace, position, distance, altitude), the timer
// stop last (Gadgetbridge: "or some watches will freeze"), then the marks as course points.
func EncodeCourse(r Route, opt EncodeOptions) ([]byte, error) {
	switch {
	case r.Name == "" || len([]rune(r.Name)) > MaxCourseName:
		return nil, invalid("a course needs a name of 1 to %d characters", MaxCourseName)
	case len(r.Points) < 2:
		return nil, invalid("a course needs at least 2 points")
	case len(r.Marks) > MaxCourseMarks:
		return nil, invalid("a course takes at most %d marks", MaxCourseMarks)
	}
	pts := r.Points
	for _, p := range pts {
		if !(geo.Point{Lat: p.Lat, Lon: p.Lon}).Valid() {
			return nil, invalid("a point is off the map: %v, %v", p.Lat, p.Lon)
		}
	}
	if len(pts) > MaxCoursePoints {
		pts = thin(pts, MaxCoursePoints)
	}
	start := opt.Created.Truncate(time.Second)
	speed := courseSpeed(r.Sport)

	var records []proto.Message
	dist := make([]float64, len(pts))
	var total, ascent, descent float64
	at := start
	for i, p := range pts {
		if i > 0 {
			d := geo.Distance(geo.Point{Lat: pts[i-1].Lat, Lon: pts[i-1].Lon}, geo.Point{Lat: p.Lat, Lon: p.Lon})
			total += d
			at = start.Add(time.Duration(total / speed * float64(time.Second)))
			if a, b := pts[i-1].AltM, p.AltM; a != nil && b != nil {
				if up := *b - *a; up > 0 {
					ascent += up
				} else {
					descent -= up
				}
			}
		}
		dist[i] = total
		m := mesgdef.NewRecord(nil)
		m.Timestamp = at.Truncate(time.Second)
		m.SetPositionLatDegrees(p.Lat).SetPositionLongDegrees(p.Lon).SetDistanceScaled(total)
		if p.AltM != nil {
			m.SetAltitudeScaled(*p.AltM).SetEnhancedAltitudeScaled(*p.AltM)
		}
		records = append(records, m.ToMesg(nil))
	}
	end := at.Truncate(time.Second)
	if !end.After(start) {
		end = start.Add(time.Second)
	}

	course := mesgdef.NewCourse(nil)
	course.Name, course.Sport, course.SubSport = r.Name, r.Sport, r.SubSport

	first, last := pts[0], pts[len(pts)-1]
	lap := mesgdef.NewLap(nil)
	lap.Timestamp, lap.StartTime, lap.Sport, lap.SubSport = start, start, r.Sport, r.SubSport
	lap.SetStartPositionLatDegrees(first.Lat).SetStartPositionLongDegrees(first.Lon).
		SetEndPositionLatDegrees(last.Lat).SetEndPositionLongDegrees(last.Lon).
		SetTotalDistanceScaled(total).SetTotalElapsedTimeScaled(end.Sub(start).Seconds()).SetTotalTimerTimeScaled(end.Sub(start).Seconds())
	lap.TotalAscent, lap.TotalDescent = uint16(math.Round(ascent)), uint16(math.Round(descent))

	timer := func(t time.Time, typ typedef.EventType) proto.Message {
		e := mesgdef.NewEvent(nil)
		e.Timestamp, e.Event, e.EventType, e.EventGroup = t, typedef.EventTimer, typ, 0
		return e.ToMesg(nil)
	}

	msgs := []proto.Message{fileID(typedef.FileCourse, opt), fileCreator(1), course.ToMesg(nil), lap.ToMesg(nil), timer(start, typedef.EventTypeStart)}
	msgs = append(msgs, records...)
	msgs = append(msgs, timer(end, typedef.EventTypeStopDisableAll))
	for i, mk := range r.Marks {
		typ, ok := courseMarkTypes[mk.Type]
		if !ok {
			return nil, invalid("unknown mark type %q", mk.Type)
		}
		near := nearest(pts, mk.Lat, mk.Lon)
		cp := mesgdef.NewCoursePoint(nil)
		cp.MessageIndex = typedef.MessageIndex(i)
		cp.Timestamp = start.Add(time.Duration(dist[near] / speed * float64(time.Second))).Truncate(time.Second)
		cp.Type, cp.Name = typ, mk.Name
		cp.SetPositionLatDegrees(mk.Lat).SetPositionLongDegrees(mk.Lon).SetDistanceScaled(dist[near])
		msgs = append(msgs, cp.ToMesg(nil))
	}

	var buf bytes.Buffer
	if err := encoder.New(&buf, encoder.WithBigEndian()).Encode(&proto.FIT{Messages: msgs}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// nearest is the index of the point of pts closest to (lat, lon).
func nearest(pts []RoutePoint, lat, lon float64) int {
	best, bestD := 0, math.Inf(1)
	for i, p := range pts {
		if d := geo.Distance(geo.Point{Lat: p.Lat, Lon: p.Lon}, geo.Point{Lat: lat, Lon: lon}); d < bestD {
			best, bestD = i, d
		}
	}
	return best
}

// thin keeps max points of pts, evenly spaced, the first and the last among them.
func thin(pts []RoutePoint, max int) []RoutePoint {
	out := make([]RoutePoint, 0, max)
	step := float64(len(pts)-1) / float64(max-1)
	for i := 0; i < max; i++ {
		out = append(out, pts[int(math.Round(float64(i)*step))])
	}
	return out
}
