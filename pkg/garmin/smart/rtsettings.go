// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package smart

import (
	"errors"
	"fmt"
	"math"

	"google.golang.org/protobuf/encoding/protowire"
)

// Realtime settings (Smart field 42, gdi_realtime_settings.proto; docs/protocol/09): the watch
// describes its own settings menus screen by screen (a composition: its rows and what they link
// to), gives a screen's current values, and takes a change to one row. The Fenix 8 answers each of
// these with a PROTOBUF_REQUEST of its own (a new request id), never a PROTOBUF_RESPONSE, so a
// host sends them as notifications and takes the answers in a handler.

// RealtimeSettingsService fields.
const (
	rsCompositionRequest  = 1
	rsCompositionResponse = 2
	rsSettingsRequest     = 3
	rsSettingsResponse    = 4
	rsChangeRequest       = 5
	rsChangeResponse      = 6
	rsUpdated             = 7 // SettingsUpdatedNotification{}
)

// Well-known screens (WellKnownCompositionId).
const (
	SettingsHome  uint32 = 36352 // DEVICE_SETTINGS_HOME
	AlarmSettings uint32 = 36357 // ALARM_SETTINGS
)

// RowType is a settings row's kind.
type RowType uint32

// Row types.
const (
	RowText               RowType = 0
	RowHeader             RowType = 1
	RowSpacer             RowType = 2
	RowToggle             RowType = 3
	RowSingleLabel        RowType = 4
	RowDoubleLabel        RowType = 5
	RowSelectionItem      RowType = 6
	RowAction             RowType = 7
	RowReorderItem        RowType = 15
	RowEditText           RowType = 16
	RowSingleLabelAction  RowType = 18
	RowEmptyState         RowType = 19
	RowDoubleLabelAction  RowType = 20
	RowMultiSelectionItem RowType = 21
	RowSlider             RowType = 27
)

var rowTypeNames = map[RowType]string{
	0: "text", 1: "header", 2: "spacer", 3: "toggle", 4: "single_label", 5: "double_label", 6: "selection_item", 7: "action",
	8: "device_view", 9: "feature_setup", 10: "find_my_device", 11: "preferred_activity_tracker", 12: "alert_volume", 13: "help",
	15: "reorder_item", 16: "edit_text", 17: "image", 18: "single_label_with_action", 19: "empty_state", 20: "double_label_with_action",
	21: "multi_selection_item", 22: "primary_training_device", 23: "hand_alignment", 24: "accessories", 25: "watch_face_grid",
	26: "battery", 27: "slider",
}

func (t RowType) String() string { return enumString("RowType", t, rowTypeNames) }

// LinkType is what a row leads to.
type LinkType uint32

// Link types.
const (
	LinkInternal              LinkType = 0 // another screen
	LinkSelection             LinkType = 1 // pick one of several
	LinkTime                  LinkType = 2 // a duration in seconds
	LinkTimeOfDay             LinkType = 3 // a time of day in seconds
	LinkFloat                 LinkType = 4
	LinkInteger               LinkType = 5
	LinkExternal              LinkType = 6 // a phone app page
	LinkDeviceOnly            LinkType = 7 // set on the watch only
	LinkIntegerInput          LinkType = 8
	LinkInternalReinstantiate LinkType = 9 // another screen, made fresh
	LinkDate                  LinkType = 10
	LinkMultiSelection        LinkType = 11
	LinkCIQ                   LinkType = 12
	LinkHeight                LinkType = 13
	LinkInternalApp           LinkType = 14
	LinkSelectionConfirm      LinkType = 15 // a selection that asks first
)

var linkTypeNames = map[LinkType]string{
	0: "internal", 1: "selection", 2: "time", 3: "time_of_day", 4: "float", 5: "integer", 6: "external", 7: "device_only",
	8: "integer_input", 9: "internal_reinstantiate", 10: "date", 11: "multi_selection", 12: "ciq", 13: "height", 14: "internal_app",
	15: "selection_with_confirmation",
}

func (t LinkType) String() string { return enumString("LinkType", t, linkTypeNames) }

// SettingsChoice is one option of a selection.
type SettingsChoice struct {
	ID      uint32
	Title   string
	Subtext string
	Confirm bool // the watch would ask before choosing it
}

// SettingsLink is what a row leads to: another screen, or a value to pick.
type SettingsLink struct {
	Type    LinkType
	Screen  uint32           // the screen an internal link opens
	Choices []SettingsChoice // a selection's options, in index order
	// Min, Max and Step bound a picker: seconds for time and time of day, the number otherwise.
	Min, Max, Step *float64
	Precision      int // decimals of a float picker
}

