// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package store

import (
	"context"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/micavoss/goarmin/pkg/garmin/gcexport"
	"github.com/micavoss/goarmin/pkg/garmin/wellness"
)

// healthDays returns today's date and a function giving the date n days before it, from the clock.
func healthDays() (string, func(n int) string) {
	today := time.Now().Format(time.DateOnly)
	return today, func(n int) string { return addDays(today, -n) }
}

func healthRow(t *testing.T, rows []HealthStatusDay, day, metric string) HealthStatusDay {
	t.Helper()
	for _, r := range rows {
		if r.Day == day && r.Metric == metric {
			return r
		}
	}
	t.Fatalf("no %s row on %s in %+v", metric, day, rows)
	return HealthStatusDay{}
}

func f(p *float64) float64 {
	if p == nil {
		return math.NaN()
	}
	return *p
}

// TestComputeHealthStatus: the baseline is mean ± k sd of the nights among the 90 days before,
// with at least 17 of them; the verdict comes from the rounded value.
func TestComputeHealthStatus(t *testing.T) {
	today, ago := healthDays()
	// Thirty earlier nights alternating 60 and 62 bpm: mean 61, sd 1, so hr's range (k 2) is 59-63.
	nights := healthNights{}
	for i := 1; i <= 30; i++ {
		nights.set("hr", ago(i), 60+2*float64(i%2))
	}
	for _, tc := range []struct {
		value  float64
		status string
		pct    float64
	}{{61, "in_range", 50}, {63, "in_range", 100}, {64, "above", 100}, {58, "below", 0}} {
		nights.set("hr", today, tc.value)
		r := healthRow(t, computeHealthStatus(nights, today, today), today, "hr")
		if r.Source != HealthStatusGoarmin || r.Status != tc.status || f(r.Low) != 59 || f(r.High) != 63 || f(r.Pct) != tc.pct || f(r.Value) != tc.value {
			t.Errorf("value %v: %+v low %v high %v pct %v", tc.value, r, f(r.Low), f(r.High), f(r.Pct))
		}
	}

	// Only 16 nights before: still onboarding, no range.
	few := healthNights{}
	for i := 1; i <= 16; i++ {
		few.set("respiration", ago(i), 15)
	}
	few.set("respiration", today, 15.2)
	if r := healthRow(t, computeHealthStatus(few, today, today), today, "respiration"); r.Status != "onboarding" || r.Low != nil || r.High != nil || r.Pct != nil {
		t.Errorf("16 nights: %+v", r)
	}
	// The 17th night makes the baseline; a flat baseline has no pct.
	few.set("respiration", ago(17), 15)
	if r := healthRow(t, computeHealthStatus(few, today, today), today, "respiration"); r.Status != "above" || f(r.Low) != 15 || f(r.High) != 15 || r.Pct != nil {
		t.Errorf("17 nights: %+v", r)
	}

	// Nights more than 90 days back do not count.
	old := healthNights{}
	for i := 91; i <= 120; i++ {
		old.set("skin_temp_c", ago(i), 0.1)
	}
	old.set("skin_temp_c", today, 0.2)
	if r := healthRow(t, computeHealthStatus(old, today, today), today, "skin_temp_c"); r.Status != "onboarding" {
		t.Errorf("old nights counted: %+v", r)
	}

	// The range is rounded as the metric is shown: respiration to a tenth.
	resp := healthNights{}
	for i := 1; i <= 20; i++ {
		resp.set("respiration", ago(i), 14.5+0.2*float64(i%2)) // mean 14.6, sd 0.1, k 2.25
	}
	resp.set("respiration", today, 14.9)
	if r := healthRow(t, computeHealthStatus(resp, today, today), today, "respiration"); f(r.Low) != 14.4 || f(r.High) != 14.8 || r.Status != "above" {
		t.Errorf("respiration rounding: %+v low %v high %v", r, f(r.Low), f(r.High))
	}

	// Days outside [from, to] and days without a value give no row.
	rows := computeHealthStatus(nights, today, today)
	for _, r := range rows {
		if r.Day != today || r.Metric != "hr" {
			t.Errorf("unexpected row %+v", r)
		}
	}
	if rows := computeHealthStatus(healthNights{}, ago(5), today); len(rows) != 0 {
		t.Errorf("rows without nights: %+v", rows)
	}
}

