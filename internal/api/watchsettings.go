// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/micavoss/goarmin/internal/nodehub"
	"github.com/micavoss/goarmin/internal/store"
	"github.com/micavoss/goarmin/pkg/garmin/smart"
	"github.com/micavoss/goarmin/pkg/garmin/watch"
)

// SettingsNode is a Node that reaches the watch's own settings menus (nodes.Registry).
type SettingsNode interface {
	SettingsScreen(ctx context.Context, addr string, id uint32) (nodehub.SettingsPage, error)
	SettingsChange(ctx context.Context, addr string, id, row uint32, c smart.SettingsChange) (nodehub.SettingsPage, error)
}

// settingsScreenJSON is a settings screen of the watch as the dashboard shows it: rows the watch
// hides, spacers and empty lines are left out.
type settingsScreenJSON struct {
	ID      uint32              `json:"id"`
	Title   string              `json:"title"`
	Partial bool                `json:"partial"` // the watch sent only part of the screen
	Rows    []settingsRowJSON   `json:"rows"`
	Menu    []settingsMenuJSON  `json:"menu"`
	Change  *settingsChangeJSON `json:"change,omitempty"`
}

// settingsRowJSON is one row. Kind is header, text, toggle, selection, time, time_of_day,
// integer, float, screen (opens Screen), action or other; Editable says goarmin may change it,
// WhyNot why not.
type settingsRowJSON struct {
	ID        uint32               `json:"id"`
	Kind      string               `json:"kind"`
	Title     string               `json:"title"`
	Subtext   string               `json:"subtext,omitempty"`
	Value     string               `json:"value,omitempty"` // as the watch writes it
	Disabled  bool                 `json:"disabled"`
	Editable  bool                 `json:"editable"`
	WhyNot    string               `json:"why_not,omitempty"`
	Screen    uint32               `json:"screen,omitempty"`
	Toggle    *bool                `json:"toggle,omitempty"`
	Selected  *uint32              `json:"selected,omitempty"`
	Choices   []settingsChoiceJSON `json:"choices,omitempty"`
	Seconds   *uint32              `json:"seconds,omitempty"` // a time or a time of day
	Number    *float64             `json:"number,omitempty"`  // an integer or a float
	Unit      string               `json:"unit,omitempty"`
	Min       *float64             `json:"min,omitempty"`
	Max       *float64             `json:"max,omitempty"`
	Step      *float64             `json:"step,omitempty"`
	Precision int                  `json:"precision,omitempty"`
}

type settingsChoiceJSON struct {
	Index   int    `json:"index"`
	Title   string `json:"title"`
	Subtext string `json:"subtext,omitempty"`
}

// settingsMenuJSON is an entry of the screen's menu; goarmin never runs one.
type settingsMenuJSON struct {
	Title       string `json:"title"`
	Destructive bool   `json:"destructive"`
}

// settingsChangeJSON is the watch's answer to a change: status ok, failed or unavailable.
type settingsChangeJSON struct {
	Status  string `json:"status"`
	Title   string `json:"title,omitempty"`
	Message string `json:"message,omitempty"`
	Exit    bool   `json:"exit"` // the watch says to leave the screen
}

// settingsChangeBody is a new value for a row: exactly one field.
type settingsChangeBody struct {
	Toggle    *bool    `json:"toggle"`
	Selection *uint32  `json:"selection"`
	Time      *uint32  `json:"time"`
	TimeOfDay *uint32  `json:"time_of_day"`
	Integer   *int32   `json:"integer"`
	Float     *float32 `json:"float"`
}

func rowKind(r smart.SettingsRow) string {
	switch r.Type {
	case smart.RowHeader:
		return "header"
	case smart.RowToggle:
		return "toggle"
	case smart.RowAction, smart.RowSingleLabelAction, smart.RowDoubleLabelAction:
		return "action"
	case smart.RowReorderItem, smart.RowEditText, smart.RowMultiSelectionItem, smart.RowSlider:
		return "other"
	}
	if r.Link == nil {
		return "text"
	}
	switch r.Link.Type {
	case smart.LinkInternal, smart.LinkInternalReinstantiate:
		return "screen"
	case smart.LinkSelection, smart.LinkSelectionConfirm:
		return "selection"
	case smart.LinkTime:
		return "time"
	case smart.LinkTimeOfDay:
		return "time_of_day"
	case smart.LinkInteger:
		return "integer"
	case smart.LinkFloat:
		return "float"
	}
	return "other"
}