// SettingsRow is one row of a screen as the watch describes it.
type SettingsRow struct {
	ID      uint32
	Type    RowType
	Title   string
	Confirm bool // a toggle or action that asks for confirmation on the phone
	Link    *SettingsLink
}

// SettingsMenuItem is an entry of a screen's menu (Sync, Remove Device, …). goarmin lists them; it
// never runs one.
type SettingsMenuItem struct {
	ID          uint32
	Title       string
	Destructive bool
}

// SettingsScreen is a screen's definition (a composition).
type SettingsScreen struct {
	ID     uint32
	Title  string
	Rows   []SettingsRow
	Menu   []SettingsMenuItem
	Status uint32 // 0 success, 1 partial, 2 fail
}

// SettingsValue is one row's current state.
type SettingsValue struct {
	RowID     uint32
	State     uint32 // 0 visible, 1 hidden, 2 disabled
	Toggle    *bool
	Selected  *uint32
	Seconds   *uint32 // a time or a time of day
	Float     *float32
	Integer   *int32
	Subtext   string // the line under the title
	Formatted string // the value as the watch writes it ("06:30", "5 km")
	Unit      string
	Text      string
}

// SettingsValues are a screen's current values.
type SettingsValues struct {
	ID     uint32
	Status uint32 // 0 success, 1 fail
	Rows   []SettingsValue
}

// SettingsChange is a new value for one row: exactly one field set.
type SettingsChange struct {
	Toggle    *bool
	Selection *uint32
	Time      *uint32 // seconds
	TimeOfDay *uint32 // seconds after midnight
	Float     *float32
	Integer   *int32
}

// ChangeResult is the watch's answer to a change.
type ChangeResult struct {
	Status     uint32 // 0 success, 1 fail, 2 currently unavailable
	Title      string // an information message, if the watch sent one
	Message    string
	Invalidate bool // the screen's values are stale: read them again
	Exit       bool // the screen should be left
	Updated    *SettingsValues
}

// RealtimeSettingsMessage is what the watch sent on the service: one of these is set, or Updated
// for its settings-updated notification.
type RealtimeSettingsMessage struct {
	Screen  *SettingsScreen
	Values  *SettingsValues
	Change  *ChangeResult
	Updated bool
}

func rsEnvelope(field protowire.Number, msg []byte) []byte {
	return Envelope{Service: ServiceRealtimeSettings, Payload: encLen(nil, field, msg)}.Marshal()
}

// SettingsScreenRequest asks for screen id's definition (CompositionRequest, depth 0, as Garmin
// Connect asks; locale such as "en_US").
func SettingsScreenRequest(id uint32, locale string) []byte {
	m := encVarint(nil, 1, uint64(id))
	m = encVarint(m, 2, 0)
	m = encString(m, 3, &locale)
	return rsEnvelope(rsCompositionRequest, m)
}

// SettingsValuesRequest asks for screen id's current values (SettingsRequest).
func SettingsValuesRequest(id uint32) []byte {
	return rsEnvelope(rsSettingsRequest, encVarint(nil, 1, uint64(id)))
}

func encFloat(b []byte, num protowire.Number, v float32) []byte {
	b = protowire.AppendTag(b, num, protowire.Fixed32Type)
	return protowire.AppendFixed32(b, math.Float32bits(v))
}

// ErrSettingsChange is returned for a change that does not set exactly one value.
var ErrSettingsChange = errors.New("smart: a settings change sets exactly one value")

// SettingsChangeRequest asks the watch to set row of screen id to c.
func SettingsChangeRequest(id, row uint32, c SettingsChange) ([]byte, error) {
	m := encVarint(nil, 1, uint64(id))
	m = encVarint(m, 2, uint64(row))
	n := 0
	if c.Toggle != nil {
		m, n = encLen(m, 3, encBool(nil, 1, c.Toggle)), n+1
	}
	if c.Selection != nil {
		m, n = encLen(m, 4, encVarint(nil, 1, uint64(*c.Selection))), n+1
	}
	if c.Time != nil {
		m, n = encLen(m, 5, encVarint(nil, 1, uint64(*c.Time))), n+1
	}
	if c.TimeOfDay != nil {
		m, n = encLen(m, 6, encVarint(nil, 1, uint64(*c.TimeOfDay))), n+1
	}
	if c.Float != nil {
		m, n = encLen(m, 7, encFloat(nil, 1, *c.Float)), n+1
	}
	if c.Integer != nil { // IntegerValue.value is a uint32, as the values carry it
		m, n = encLen(m, 8, encVarint(nil, 1, uint64(uint32(*c.Integer)))), n+1
	}
	if n != 1 {
		return nil, ErrSettingsChange
	}
	return rsEnvelope(rsChangeRequest, m), nil
}