// TestHealthStatusFromWatch: twenty nights come from the watch's files. Garmin's export row for
// one metric of the last night stays as it is; everything else is computed from the nights: the
// watch's nightly HRV beats the mean of its HRV samples, and breathing comes from the samples.
func TestHealthStatusFromWatch(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	u := person(t, st, "a@example.invalid")
	end := time.Now().Add(-3 * time.Hour).Truncate(time.Minute)

	var data wellness.Data
	for i := 0; i < 20; i++ {
		wake := end.AddDate(0, 0, -i)
		bed := wake.Add(-7 * time.Hour)
		data.Sleep = append(data.Sleep, unknownSleep(bed, wake))
		for h := 1; h <= 6; h++ {
			at := bed.Add(time.Duration(h) * time.Hour)
			data.Samples = append(data.Samples,
				wellness.Sample{Kind: wellness.HeartRate, At: at, Value: int64(58 + i%5)},
				wellness.Sample{Kind: wellness.Respiration, At: at, Value: int64(1500 + 10*(i%3))},
				wellness.Sample{Kind: wellness.HRV, At: at, Value: int64((48 + i%5) * 128)})
		}
	}
	// The last night's own HRV figure: well above the samples' 48-52 ms.
	u2 := wellness.Unknown
	data.HRV = []wellness.HRVNight{{At: end, WeeklyAverage: float64(u2), LastNight: 60, LastNightFiveMinHigh: float64(u2),
		BaselineLowUpper: float64(u2), BalancedLower: float64(u2), BalancedUpper: float64(u2), Status: u2}}
	if _, err := st.WriteFileData(ctx, rawFile(t, st, u.ID, "nights", 49, end), &data, nil, "fit", 7); err != nil {
		t.Fatal(err)
	}
	all := nights(t, st, u.ID)
	if len(all) != 20 {
		t.Fatalf("%d nights, want 20", len(all))
	}
	last := all[len(all)-1].Day

	jf, _, err := st.AddRawFile(ctx, RawFile{SHA256: strings.Repeat("cd", 32), Size: 1, UserID: u.ID, Source: SourceGCExport,
		SourceName: "x.zip/DI_CONNECT/DI-Connect-Wellness/healthStatusData.json"})
	if err != nil {
		t.Fatal(err)
	}
	exp := &gcexport.Result{Kind: "healthstatus", HealthStatus: []gcexport.HealthStatus{
		{Day: last, Metric: "hr", Value: 70, Low: 50, High: 80, Pct: 67, Status: "in_range"}}}
	if _, err := st.WriteExportFile(ctx, jf, exp, "gcjson", 1); err != nil {
		t.Fatal(err)
	}

	rows, err := st.HealthStatus(ctx, u.ID, last, last)
	if err != nil {
		t.Fatal(err)
	}
	if hr := healthRow(t, rows, last, "hr"); hr.Source != HealthStatusExport || f(hr.Value) != 70 || f(hr.Low) != 50 {
		t.Errorf("export row not kept: %+v", hr)
	}
	if hrv := healthRow(t, rows, last, "hrv"); hrv.Source != HealthStatusGoarmin || f(hrv.Value) != 60 || hrv.Status != "above" ||
		hrv.Low == nil || f(hrv.High) >= 60 {
		t.Errorf("hrv: %+v low %v high %v", hrv, f(hrv.Low), f(hrv.High))
	}
	if r := healthRow(t, rows, last, "respiration"); r.Source != HealthStatusGoarmin || f(r.Value) != 15 || r.Status != "in_range" {
		t.Errorf("respiration: %+v low %v high %v", r, f(r.Low), f(r.High))
	}
	for _, r := range rows {
		if r.Metric == "spo2" || r.Metric == "skin_temp_c" {
			t.Errorf("a row without data: %+v", r)
		}
	}
	// The first night has no nights before it: onboarding.
	first := all[0].Day
	rows, err = st.HealthStatus(ctx, u.ID, first, first)
	if err != nil {
		t.Fatal(err)
	}
	if r := healthRow(t, rows, first, "hr"); r.Status != "onboarding" || r.Low != nil {
		t.Errorf("first night: %+v", r)
	}
}
