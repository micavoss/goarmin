// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package api

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/micavoss/goarmin/internal/nodehub"
	"github.com/micavoss/goarmin/internal/store"
	"github.com/micavoss/goarmin/pkg/garmin/smart"
	"github.com/micavoss/goarmin/pkg/garmin/watch"
)

// settingsStub is a sync role that reaches the watch's settings: the home screen with a header,
// a spacer, a toggle, a selection, a link to a sub-screen, an action, a hidden and a disabled row.
type settingsStub struct {
	stubNode
	mu      sync.Mutex
	addrs   []string
	screens []uint32
	changes []smart.SettingsChange
	busy    bool
	on      bool
}

func (n *settingsStub) page(id uint32) (nodehub.SettingsPage, error) {
	if n.busy {
		return nodehub.SettingsPage{}, &nodehub.BusyError{Holder: nodehub.Holder{Kind: "sync"}}
	}
	if id != smart.SettingsHome {
		return nodehub.SettingsPage{}, fmt.Errorf("%w (%d)", watch.ErrNoSettingsScreen, id)
	}
	on, one := n.on, uint32(1)
	return nodehub.SettingsPage{
		Screen: &smart.SettingsScreen{ID: id, Title: "Settings", Rows: []smart.SettingsRow{
			{ID: 9, Type: smart.RowHeader},
			{ID: 1, Type: smart.RowHeader, Title: "Sound"},
			{ID: 2, Type: smart.RowSpacer},
			{ID: 3, Type: smart.RowToggle, Title: "Key Tones"},
			{ID: 4, Type: smart.RowDoubleLabel, Title: "Vibration", Link: &smart.SettingsLink{Type: smart.LinkSelection,
				Choices: []smart.SettingsChoice{{Title: "Off"}, {Title: "High"}}}},
			{ID: 5, Type: smart.RowSingleLabel, Title: "Connectivity", Link: &smart.SettingsLink{Type: smart.LinkInternal, Screen: 131575}},
			{ID: 6, Type: smart.RowAction, Title: "Reset"},
			{ID: 7, Type: smart.RowToggle, Title: "Hidden"},
			{ID: 8, Type: smart.RowToggle, Title: "Alarm Tones"},
		}, Menu: []smart.SettingsMenuItem{{Title: "Remove Device", Destructive: true}}},
		Values: &smart.SettingsValues{ID: id, Rows: []smart.SettingsValue{
			{RowID: 3, Toggle: &on, Subtext: map[bool]string{true: "On", false: "Off"}[on]},
			{RowID: 4, Selected: &one, Subtext: "High"},
			{RowID: 7, State: 1},
			{RowID: 8, State: 2, Toggle: &on},
		}}}, nil
}

func (n *settingsStub) SettingsScreen(_ context.Context, addr string, id uint32) (nodehub.SettingsPage, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.addrs, n.screens = append(n.addrs, addr), append(n.screens, id)
	return n.page(id)
}

func (n *settingsStub) SettingsChange(_ context.Context, addr string, id, row uint32, c smart.SettingsChange) (nodehub.SettingsPage, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if row == 6 {
		return nodehub.SettingsPage{}, fmt.Errorf("%w: Reset (an action; run it on the watch)", smart.ErrNotChangeable)
	}
	n.addrs, n.changes = append(n.addrs, addr), append(n.changes, c)
	if c.Toggle != nil {
		n.on = *c.Toggle
	}
	p, err := n.page(id)
	p.Change = &smart.ChangeResult{Status: 0}
	return p, err
}