// fstring is a FormattableString's text.
func fstring(b []byte) string {
	var s string
	_ = walk("FormattableString", b, nil, func(f *field) (bool, error) {
		if f.num == 2 && f.typ == protowire.BytesType {
			s = string(f.data)
		}
		return true, nil
	})
	return s
}

func confirmation(b []byte) bool {
	any := false
	_ = walk("Options", b, nil, func(f *field) (bool, error) {
		if f.num == 1 && f.typ == protowire.BytesType {
			any = true
		}
		return true, nil
	})
	return any
}

func f64(v float64) *float64 { return &v }

func i32(u uint64) int32 { return int32(uint32(u)) }

func parseLink(b []byte) (*SettingsLink, error) {
	l := &SettingsLink{}
	err := walk("LinkOptions", b, nil, func(f *field) (bool, error) {
		switch f.num {
		case 1:
			l.Type = LinkType(f.u)
		case 2:
			l.Screen = uint32(f.u)
		case 4: // SelectionOptions
			return true, walk("SelectionOptions", f.data, nil, func(g *field) (bool, error) {
				if g.num != 1 || g.typ != protowire.BytesType {
					return true, nil
				}
				var c SettingsChoice
				err := walk("SelectionItem", g.data, nil, func(h *field) (bool, error) {
					switch h.num {
					case 1:
						c.ID = uint32(h.u)
					case 3:
						c.Title = fstring(h.data)
					case 4:
						c.Subtext = fstring(h.data)
					case 10:
						c.Confirm = true
					}
					return true, nil
				})
				l.Choices = append(l.Choices, c)
				return true, err
			})
		case 5: // TimePickerOptions, seconds
			return true, walk("TimePickerOptions", f.data, nil, func(g *field) (bool, error) {
				switch g.num {
				case 1:
					l.Min = f64(float64(g.u))
				case 2:
					l.Max = f64(float64(g.u))
				case 3:
					l.Step = f64(float64(g.u))
				}
				return true, nil
			})
		case 7: // FloatPickerOptions
			return true, walk("FloatPickerOptions", f.data, nil, func(g *field) (bool, error) {
				v := float64(math.Float32frombits(uint32(g.u)))
				switch g.num {
				case 1:
					l.Min = f64(v)
				case 2:
					l.Max = f64(v)
				case 3:
					l.Precision = int(g.u)
				case 4:
					l.Step = f64(v)
				}
				return true, nil
			})
		case 8: // IntegerPickerOptions
			return true, walk("IntegerPickerOptions", f.data, nil, func(g *field) (bool, error) {
				switch g.num {
				case 1:
					l.Min = f64(float64(i32(g.u)))
				case 2:
					l.Max = f64(float64(i32(g.u)))
				case 3:
					l.Step = f64(float64(i32(g.u)))
				}
				return true, nil
			})
		}
		return true, nil
	})
	return l, err
}

func parseScreen(b []byte) (*SettingsScreen, error) {
	s := &SettingsScreen{}
	err := walk("CompositionResponse", b, nil, func(f *field) (bool, error) {
		switch f.num {
		case 1:
			s.Status = uint32(f.u)
		case 2:
			return true, walk("Composition", f.data, nil, func(g *field) (bool, error) {
				switch g.num {
				case 1:
					s.ID = uint32(g.u)
				case 4:
					s.Title = fstring(g.data)
				case 5:
					var r SettingsRow
					err := walk("CompositionRow", g.data, nil, func(h *field) (bool, error) {
						switch h.num {
						case 1:
							r.ID = uint32(h.u)
						case 2:
							r.Type = RowType(h.u)
						case 3:
							r.Title = fstring(h.data)
						case 8, 10: // toggle and action options carry only a confirmation
							r.Confirm = r.Confirm || confirmation(h.data)
						case 9:
							l, err := parseLink(h.data)
							r.Link = l
							return true, err
						}
						return true, nil
					})
					s.Rows = append(s.Rows, r)
					return true, err
				case 6:
					var mi SettingsMenuItem
					err := walk("MenuItem", g.data, nil, func(h *field) (bool, error) {
						switch h.num {
						case 3:
							mi.Title = fstring(h.data)
						case 4:
							mi.ID = uint32(h.u)
						case 6:
							mi.Destructive = h.u != 0
						}
						return true, nil
					})
					s.Menu = append(s.Menu, mi)
					return true, err
				}
				return true, nil
			})
		}
		return true, nil
	})
	return s, err
}

