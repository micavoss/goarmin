// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package nodehub

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/micavoss/goarmin/internal/syncnode"
	"github.com/micavoss/goarmin/pkg/garmin/smart"
)

// fakeSettings is a watch's settings menus: screen 1 with a toggle, a selection and an action.
type fakeSettings struct {
	mu      sync.Mutex
	opened  int
	ended   chan struct{}
	toggle  bool
	vib     uint32
	changes []smart.SettingsChange
	fail    error // the link does not open
}

func (f *fakeSettings) Screen(_ context.Context, id uint32) (*smart.SettingsScreen, *smart.SettingsValues, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if id != 1 {
		return &smart.SettingsScreen{ID: id, Status: 2}, &smart.SettingsValues{ID: id}, errors.New("no such screen")
	}
	on, vib := f.toggle, f.vib
	return &smart.SettingsScreen{ID: 1, Title: "Sound", Rows: []smart.SettingsRow{
			{ID: 1, Type: smart.RowToggle, Title: "Key Tones"},
			{ID: 2, Type: smart.RowDoubleLabel, Title: "Vibration", Link: &smart.SettingsLink{Type: smart.LinkSelection,
				Choices: []smart.SettingsChoice{{Title: "Off"}, {Title: "High"}}}},
			{ID: 3, Type: smart.RowAction, Title: "Reset"},
			{ID: 4, Type: smart.RowToggle, Title: "Alarm Tones"},
		}},
		&smart.SettingsValues{ID: 1, Rows: []smart.SettingsValue{{RowID: 1, Toggle: &on}, {RowID: 2, Selected: &vib},
			{RowID: 4, State: 2, Toggle: &on}}}, nil
}

func (f *fakeSettings) Change(_ context.Context, _, row uint32, c smart.SettingsChange) (*smart.ChangeResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.changes = append(f.changes, c)
	switch {
	case row == 1 && c.Toggle != nil:
		f.toggle = *c.Toggle
	case row == 2 && c.Selection != nil:
		f.vib = *c.Selection
	}
	return &smart.ChangeResult{Status: 0}, nil
}

func (f *fakeSettings) open(ctx context.Context, _ syncnode.Options, fn func(ctx context.Context, c SettingsClient) error) (syncnode.Result, error) {
	f.mu.Lock()
	f.opened++
	fail := f.fail
	f.mu.Unlock()
	defer func() { f.ended <- struct{}{} }()
	if fail != nil {
		return syncnode.Result{}, fail
	}
	return syncnode.Result{}, fn(ctx, f)
}

func settingsHub(t *testing.T) (*Hub, *fake, *fakeSettings) {
	t.Helper()
	h, f, st := newHub(t)
	if _, err := st.ClaimSetup(context.Background(), "admin@example.invalid", "", "x"); err != nil {
		t.Fatal(err)
	}
	fs := &fakeSettings{ended: make(chan struct{}, 4)}
	h.opt.Settings = fs.open
	h.opt.SettingsLinger = 50 * time.Millisecond
	return h, f, fs
}

// waitSettingsClosed waits until no settings session is open (Bluetooth is free by then).
func waitSettingsClosed(t *testing.T, h *Hub) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		h.mu.Lock()
		n := len(h.settings)
		h.mu.Unlock()
		if n == 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the settings session did not close")
}

// TestSettingsReadChangeAndLinger: reads and changes share one link, a change comes back with
// the screen read again, and the link closes after the linger, freeing Bluetooth.
func TestSettingsReadChangeAndLinger(t *testing.T) {
	h, f, fs := settingsHub(t)
	ctx := context.Background()
	p, err := h.SettingsScreen(ctx, addr, 1)
	if err != nil || p.Screen.Title != "Sound" || len(p.Values.Rows) != 3 || *p.Values.Rows[0].Toggle {
		t.Fatalf("screen %+v %v", p, err)
	}
	if b, ok := h.Busy(); !ok || b.Kind != "settings" || b.Addr != addr {
		t.Fatalf("Bluetooth holder %+v %v", b, ok)
	}
	on := true
	p, err = h.SettingsChange(ctx, addr, 1, 1, smart.SettingsChange{Toggle: &on})
	if err != nil || p.Change == nil || p.Change.Status != 0 || !*p.Values.Rows[0].Toggle {
		t.Fatalf("change %+v %v", p, err)
	}
	two := uint32(1)
	if _, err := h.SettingsChange(ctx, addr, 1, 2, smart.SettingsChange{Selection: &two}); err != nil {
		t.Fatal(err)
	}
	if fs.opened != 1 {
		t.Fatalf("%d links for three calls", fs.opened)
	}
	// While the session is open, a scheduled sync is skipped.
	scheduled(h, ctx)
	if len(f.syncs) != 0 {
		t.Fatal("a scheduled sync ran during the settings session")
	}
	select {
	case <-fs.ended:
	case <-time.After(5 * time.Second):
		t.Fatal("the settings link did not close after the linger")
	}
	waitSettingsClosed(t, h)
	scheduled(h, ctx)
	if len(f.syncs) != 1 {
		t.Fatalf("%d syncs after the settings session", len(f.syncs))
	}
	// A later call opens a new link.
	if _, err := h.SettingsScreen(ctx, addr, 1); err != nil || fs.opened != 2 {
		t.Fatalf("second session: %v, %d links", err, fs.opened)
	}
}

