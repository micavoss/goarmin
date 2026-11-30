// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package smart

import (
	"errors"
	"math"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
)

// TestRealtimeSettingsRequests: the requests as Garmin Connect sent them to a Fenix 8 (sizes and
// bytes checked against the 2026-11-07 capture), and a change of each kind.
func TestRealtimeSettingsRequests(t *testing.T) {
	wantBytes(t, "values request", SettingsValuesRequest(SettingsHome), "d2 02 06 1a 04 08 80 9c 02")
	wantBytes(t, "screen request", SettingsScreenRequest(SettingsHome, "en_US"),
		"d2 02 0f 0a 0d 08 80 9c 02 10 00 1a 05 65 6e 5f 55 53")

	on := true
	b, err := SettingsChangeRequest(36360, 4, SettingsChange{Toggle: &on})
	if err != nil {
		t.Fatal(err)
	}
	// Smart{42: {5: {1: 36360, 2: 4, 3: {1: true}}}}
	wantBytes(t, "toggle change", b, "d2 02 0c 2a 0a 08 88 9c 02 10 04 1a 02 08 01")
	f := float32(2.5)
	b, err = SettingsChangeRequest(1, 2, SettingsChange{Float: &f})
	if err != nil {
		t.Fatal(err)
	}
	wantBytes(t, "float change", b, "d2 02 0d 2a 0b 08 01 10 02 3a 05 0d 00 00 20 40")
	n := int32(300)
	b, err = SettingsChangeRequest(1, 2, SettingsChange{Integer: &n})
	if err != nil {
		t.Fatal(err)
	}
	// IntegerValue.value is a plain uint32 varint (300 = ac 02), not zigzag.
	wantBytes(t, "integer change", b, "d2 02 0b 2a 09 08 01 10 02 42 03 08 ac 02")
	if _, err := SettingsChangeRequest(1, 2, SettingsChange{}); !errors.Is(err, ErrSettingsChange) {
		t.Fatalf("no value: %v", err)
	}
	sel := uint32(1)
	if _, err := SettingsChangeRequest(1, 2, SettingsChange{Toggle: &on, Selection: &sel}); !errors.Is(err, ErrSettingsChange) {
		t.Fatalf("two values: %v", err)
	}
}

func fs(text string) []byte { return sfield(2, text) }

func ffield(num int, v float32) []byte {
	b := protowire.AppendTag(nil, protowire.Number(num), protowire.Fixed32Type)
	return protowire.AppendFixed32(b, math.Float32bits(v))
}

// TestParseRealtimeSettings: a screen with a header, a toggle, a link to another screen, a
// selection, a float picker and an action, its values, a change answer and the notification.
func TestParseRealtimeSettings(t *testing.T) {
	composition := lfield(2, // Composition
		vfield(1, 36360), lfield(4, fs("Sound and Alerts")),
		lfield(5, vfield(1, 1), vfield(2, 1), lfield(3, fs("Alerts"))),
		lfield(5, vfield(1, 2), vfield(2, 3), lfield(3, fs("Key Tones")), lfield(8)),
		lfield(5, vfield(1, 3), vfield(2, 5), lfield(3, fs("Alarms")), lfield(9, vfield(1, 0), vfield(2, 36357))),
		lfield(5, vfield(1, 4), vfield(2, 5), lfield(3, fs("Vibration")), lfield(9, vfield(1, 1),
			lfield(4, lfield(1, vfield(1, 0), lfield(3, fs("Off"))), lfield(1, vfield(1, 1), lfield(3, fs("High")))))),
		lfield(5, vfield(1, 5), vfield(2, 5), lfield(3, fs("Lap length")), lfield(9, vfield(1, 4),
			lfield(7, ffield(1, 0.5), ffield(2, 10), vfield(3, 1), ffield(4, 0.1)))),
		lfield(5, vfield(1, 6), vfield(2, 7), lfield(3, fs("Reset")), lfield(10, lfield(1, lfield(1, fs("Sure?"))))),
		lfield(6, lfield(3, fs("Remove Device")), vfield(4, 9), vfield(6, 1)),
	)
	msg, ok, err := ParseRealtimeSettings(Envelope{Service: ServiceRealtimeSettings, Payload: lfield(2, vfield(1, 0), composition)})
	if err != nil || !ok || msg.Screen == nil {
		t.Fatalf("screen: %+v %v %v", msg, ok, err)
	}
	s := msg.Screen
	if s.ID != 36360 || s.Title != "Sound and Alerts" || len(s.Rows) != 6 || len(s.Menu) != 1 || !s.Menu[0].Destructive || s.Menu[0].Title != "Remove Device" {
		t.Fatalf("screen %+v", s)
	}
	if r := s.Rows[2]; r.Link == nil || r.Link.Type != LinkInternal || r.Link.Screen != AlarmSettings {
		t.Fatalf("link row %+v", r)
	}
	if r := s.Rows[3]; len(r.Link.Choices) != 2 || r.Link.Choices[1].Title != "High" {
		t.Fatalf("selection row %+v", r.Link)
	}
	if l := s.Rows[4].Link; l.Type != LinkFloat || *l.Min != 0.5 || *l.Max != 10 || l.Precision != 1 || math.Abs(*l.Step-0.1) > 1e-6 {
		t.Fatalf("float picker %+v", l)
	}
	for i, want := range []bool{false, true, false, true, true, false} {
		if got, why := s.Rows[i].Editable(); got != want {
			t.Errorf("row %d (%s) editable %v (%q), want %v", i, s.Rows[i].Title, got, why, want)
		}
	}
	if _, why := s.Rows[5].Editable(); why == "" {
		t.Error("the action row gives no reason")
	}

	values := lfield(4, vfield(1, 0), lfield(2, vfield(1, 36360),
		lfield(4, vfield(1, 2), lfield(3, vfield(1, 1), lfield(2, fs("On")))),
		lfield(4, vfield(1, 4), lfield(4, lfield(1, fs("High")), lfield(2, vfield(1, 1)))),
		lfield(4, vfield(1, 5), vfield(2, 2), lfield(4, lfield(5, ffield(1, 2.5), lfield(2, fs("2.5 km")), lfield(4, fs("km"))))),
	))
	msg, ok, err = ParseRealtimeSettings(Envelope{Service: ServiceRealtimeSettings, Payload: values})
	if err != nil || !ok || msg.Values == nil || len(msg.Values.Rows) != 3 || msg.Values.ID != 36360 || msg.Values.Status != 0 {
		t.Fatalf("values: %+v %v %v", msg, ok, err)
	}
	v := msg.Values.Rows
	if !*v[0].Toggle || v[0].Subtext != "On" || *v[1].Selected != 1 || v[1].Subtext != "High" || *v[2].Float != 2.5 ||
		v[2].Formatted != "2.5 km" || v[2].Unit != "km" || v[2].State != 2 {
		t.Fatalf("values %+v", v)
	}

	change := lfield(6, vfield(1, 2), lfield(2, lfield(1, fs("Not now")), lfield(2, fs("Busy recording"))), vfield(4, 1))
	msg, ok, err = ParseRealtimeSettings(Envelope{Service: ServiceRealtimeSettings, Payload: change})
	if err != nil || !ok || msg.Change == nil || msg.Change.Status != 2 || msg.Change.Message != "Busy recording" || !msg.Change.Invalidate {
		t.Fatalf("change: %+v %v %v", msg.Change, ok, err)
	}
	if msg, ok, _ := ParseRealtimeSettings(Envelope{Service: ServiceRealtimeSettings, Payload: lfield(7)}); !ok || !msg.Updated {
		t.Fatal("the updated notification was not read")
	}
	if _, ok, _ := ParseRealtimeSettings(Envelope{Service: ServiceCore, Payload: values}); ok {
		t.Fatal("another service was read as settings")
	}
}