// pickerValue reads the value fields every picker setting shares: the value (field 1), the
// formatted value (2), and for float and integer pickers the unit (4).
func pickerValue(b []byte, v *SettingsValue, set func(g *field)) error {
	return walk("PickerSettings", b, nil, func(g *field) (bool, error) {
		switch g.num {
		case 1:
			set(g)
		case 2:
			v.Formatted = fstring(g.data)
		case 4:
			if g.typ == protowire.BytesType {
				v.Unit = fstring(g.data)
			}
		}
		return true, nil
	})
}

func parseValues(b []byte) (*SettingsValues, error) {
	s := &SettingsValues{}
	err := walk("Settings", b, nil, func(f *field) (bool, error) {
		switch f.num {
		case 1:
			s.ID = uint32(f.u)
		case 4:
			var v SettingsValue
			err := walk("RowValue", f.data, nil, func(g *field) (bool, error) {
				switch g.num {
				case 1:
					v.RowID = uint32(g.u)
				case 2:
					v.State = uint32(g.u)
				case 3: // ToggleSettings
					return true, walk("ToggleSettings", g.data, nil, func(h *field) (bool, error) {
						switch h.num {
						case 1:
							t := h.u != 0
							v.Toggle = &t
						case 2:
							v.Subtext = fstring(h.data)
						}
						return true, nil
					})
				case 4: // DoubleLabelSettings
					return true, walk("DoubleLabelSettings", g.data, nil, func(h *field) (bool, error) {
						switch h.num {
						case 1:
							v.Subtext = fstring(h.data)
						case 2:
							return true, walk("SelectionSettings", h.data, nil, func(k *field) (bool, error) {
								if k.num == 1 {
									i := uint32(k.u)
									v.Selected = &i
								}
								return true, nil
							})
						case 3, 4: // time, time of day
							return true, pickerValue(h.data, &v, func(k *field) { s := uint32(k.u); v.Seconds = &s })
						case 5:
							return true, pickerValue(h.data, &v, func(k *field) { x := math.Float32frombits(uint32(k.u)); v.Float = &x })
						case 6:
							return true, pickerValue(h.data, &v, func(k *field) { x := i32(k.u); v.Integer = &x })
						}
						return true, nil
					})
				case 8: // single-label selection
					return true, walk("SelectionSettings", g.data, nil, func(h *field) (bool, error) {
						if h.num == 1 {
							i := uint32(h.u)
							v.Selected = &i
						}
						return true, nil
					})
				case 9: // ActionSettings
					return true, walk("ActionSettings", g.data, nil, func(h *field) (bool, error) {
						if h.num == 1 {
							v.Subtext = fstring(h.data)
						}
						return true, nil
					})
				case 11: // TextSettings
					return true, walk("TextSettings", g.data, nil, func(h *field) (bool, error) {
						if h.num == 1 {
							v.Text = fstring(h.data)
						}
						return true, nil
					})
				}
				return true, nil
			})
			s.Rows = append(s.Rows, v)
			return true, err
		}
		return true, nil
	})
	return s, err
}

func parseChange(b []byte) (*ChangeResult, error) {
	c := &ChangeResult{}
	err := walk("SettingsChangeResponse", b, nil, func(f *field) (bool, error) {
		switch f.num {
		case 1:
			c.Status = uint32(f.u)
		case 2:
			return true, walk("InformationMessage", f.data, nil, func(g *field) (bool, error) {
				switch g.num {
				case 1:
					c.Title = fstring(g.data)
				case 2:
					c.Message = fstring(g.data)
				}
				return true, nil
			})
		case 3:
			v, err := parseValues(f.data)
			c.Updated = v
			return true, err
		case 4:
			c.Invalidate = f.u != 0
		case 5:
			c.Exit = f.u != 0
		}
		return true, nil
	})
	return c, err
}

// ParseRealtimeSettings reads what the watch sent on the realtime settings service; false if env
// is another service or carries nothing goarmin reads (a request of the watch's own).
func ParseRealtimeSettings(env Envelope) (RealtimeSettingsMessage, bool, error) {
	var out RealtimeSettingsMessage
	if env.Service != ServiceRealtimeSettings {
		return out, false, nil
	}
	ok := false
	err := walk("RealtimeSettingsService", env.Payload, nil, func(f *field) (bool, error) {
		var err error
		switch f.num {
		case rsCompositionResponse:
			out.Screen, err = parseScreen(f.data)
			ok = true
		case rsSettingsResponse:
			err = walk("SettingsResponse", f.data, nil, func(g *field) (bool, error) {
				switch g.num {
				case 1:
					if out.Values == nil {
						out.Values = &SettingsValues{}
					}
					out.Values.Status = uint32(g.u)
				case 2:
					v, err := parseValues(g.data)
					if out.Values != nil {
						v.Status = out.Values.Status
					}
					out.Values = v
					return true, err
				}
				return true, nil
			})
			ok = true
		case rsChangeResponse:
			out.Change, err = parseChange(f.data)
			ok = true
		case rsUpdated:
			out.Updated, ok = true, true
		}
		return true, err
	})
	return out, ok, err
}

