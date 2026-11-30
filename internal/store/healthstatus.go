// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package store

import (
	"context"
	"math"
	"sort"
	"time"

	"github.com/micavoss/goarmin/pkg/garmin/wellness"
)

// Health status computed from the watch's own nights (docs/data.md, "Health status"). A Garmin
// Connect export carries Garmin's verdict per night; for every night it lacks, goarmin works the
// verdict out itself from what the watch recorded, so the health status needs no Garmin at all.
//
// The rule was fitted against 362 exported nights: a night's value is the watch's own nightly
// figure (HRV, skin temperature) or the mean of its samples during the longest sleep that ended
// that day (heart rate, breathing, SpO2); the personal range is the mean ± k standard deviations
// of the nights with a value among the 90 days before, once there are at least 17 of them.
// On nights with watch data the verdict matched Garmin's on 98 to 99.7% of them.

// Health status sources.
const (
	HealthStatusExport  = "export"  // Garmin's verdict, from a Garmin Connect export
	HealthStatusGoarmin = "goarmin" // computed by goarmin from the watch's nights
)

const (
	healthWindowDays = 90 // the baseline looks at the nights of the 90 days before
	healthMinNights  = 17 // nights a baseline needs; fewer is "onboarding", as with Garmin
)

// healthMetric is one health status metric, named as in the Garmin export.
type healthMetric struct {
	name   string
	digits int     // decimals the value and its range are rounded to
	k      float64 // the range is mean ± k population standard deviations
}

// healthMetrics in the order the API lists them. SpO2's k is not fitted: the export this was
// fitted on never rated SpO2, because pulse ox was off at night.
var healthMetrics = []healthMetric{
	{name: "hr", digits: 0, k: 2.0},
	{name: "hrv", digits: 0, k: 1.75},
	{name: "respiration", digits: 1, k: 2.25},
	{name: "skin_temp_c", digits: 1, k: 2.25},
	{name: "spo2", digits: 0, k: 2.0},
}

// healthNights maps a metric to its nightly value by wake-up day.
type healthNights map[string]map[string]float64

func (n healthNights) set(metric, day string, v float64) {
	if n[metric] == nil {
		n[metric] = map[string]float64{}
	}
	n[metric][day] = v
}

// nightlyHealthValues returns user's nightly values for days in [from - 90 days, to], rounded as
// the metric is shown. Nights without the data have no entry.
func (s *Store) nightlyHealthValues(ctx context.Context, user int64, from, to string) (healthNights, error) {
	lo := addDays(from, -healthWindowDays)
	nights := healthNights{}
	digits := map[string]int{}
	for _, m := range healthMetrics {
		digits[m.name] = m.digits
	}
	put := func(metric, day string, v float64) { nights.set(metric, day, roundTo(v, digits[metric])) }

	// The mean of a sample kind over the longest sleep of each day (the same night health.go
	// summarises), as a float: HRV comes in ms ×128 and respiration in breaths ×100.
	avg := func(kind wellness.Kind) (map[string]float64, error) {
		rows, err := s.db.R.QueryContext(ctx, `WITH n AS (
				SELECT day, start_ts, end_ts, ROW_NUMBER() OVER (PARTITION BY day ORDER BY end_ts - start_ts DESC, start_ts) AS rn
				FROM sleep_sessions WHERE user_id = ? AND day >= ? AND day <= ?)
			SELECT n.day, AVG(x.value) FROM n JOIN samples x ON x.user_id = ? AND x.kind = ? AND x.ts >= n.start_ts AND x.ts < n.end_ts
			WHERE n.rn = 1 AND x.value > 0 GROUP BY n.day`, user, lo, to, user, kind)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		out := map[string]float64{}
		for rows.Next() {
			var day string
			var v float64
			if err := rows.Scan(&day, &v); err != nil {
				return nil, err
			}
			out[day] = v
		}
		return out, rows.Err()
	}
	for _, k := range []struct {
		metric string
		kind   wellness.Kind
		scale  float64
	}{{"hr", wellness.HeartRate, 1}, {"respiration", wellness.Respiration, 100}, {"spo2", wellness.SpO2, 1}, {"hrv", wellness.HRV, 128}} {
		vals, err := avg(k.kind)
		if err != nil {
			return nil, err
		}
		for day, v := range vals {
			put(k.metric, day, v/k.scale)
		}
	}

	// The watch's own nightly HRV (Garmin's health status shows exactly this figure) wins over
	// the mean of the 5-minute samples, which only fills nights without it.
	hrv, err := s.HRVNights(ctx, user, lo, to)
	if err != nil {
		return nil, err
	}
	for day, h := range hrv {
		if h.LastNightMs != nil && *h.LastNightMs > 0 {
			put("hrv", day, *h.LastNightMs)
		}
	}
	skin, err := s.SkinTempNights(ctx, user, lo, to)
	if err != nil {
		return nil, err
	}
	for _, n := range skin {
		if n.DeviationC != nil {
			put("skin_temp_c", n.Day, *n.DeviationC)
		}
	}
	return nights, nil
}

// computeHealthStatus returns the health status of each metric on each day in [from, to] that has
// a nightly value, judged against the nights of the 90 days before (the day itself excluded).
func computeHealthStatus(nights healthNights, from, to string) []HealthStatusDay {
	var out []HealthStatusDay
	for _, m := range healthMetrics {
		vals := nights[m.name]
		for day, v := range vals {
			if day < from || day > to {
				continue
			}
			value := v
			h := HealthStatusDay{Day: day, Metric: m.name, Source: HealthStatusGoarmin, Value: &value, Status: "onboarding"}
			var base []float64
			for i := 1; i <= healthWindowDays; i++ {
				if b, ok := vals[addDays(day, -i)]; ok {
					base = append(base, b)
				}
			}
			if len(base) >= healthMinNights {
				mean, sd := meanSD(base)
				low, high := roundTo(mean-m.k*sd, m.digits), roundTo(mean+m.k*sd, m.digits)
				h.Low, h.High = &low, &high
				switch {
				case v < low:
					h.Status = "below"
				case v > high:
					h.Status = "above"
				default:
					h.Status = "in_range"
				}
				if high > low {
					pct := math.Round(math.Min(100, math.Max(0, (v-low)/(high-low)*100)))
					h.Pct = &pct
				}
			}
			out = append(out, h)
		}
	}
	sortHealthStatus(out)
	return out
}

// sortHealthStatus orders rows by day, then metric, as the export rows come.
func sortHealthStatus(rows []HealthStatusDay) {
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Day != rows[j].Day {
			return rows[i].Day < rows[j].Day
		}
		return rows[i].Metric < rows[j].Metric
	})
}

// meanSD returns the mean and the population standard deviation of xs (not empty).
func meanSD(xs []float64) (mean, sd float64) {
	for _, x := range xs {
		mean += x
	}
	mean /= float64(len(xs))
	for _, x := range xs {
		sd += (x - mean) * (x - mean)
	}
	return mean, math.Sqrt(sd / float64(len(xs)))
}

// roundTo rounds x to the given number of decimals, halves away from zero.
func roundTo(x float64, digits int) float64 {
	p := math.Pow(10, float64(digits))
	return math.Round(x*p) / p
}

// addDays returns the day n days after day (n may be negative); a malformed day is returned as is.
func addDays(day string, n int) string {
	t, err := time.Parse(time.DateOnly, day)
	if err != nil {
		return day
	}
	return t.AddDate(0, 0, n).Format(time.DateOnly)
}
