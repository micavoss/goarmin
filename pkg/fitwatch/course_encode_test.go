// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package fitwatch

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/muktihari/fit/profile/typedef"

	"github.com/micavoss/goarmin/pkg/geo"
)

func alt(m float64) *float64 { return &m }

// TestEncodeCourseRoundTrip: a written course reads back as the course it describes: name,
// sport, distance, climb, the track point for point and the marks.
func TestEncodeCourseRoundTrip(t *testing.T) {
	now := time.Now()
	pts := []RoutePoint{{Lat: 47.5, Lon: 11.0, AltM: alt(800)}, {Lat: 47.505, Lon: 11.004, AltM: alt(950)}, {Lat: 47.51, Lon: 11.01, AltM: alt(900)}}
	r := Route{Name: "Hut and back", Sport: typedef.SportHiking, Points: pts,
		Marks: []CoursePoint{{Type: "summit", Name: "Top", Lat: 47.505, Lon: 11.004}}}
	b, err := EncodeCourse(r, EncodeOptions{Serial: 7, Created: now})
	if err != nil {
		t.Fatal(err)
	}
	f, err := Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	if f.Type != typedef.FileCourse || f.Course == nil {
		t.Fatalf("file type %v, course %v", f.Type, f.Course)
	}
	c := f.Course
	want := geo.Distance(geo.Point{Lat: 47.5, Lon: 11.0}, geo.Point{Lat: 47.505, Lon: 11.004}) +
		geo.Distance(geo.Point{Lat: 47.505, Lon: 11.004}, geo.Point{Lat: 47.51, Lon: 11.01})
	if c.Name != "Hut and back" || c.Sport != "hiking" || math.Abs(c.DistanceM-want) > 0.1 || c.AscentM != 150 || c.DescentM != 50 {
		t.Fatalf("course %+v, want distance %.2f", c, want)
	}
	if len(c.Track.Lat) != 3 || math.Abs(c.Track.Lat[1]-47.505) > 1e-6 || math.Abs(c.Track.Lon[2]-11.01) > 1e-6 ||
		math.Abs(c.Track.Altitude[1]-950) > 0.2 {
		t.Fatalf("track %+v", c.Track)
	}
	for i := 1; i < len(c.Track.Time); i++ {
		if c.Track.Time[i] <= c.Track.Time[i-1] {
			t.Fatalf("record times do not rise: %v", c.Track.Time)
		}
	}
	if len(c.Points) != 1 || c.Points[0].Type != "summit" || c.Points[0].Name != "Top" ||
		math.Abs(c.Points[0].DistanceM-c.Track.Distance[1]) > 0.1 {
		t.Fatalf("marks %+v", c.Points)
	}
}

// TestEncodeCourseLimits: a course needs a name and two points on the map; unknown marks are
// refused; a route longer than MaxCoursePoints is thinned, keeping its ends.
func TestEncodeCourseLimits(t *testing.T) {
	opt := EncodeOptions{Serial: 1, Created: time.Now()}
	two := []RoutePoint{{Lat: 1, Lon: 1}, {Lat: 1.001, Lon: 1.001}}
	for _, tc := range []struct {
		name string
		r    Route
	}{
		{"no name", Route{Points: two}},
		{"a long name", Route{Name: "a name that is far too long for any watch to show", Points: two}},
		{"one point", Route{Name: "x", Points: two[:1]}},
		{"off the map", Route{Name: "x", Points: []RoutePoint{{Lat: 91, Lon: 1}, {Lat: 1, Lon: 1}}}},
		{"an unknown mark", Route{Name: "x", Points: two, Marks: []CoursePoint{{Type: "dragon", Lat: 1, Lon: 1}}}},
	} {
		if _, err := EncodeCourse(tc.r, opt); !errors.Is(err, ErrInvalidWorkout) {
			t.Errorf("%s: %v, want an invalid-course error", tc.name, err)
		}
	}

	long := make([]RoutePoint, MaxCoursePoints+5000)
	for i := range long {
		long[i] = RoutePoint{Lat: 47 + float64(i)*1e-5, Lon: 11}
	}
	b, err := EncodeCourse(Route{Name: "long", Sport: typedef.SportRunning, Points: long}, opt)
	if err != nil {
		t.Fatal(err)
	}
	f, err := Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	tr := f.Course.Track
	if len(tr.Lat) != MaxCoursePoints || math.Abs(tr.Lat[0]-47) > 1e-6 || math.Abs(tr.Lat[len(tr.Lat)-1]-long[len(long)-1].Lat) > 1e-6 {
		t.Fatalf("thinned to %d points, ends %v and %v", len(tr.Lat), tr.Lat[0], tr.Lat[len(tr.Lat)-1])
	}
}
