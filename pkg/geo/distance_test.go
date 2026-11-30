// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package geo

import (
	"math"
	"testing"
)

func TestDistance(t *testing.T) {
	for _, tc := range []struct {
		name string
		a, b Point
		want float64 // metres
		tol  float64
	}{
		{"the same point", Point{51.5, 7.4}, Point{51.5, 7.4}, 0, 1e-9},
		{"one degree of latitude", Point{0, 0}, Point{1, 0}, 111_195, 1},
		{"one degree of longitude at the equator", Point{0, 0}, Point{0, 1}, 111_195, 1},
		{"half a degree of longitude at 60 degrees north", Point{60, 0}, Point{60, 0.5}, 27_798, 2},
	} {
		if got := Distance(tc.a, tc.b); math.Abs(got-tc.want) > tc.tol {
			t.Errorf("%s: %.1f m, want %.1f", tc.name, got, tc.want)
		}
	}
}