func TestWatchSettings(t *testing.T) {
	node := &settingsStub{}
	e := newEnvWith(t, node)
	admin := e.admin()
	e.healthData("admin@example.invalid")
	ctx := context.Background()
	u, _ := e.st.UserByEmail(ctx, "admin@example.invalid")
	devs, _ := e.st.UserDevices(ctx, u.ID)
	if _, err := e.st.EnsureDevice(ctx, store.Device{UnitID: devs[0].UnitID, Address: "aa:bb:cc:dd:ee:01"}); err != nil {
		t.Fatal(err)
	}
	base := "/api/devices/" + fmt.Sprint(devs[0].ID) + "/settings/"

	sc := decodeJSON[settingsScreenJSON](t, admin.want(200, "GET", base+"home", nil))
	if sc.ID != smart.SettingsHome || sc.Title != "Settings" || node.addrs[0] != "AA:BB:CC:DD:EE:01" || node.screens[0] != smart.SettingsHome {
		t.Fatalf("screen %+v, calls %v %v", sc, node.addrs, node.screens)
	}
	// The untitled header, the spacer and the hidden row are left out; the rest keep their order.
	var kinds []string
	for _, r := range sc.Rows {
		kinds = append(kinds, r.Kind)
	}
	if got := strings.Join(kinds, " "); got != "header toggle selection screen action toggle" {
		t.Fatalf("kinds %q", got)
	}
	r := sc.Rows
	if !r[1].Editable || *r[1].Toggle || r[1].Subtext != "Off" {
		t.Fatalf("toggle %+v", r[1])
	}
	if !r[2].Editable || *r[2].Selected != 1 || len(r[2].Choices) != 2 || r[2].Choices[1].Title != "High" {
		t.Fatalf("selection %+v", r[2])
	}
	if r[3].Editable || r[3].Screen != 131575 {
		t.Fatalf("screen link %+v", r[3])
	}
	if r[4].Editable || !strings.Contains(r[4].WhyNot, "on the watch") {
		t.Fatalf("action %+v", r[4])
	}
	if !r[5].Disabled || r[5].Editable {
		t.Fatalf("disabled row %+v", r[5])
	}
	if len(sc.Menu) != 1 || !sc.Menu[0].Destructive {
		t.Fatalf("menu %+v", sc.Menu)
	}
	admin.want(200, "GET", base+fmt.Sprint(smart.SettingsHome), nil)
	admin.want(404, "GET", base+"5", nil)
	admin.want(404, "GET", base+"nope", nil)

	// A change comes back with the watch's answer and the screen read again.
	sc = decodeJSON[settingsScreenJSON](t, admin.want(200, "POST", base+"home/rows/3", map[string]any{"toggle": true}))
	if sc.Change == nil || sc.Change.Status != "ok" || !*sc.Rows[1].Toggle {
		t.Fatalf("after the change %+v", sc)
	}
	if len(node.changes) != 1 || !*node.changes[0].Toggle {
		t.Fatalf("changes %+v", node.changes)
	}
	admin.want(400, "POST", base+"home/rows/6", map[string]any{"toggle": true})
	admin.want(400, "POST", base+"home/rows/3", map[string]any{"toggle": true, "colour": "red"})
	admin.want(404, "POST", base+"home/rows/x", map[string]any{"toggle": true})

	node.busy = true
	if b := admin.want(409, "GET", base+"home", nil); !strings.Contains(string(b), "syncing") {
		t.Fatalf("busy: %s", b)
	}
	node.busy = false

	// Another account never reaches the watch.
	inv := decodeJSON[map[string]any](t, admin.want(201, "POST", "/api/admin/invites", map[string]string{}))
	b := e.client()
	b.want(201, "POST", "/api/invites/"+strings.TrimPrefix(inv["url"].(string), public+"/invite/")+"/accept",
		map[string]string{"email": "b@example.invalid", "password": password})
	b.want(404, "GET", base+"home", nil)
	b.want(404, "POST", base+"home/rows/3", map[string]any{"toggle": false})
}

// TestWatchSettingsNoNode: without a sync role, or one that cannot reach settings, it says so.
func TestWatchSettingsNoNode(t *testing.T) {
	for _, node := range []Node{nil, &stubNode{}} {
		e := newEnvWith(t, node)
		admin := e.admin()
		e.healthData("admin@example.invalid")
		ctx := context.Background()
		u, _ := e.st.UserByEmail(ctx, "admin@example.invalid")
		devs, _ := e.st.UserDevices(ctx, u.ID)
		if _, err := e.st.EnsureDevice(ctx, store.Device{UnitID: devs[0].UnitID, Address: "aa:bb:cc:dd:ee:01"}); err != nil {
			t.Fatal(err)
		}
		admin.want(503, "GET", "/api/devices/"+fmt.Sprint(devs[0].ID)+"/settings/home", nil)
	}
}