// TestSettingsRowCheck: a change goes out only for an editable row, with the kind of value the
// row holds, a choice it has and a number within its picker's bounds.
func TestSettingsRowCheck(t *testing.T) {
	on := true
	sel := func(v uint32) *uint32 { return &v }
	fl := func(v float32) *float32 { return &v }
	in := func(v int32) *int32 { return &v }
	toggle := SettingsRow{ID: 1, Type: RowToggle, Title: "Key Tones"}
	choice := SettingsRow{ID: 2, Type: RowDoubleLabel, Title: "Vibration", Link: &SettingsLink{Type: LinkSelection,
		Choices: []SettingsChoice{{ID: 0, Title: "Off"}, {ID: 1, Title: "High"}}}}
	lap := SettingsRow{ID: 3, Type: RowDoubleLabel, Title: "Lap", Link: &SettingsLink{Type: LinkFloat, Min: f64(0.5), Max: f64(10)}}
	count := SettingsRow{ID: 4, Type: RowDoubleLabel, Title: "Count", Link: &SettingsLink{Type: LinkInteger, Min: f64(1), Max: f64(99)}}
	clock := SettingsRow{ID: 5, Type: RowDoubleLabel, Title: "Wake", Link: &SettingsLink{Type: LinkTimeOfDay}}
	action := SettingsRow{ID: 6, Type: RowAction, Title: "Reset"}
	sub := SettingsRow{ID: 7, Type: RowSingleLabel, Title: "Alarms", Link: &SettingsLink{Type: LinkInternal, Screen: AlarmSettings}}
	asks := SettingsRow{ID: 8, Type: RowToggle, Title: "Wipe", Confirm: true}
	for _, c := range []struct {
		name string
		row  SettingsRow
		ch   SettingsChange
		want error
	}{
		{"toggle", toggle, SettingsChange{Toggle: &on}, nil},
		{"toggle with a number", toggle, SettingsChange{Integer: in(1)}, ErrSettingsChange},
		{"choice", choice, SettingsChange{Selection: sel(1)}, nil},
		{"missing choice", choice, SettingsChange{Selection: sel(2)}, ErrSettingsChange},
		{"float", lap, SettingsChange{Float: fl(2.5)}, nil},
		{"float too big", lap, SettingsChange{Float: fl(11)}, ErrSettingsChange},
		{"integer", count, SettingsChange{Integer: in(5)}, nil},
		{"integer too small", count, SettingsChange{Integer: in(0)}, ErrSettingsChange},
		{"time of day", clock, SettingsChange{TimeOfDay: sel(6*3600 + 1800)}, nil},
		{"time of day past midnight", clock, SettingsChange{TimeOfDay: sel(24 * 3600)}, ErrSettingsChange},
		{"two values", toggle, SettingsChange{Toggle: &on, Selection: sel(0)}, ErrSettingsChange},
		{"action", action, SettingsChange{Toggle: &on}, ErrNotChangeable},
		{"screen link", sub, SettingsChange{Selection: sel(0)}, ErrNotChangeable},
		{"asks first", asks, SettingsChange{Toggle: &on}, ErrNotChangeable},
	} {
		err := c.row.Check(c.ch)
		if (c.want == nil) != (err == nil) || (c.want != nil && !errors.Is(err, c.want)) {
			t.Errorf("%s: %v, want %v", c.name, err, c.want)
		}
	}
}