// Editable reports whether goarmin may change row, and why not: version 1 changes toggles,
// selections and the time, time-of-day, integer and float pickers; actions, menu items, rows that
// ask for confirmation and links to phone pages are left to the watch.
func (r SettingsRow) Editable() (bool, string) {
	if r.Confirm {
		return false, "the watch asks for confirmation; change it on the watch"
	}
	switch r.Type {
	case RowToggle:
		return true, ""
	case RowAction, RowSingleLabelAction, RowDoubleLabelAction:
		return false, "an action; run it on the watch"
	case RowReorderItem, RowEditText, RowMultiSelectionItem, RowSlider:
		return false, "not supported yet; change it on the watch"
	}
	if r.Link == nil {
		return false, ""
	}
	switch r.Link.Type {
	case LinkInternal, LinkInternalReinstantiate:
		return false, "" // opens a screen
	case LinkSelection:
		for _, c := range r.Link.Choices {
			if c.Confirm {
				return false, "the watch asks for confirmation; change it on the watch"
			}
		}
		return true, ""
	case LinkTime, LinkTimeOfDay, LinkInteger, LinkFloat:
		return true, ""
	}
	return false, "set on the watch or in a phone app"
}

// ErrNotChangeable is returned by Check for a change goarmin does not make.
var ErrNotChangeable = errors.New("smart: goarmin does not change this setting")

// Check reports whether c is a change goarmin may send for row: the row is Editable, c sets the
// kind of value the row holds, a selection names one of its choices and a number lies within the
// picker's bounds. The errors wrap ErrNotChangeable or ErrSettingsChange.
func (r SettingsRow) Check(c SettingsChange) error {
	if ok, why := r.Editable(); !ok {
		if why == "" {
			why = "nothing to change"
		}
		return fmt.Errorf("%w: %s (%s)", ErrNotChangeable, r.Title, why)
	}
	set := 0
	for _, p := range []bool{c.Toggle != nil, c.Selection != nil, c.Time != nil, c.TimeOfDay != nil, c.Float != nil, c.Integer != nil} {
		if p {
			set++
		}
	}
	if set != 1 {
		return ErrSettingsChange
	}
	wrong := func(want string) error {
		return fmt.Errorf("%w: %s takes %s", ErrSettingsChange, r.Title, want)
	}
	inRange := func(v float64) error {
		l := r.Link
		if (l.Min != nil && v < *l.Min) || (l.Max != nil && v > *l.Max) {
			return fmt.Errorf("%w: %s takes %g to %g", ErrSettingsChange, r.Title, deref(l.Min), deref(l.Max))
		}
		return nil
	}
	if r.Type == RowToggle {
		if c.Toggle == nil {
			return wrong("on or off")
		}
		return nil
	}
	switch r.Link.Type {
	case LinkSelection:
		if c.Selection == nil {
			return wrong("one of its choices")
		}
		if int(*c.Selection) >= len(r.Link.Choices) {
			return fmt.Errorf("%w: %s has no choice %d", ErrSettingsChange, r.Title, *c.Selection)
		}
	case LinkTime:
		if c.Time == nil {
			return wrong("a duration")
		}
		return inRange(float64(*c.Time))
	case LinkTimeOfDay:
		if c.TimeOfDay == nil {
			return wrong("a time of day")
		}
		if *c.TimeOfDay >= 24*3600 {
			return fmt.Errorf("%w: a time of day is under 24 hours", ErrSettingsChange)
		}
		return inRange(float64(*c.TimeOfDay))
	case LinkInteger:
		if c.Integer == nil {
			return wrong("a whole number")
		}
		if *c.Integer < 0 {
			return fmt.Errorf("%w: %s takes no negative number", ErrSettingsChange, r.Title)
		}
		return inRange(float64(*c.Integer))
	case LinkFloat:
		if c.Float == nil {
			return wrong("a number")
		}
		v := float64(*c.Float)
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return wrong("a number")
		}
		return inRange(v)
	}
	return nil
}

func deref(p *float64) float64 {
	if p == nil {
		return 0
	}
	return *p
}
