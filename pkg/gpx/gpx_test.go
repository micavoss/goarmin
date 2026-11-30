// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package gpx

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

const track = `<?xml version="1.0"?>
<gpx version="1.1" xmlns="http://www.topografix.com/GPX/1/1">
 <metadata><name>Outing</name></metadata>
 <wpt lat="47.01" lon="11.0"><ele>1100</ele><name> Top </name></wpt>
 <trk><name>Ridge</name>
  <trkseg><trkpt lat="47.0" lon="11.0"><ele>900</ele></trkpt><trkpt lat="47.01" lon="11.0"><ele>1100</ele></trkpt></trkseg>
  <trkseg><trkpt lat="47.02" lon="11.0"></trkpt></trkseg>
 </trk>
</gpx>`

const route = `<gpx version="1.0"><name>Old style</name><rte><rtept lat="1" lon="2"/><rtept lat="1.1" lon="2.1"/></rte></gpx>`

func TestRead(t *testing.T) {
	f, err := Read(strings.NewReader(track))
	if err != nil {
		t.Fatal(err)
	}
	if f.Name != "Ridge" || len(f.Points) != 3 || f.Points[1].Ele == nil || *f.Points[1].Ele != 1100 || f.Points[2].Ele != nil {
		t.Fatalf("track %+v", f)
	}
	if len(f.Waypoints) != 1 || f.Waypoints[0].Name != "Top" || f.Waypoints[0].Lat != 47.01 {
		t.Fatalf("waypoints %+v", f.Waypoints)
	}
	r, err := Read(strings.NewReader(route))
	if err != nil || r.Name != "Old style" || len(r.Points) != 2 || r.Points[1].Lon != 2.1 {
		t.Fatalf("route %+v %v", r, err)
	}
	for name, doc := range map[string]string{
		"no line":     `<gpx><wpt lat="1" lon="1"/></gpx>`,
		"one point":   `<gpx><trk><trkseg><trkpt lat="1" lon="1"/></trkseg></trk></gpx>`,
		"not gpx":     `{"lat": 1}`,
		"off the map": `<gpx><trk><trkseg><trkpt lat="1" lon="1"/><trkpt lat="95" lon="1"/></trkseg></trk></gpx>`,
	} {
		if _, err := Read(strings.NewReader(doc)); err == nil {
			t.Errorf("%s: read without an error", name)
		} else if name == "no line" && !errors.Is(err, ErrNoPoints) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestWriteReadsBack(t *testing.T) {
	ele := 512.5
	var buf bytes.Buffer
	if err := Write(&buf, "Loop & back", []Point{{Lat: 51, Lon: 7, Ele: &ele}, {Lat: 51.1, Lon: 7.1}}, []Point{{Lat: 51.05, Lon: 7.05, Name: "Water"}}); err != nil {
		t.Fatal(err)
	}
	f, err := Read(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if f.Name != "Loop & back" || len(f.Points) != 2 || *f.Points[0].Ele != 512.5 || len(f.Waypoints) != 1 || f.Waypoints[0].Name != "Water" {
		t.Fatalf("read back %+v", f)
	}
}
