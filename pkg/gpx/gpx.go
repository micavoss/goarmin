// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

// Package gpx reads and writes the part of GPX (1.0 and 1.1) a planned route needs: one line
// of points with their elevation, and waypoints along it.
package gpx

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"
)

// Point is a GPX point: degrees, the elevation in metres where given, and a name for waypoints.
type Point struct {
	Lat, Lon float64
	Ele      *float64
	Name     string
}

// File is what Read takes from a GPX file.
type File struct {
	Name      string  // the track's or route's name, else the metadata's
	Points    []Point // the first track (all its segments), else the first route
	Waypoints []Point
}

// ErrNoPoints is returned for a file without a track or route of at least two points.
var ErrNoPoints = errors.New("gpx: no track or route with at least two points")

type xpt struct {
	Lat  float64  `xml:"lat,attr"`
	Lon  float64  `xml:"lon,attr"`
	Ele  *float64 `xml:"ele"`
	Name string   `xml:"name"`
}

type xgpx struct {
	XMLName  xml.Name `xml:"gpx"`
	Metadata struct {
		Name string `xml:"name"`
	} `xml:"metadata"`
	Name string `xml:"name"` // GPX 1.0 keeps it here
	Wpt  []xpt  `xml:"wpt"`
	Rte  []struct {
		Name  string `xml:"name"`
		Rtept []xpt  `xml:"rtept"`
	} `xml:"rte"`
	Trk []struct {
		Name   string `xml:"name"`
		Trkseg []struct {
			Trkpt []xpt `xml:"trkpt"`
		} `xml:"trkseg"`
	} `xml:"trk"`
}

func valid(p xpt) bool {
	return p.Lat >= -90 && p.Lat <= 90 && p.Lon >= -180 && p.Lon <= 180 && !math.IsNaN(p.Lat) && !math.IsNaN(p.Lon)
}

func conv(in []xpt) ([]Point, error) {
	out := make([]Point, 0, len(in))
	for _, p := range in {
		if !valid(p) {
			return nil, fmt.Errorf("gpx: a point is off the map: %v, %v", p.Lat, p.Lon)
		}
		out = append(out, Point{Lat: p.Lat, Lon: p.Lon, Ele: p.Ele, Name: strings.TrimSpace(p.Name)})
	}
	return out, nil
}

// Read parses a GPX file. It takes the first track with points (its segments joined), else the
// first route, and every waypoint.
func Read(r io.Reader) (File, error) {
	var g xgpx
	if err := xml.NewDecoder(r).Decode(&g); err != nil {
		return File{}, fmt.Errorf("gpx: %w", err)
	}
	f := File{Name: strings.TrimSpace(g.Metadata.Name)}
	if f.Name == "" {
		f.Name = strings.TrimSpace(g.Name)
	}
	var err error
	for _, t := range g.Trk {
		var pts []xpt
		for _, s := range t.Trkseg {
			pts = append(pts, s.Trkpt...)
		}
		if len(pts) >= 2 {
			if f.Points, err = conv(pts); err != nil {
				return File{}, err
			}
			if n := strings.TrimSpace(t.Name); n != "" {
				f.Name = n
			}
			break
		}
	}
	if f.Points == nil {
		for _, rt := range g.Rte {
			if len(rt.Rtept) >= 2 {
				if f.Points, err = conv(rt.Rtept); err != nil {
					return File{}, err
				}
				if n := strings.TrimSpace(rt.Name); n != "" {
					f.Name = n
				}
				break
			}
		}
	}
	if f.Points == nil {
		return File{}, ErrNoPoints
	}
	if f.Waypoints, err = conv(g.Wpt); err != nil {
		return File{}, err
	}
	return f, nil
}

// Write writes name's points as a GPX 1.1 track, with the waypoints before it.
func Write(w io.Writer, name string, pts, waypoints []Point) error {
	type opt struct {
		Lat  float64  `xml:"lat,attr"`
		Lon  float64  `xml:"lon,attr"`
		Ele  *float64 `xml:"ele,omitempty"`
		Name string   `xml:"name,omitempty"`
	}
	type seg struct {
		Trkpt []opt `xml:"trkpt"`
	}
	type trk struct {
		Name   string `xml:"name"`
		Trkseg seg    `xml:"trkseg"`
	}
	doc := struct {
		XMLName xml.Name `xml:"gpx"`
		Version string   `xml:"version,attr"`
		Creator string   `xml:"creator,attr"`
		NS      string   `xml:"xmlns,attr"`
		Wpt     []opt    `xml:"wpt"`
		Trk     trk      `xml:"trk"`
	}{Version: "1.1", Creator: "goarmin", NS: "http://www.topografix.com/GPX/1/1", Trk: trk{Name: name}}
	for _, p := range waypoints {
		doc.Wpt = append(doc.Wpt, opt{Lat: p.Lat, Lon: p.Lon, Ele: p.Ele, Name: p.Name})
	}
	for _, p := range pts {
		doc.Trk.Trkseg.Trkpt = append(doc.Trk.Trkseg.Trkpt, opt{Lat: p.Lat, Lon: p.Lon, Ele: p.Ele})
	}
	if _, err := io.WriteString(w, xml.Header); err != nil {
		return err
	}
	enc := xml.NewEncoder(w)
	enc.Indent("", " ")
	if err := enc.Encode(doc); err != nil {
		return err
	}
	_, err := io.WriteString(w, "\n")
	return err
}