func settingsJSON(p nodehub.SettingsPage) settingsScreenJSON {
	out := settingsScreenJSON{ID: p.Screen.ID, Title: p.Screen.Title, Partial: p.Screen.Status == 1,
		Rows: []settingsRowJSON{}, Menu: []settingsMenuJSON{}}
	vals := map[uint32]smart.SettingsValue{}
	if p.Values != nil {
		for _, v := range p.Values.Rows {
			vals[v.RowID] = v
		}
	}
	for _, r := range p.Screen.Rows {
		v := vals[r.ID]
		if r.Type == smart.RowSpacer || v.State == 1 {
			continue
		}
		if r.Title == "" && v.Formatted == "" && v.Text == "" && v.Subtext == "" && (r.Type == smart.RowHeader || r.Link == nil) {
			continue // an untitled header or empty line (the Fenix 8 opens its home screen with one)
		}
		j := settingsRowJSON{ID: r.ID, Kind: rowKind(r), Title: r.Title, Subtext: v.Subtext, Value: v.Formatted,
			Disabled: v.State == 2, Unit: v.Unit}
		if j.Value == "" {
			j.Value = v.Text
		}
		j.Editable, j.WhyNot = r.Editable()
		if j.Disabled {
			j.Editable, j.WhyNot = false, "the watch has it switched off here"
		}
		j.Toggle, j.Selected, j.Seconds = v.Toggle, v.Selected, v.Seconds
		if v.Integer != nil {
			n := float64(*v.Integer)
			j.Number = &n
		}
		if v.Float != nil {
			n := float64(*v.Float)
			j.Number = &n
		}
		if l := r.Link; l != nil {
			if j.Kind == "screen" {
				j.Screen = l.Screen
			}
			for i, c := range l.Choices {
				j.Choices = append(j.Choices, settingsChoiceJSON{Index: i, Title: c.Title, Subtext: c.Subtext})
			}
			j.Min, j.Max, j.Step, j.Precision = l.Min, l.Max, l.Step, l.Precision
		}
		out.Rows = append(out.Rows, j)
	}
	for _, m := range p.Screen.Menu {
		out.Menu = append(out.Menu, settingsMenuJSON{Title: m.Title, Destructive: m.Destructive})
	}
	if c := p.Change; c != nil {
		st := "failed"
		switch c.Status {
		case 0:
			st = "ok"
		case 2:
			st = "unavailable"
		}
		out.Change = &settingsChangeJSON{Status: st, Title: c.Title, Message: c.Message, Exit: c.Exit}
	}
	return out
}

// settingsNode finds the owned watch and what reaches its settings, or answers why not.
func (s *Server) settingsNode(w http.ResponseWriter, r *http.Request, u store.User) (store.Device, SettingsNode, uint32, bool) {
	d, ok := s.ownedDevice(w, r, u)
	if !ok || notWatch(w, d) || s.noNode(w, d) {
		return d, nil, 0, false
	}
	sn, ok := s.opt.Node.(SettingsNode)
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "this server's sync role cannot reach a watch's settings")
		return d, nil, 0, false
	}
	screen := smart.SettingsHome
	if p := r.PathValue("screen"); p != "home" {
		n, err := strconv.ParseUint(p, 10, 32)
		if err != nil {
			writeError(w, http.StatusNotFound, "no such settings screen")
			return d, nil, 0, false
		}
		screen = uint32(n)
	}
	return d, sn, screen, true
}

// settingsError answers a settings call's failure: busy 409, a refused change 400, an unknown
// screen 404, the watch out of reach or silent 503.
func settingsError(w http.ResponseWriter, err error) {
	msg := err.Error()
	for _, p := range []string{"smart: ", "nodehub: ", "watch: "} {
		msg = strings.TrimPrefix(msg, p)
	}
	switch {
	case errors.Is(err, nodehub.ErrBusy):
		writeBusy(w, err)
	case errors.Is(err, smart.ErrNotChangeable), errors.Is(err, smart.ErrSettingsChange), errors.Is(err, nodehub.ErrNoSuchRow):
		writeError(w, http.StatusBadRequest, msg)
	case errors.Is(err, watch.ErrNoSettingsScreen):
		writeError(w, http.StatusNotFound, msg)
	default:
		writeError(w, http.StatusServiceUnavailable, msg)
	}
}

// watchSettings reads one of the watch's settings screens (GET
// /api/devices/{id}/settings/{screen}; home is the settings home).
func (s *Server) watchSettings(w http.ResponseWriter, r *http.Request, u store.User) {
	d, sn, screen, ok := s.settingsNode(w, r, u)
	if !ok {
		return
	}
	p, err := sn.SettingsScreen(r.Context(), d.Address, screen)
	if err != nil {
		settingsError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, settingsJSON(p))
}

// changeWatchSetting sets one row of a settings screen (POST
// /api/devices/{id}/settings/{screen}/rows/{row}) and answers with the watch's answer and the
// screen read again. The sync node checks the row as the watch describes it before sending.
func (s *Server) changeWatchSetting(w http.ResponseWriter, r *http.Request, u store.User) {
	d, sn, screen, ok := s.settingsNode(w, r, u)
	if !ok {
		return
	}
	row, err := strconv.ParseUint(r.PathValue("row"), 10, 32)
	if err != nil {
		writeError(w, http.StatusNotFound, "no such row")
		return
	}
	var b settingsChangeBody
	if !decode(w, r, &b) {
		return
	}
	c := smart.SettingsChange{Toggle: b.Toggle, Selection: b.Selection, Time: b.Time, TimeOfDay: b.TimeOfDay, Integer: b.Integer, Float: b.Float}
	p, err := sn.SettingsChange(r.Context(), d.Address, screen, uint32(row), c)
	if err != nil {
		settingsError(w, err)
		return
	}
	s.log.Info("api: watch setting changed", "user", u.ID, "device", d.ID, "screen", screen, "row", row)
	writeJSON(w, http.StatusOK, settingsJSON(p))
}