// TestSettingsChangeRefused: the node checks the row as the watch describes it before anything
// is sent: an action, a value of the wrong kind and an unknown row never reach the watch.
func TestSettingsChangeRefused(t *testing.T) {
	h, _, fs := settingsHub(t)
	ctx := context.Background()
	on := true
	three := uint32(3)
	for _, c := range []struct {
		row  uint32
		ch   smart.SettingsChange
		want error
	}{
		{3, smart.SettingsChange{Toggle: &on}, smart.ErrNotChangeable},
		{1, smart.SettingsChange{Selection: &three}, smart.ErrSettingsChange},
		{2, smart.SettingsChange{Selection: &three}, smart.ErrSettingsChange},
		{9, smart.SettingsChange{Toggle: &on}, ErrNoSuchRow},
		{4, smart.SettingsChange{Toggle: &on}, smart.ErrNotChangeable}, // disabled on the watch
	} {
		if _, err := h.SettingsChange(ctx, addr, 1, c.row, c.ch); !errors.Is(err, c.want) {
			t.Errorf("row %d: %v, want %v", c.row, err, c.want)
		}
	}
	if len(fs.changes) != 0 {
		t.Fatalf("%d changes reached the watch", len(fs.changes))
	}
}

// TestSettingsBusyUnknownAndFailing: a busy watch is a BusyError, an unknown watch ErrUnknown,
// and a link that does not open hands its error to the call.
func TestSettingsBusyUnknownAndFailing(t *testing.T) {
	h, f, fs := settingsHub(t)
	ctx := context.Background()
	if _, err := h.SettingsScreen(ctx, "AA:BB:CC:DD:EE:99", 1); !errors.Is(err, ErrUnknown) {
		t.Fatalf("unknown watch: %v", err)
	}
	f.block = make(chan struct{})
	done := make(chan struct{})
	go func() {
		asked(h, ctx)
		close(done)
	}()
	deadline := time.Now().Add(2 * time.Second)
	for !h.Status(addr).Running && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	_, err := h.SettingsScreen(ctx, addr, 1)
	var busy *BusyError
	if !errors.As(err, &busy) || busy.Holder.Kind != "sync" {
		t.Fatalf("settings during a sync: %v", err)
	}
	close(f.block)
	<-done
	fs.fail = errors.New("watch: not in range")
	if _, err := h.SettingsScreen(ctx, addr, 1); err == nil || err.Error() != "watch: not in range" {
		t.Fatalf("failing link: %v", err)
	}
	waitSettingsClosed(t, h)
	if _, busy := h.Busy(); busy {
		t.Fatal("a failed link kept Bluetooth")
	}
}

// TestRunEndsSettings: stopping the hub ends an open settings session before Run returns.
func TestRunEndsSettings(t *testing.T) {
	h, _, fs := settingsHub(t)
	h.opt.SettingsLinger = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		h.Run(ctx)
		close(done)
	}()
	if _, err := h.SettingsScreen(context.Background(), addr, 1); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return with a settings session open")
	}
	select {
	case <-fs.ended:
	default:
		t.Fatal("Run returned before the settings link ended")
	}
	if _, err := h.SettingsScreen(context.Background(), addr, 1); !errors.Is(err, ErrStopping) {
		t.Fatalf("settings after stop: %v", err)
	}
}
