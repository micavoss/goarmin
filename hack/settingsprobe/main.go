// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

//go:build listprobe

// settingsprobe reads the watch's own settings menus over the realtime settings service
// (docs/protocol/09) with watch.Settings: a screen's rows, where each leads, whether goarmin may
// change it, and its current value. -screen picks the screen (the settings home by default);
// -open also reads every screen the rows link to, one level down. Only -toggle SCREEN:ROW
// changes anything: it flips that toggle and flips it back. The sync node must be stopped first.
//
//	go build -tags listprobe -o bin/settingsprobe ./hack/settingsprobe && bin/settingsprobe
//	bin/settingsprobe -screen 36357
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/micavoss/goarmin/internal/config"
	"github.com/micavoss/goarmin/internal/syncnode"
	"github.com/micavoss/goarmin/pkg/garmin/fileaccess"
	"github.com/micavoss/goarmin/pkg/garmin/smart"
	"github.com/micavoss/goarmin/pkg/garmin/watch"
)

func watchAddress(flagValue, dataDir string) (string, error) {
	if flagValue != "" {
		return strings.ToUpper(flagValue), nil
	}
	known, err := syncnode.KnownWatches(dataDir)
	if err != nil {
		return "", err
	}
	if len(known) != 1 {
		return "", fmt.Errorf("%d watches known; say which one with -device", len(known))
	}
	for a := range known {
		return a, nil
	}
	return "", nil
}

func value(v smart.SettingsValue) string {
	var p []string
	if v.Toggle != nil {
		p = append(p, fmt.Sprintf("toggle=%v", *v.Toggle))
	}
	if v.Selected != nil {
		p = append(p, fmt.Sprintf("selected=%d", *v.Selected))
	}
	if v.Seconds != nil {
		p = append(p, fmt.Sprintf("seconds=%d", *v.Seconds))
	}
	if v.Float != nil {
		p = append(p, fmt.Sprintf("float=%g", *v.Float))
	}
	if v.Integer != nil {
		p = append(p, fmt.Sprintf("integer=%d", *v.Integer))
	}
	for _, s := range []struct{ k, v string }{{"subtext", v.Subtext}, {"formatted", v.Formatted}, {"unit", v.Unit}, {"text", v.Text}} {
		if s.v != "" {
			p = append(p, fmt.Sprintf("%s=%q", s.k, s.v))
		}
	}
	if v.State != 0 {
		p = append(p, fmt.Sprintf("state=%d", v.State))
	}
	return strings.Join(p, " ")
}

func show(st *watch.Settings, ctx context.Context, id uint32, open bool) error {
	sc, vals, err := st.Screen(ctx, id)
	if err != nil {
		return fmt.Errorf("screen %d: %w", id, err)
	}
	byRow := map[uint32]smart.SettingsValue{}
	for _, v := range vals.Rows {
		byRow[v.RowID] = v
	}
	fmt.Printf("\n=== screen %d %q (status %d), %d rows, %d menu items, %d values\n", sc.ID, sc.Title, sc.Status, len(sc.Rows), len(sc.Menu), len(vals.Rows))
	var links []uint32
	for _, r := range sc.Rows {
		link := ""
		if r.Link != nil {
			link = " -> " + r.Link.Type.String()
			if r.Link.Screen != 0 {
				link += fmt.Sprintf(" %d", r.Link.Screen)
				if r.Link.Type == smart.LinkInternal || r.Link.Type == smart.LinkInternalReinstantiate {
					links = append(links, r.Link.Screen)
				}
			}
			if n := len(r.Link.Choices); n > 0 {
				var c []string
				for _, ch := range r.Link.Choices {
					c = append(c, ch.Title)
				}
				link += fmt.Sprintf(" [%s]", strings.Join(c, " | "))
			}
			if r.Link.Min != nil && r.Link.Max != nil {
				link += fmt.Sprintf(" %g..%g", *r.Link.Min, *r.Link.Max)
			}
		}
		ok, why := r.Editable()
		edit := "-"
		if ok {
			edit = "EDITABLE"
		} else if why != "" {
			edit = "(" + why + ")"
		}
		fmt.Printf("  row %3d %-24s %-40q%s  %s  %s\n", r.ID, r.Type, r.Title, link, edit, value(byRow[r.ID]))
	}
	for _, m := range sc.Menu {
		fmt.Printf("  menu %3d %q destructive=%v (never run by goarmin)\n", m.ID, m.Title, m.Destructive)
	}
	if open {
		for _, l := range links {
			if err := show(st, ctx, l, false); err != nil {
				fmt.Println("   ", err)
			}
		}
	}
	return nil
}

func main() {
	device := flag.String("device", config.String("GOARMIN_DEVICE", ""), "the paired watch (AA:BB:CC:DD:EE:FF); empty: the only one node.json knows")
	adapter := flag.String("adapter", config.String("GOARMIN_ADAPTER", "hci0"), "Bluetooth adapter")
	screen := flag.Uint("screen", uint(smart.SettingsHome), "the screen to read")
	open := flag.Bool("open", false, "also read every screen the rows link to, one level down")
	toggle := flag.String("toggle", "", "SCREEN:ROW: flip this toggle, read it, and flip it back")
	locale := flag.String("locale", "en_US", "the language the watch writes its menus in")
	flag.Parse()
	addr, err := watchAddress(*device, config.DataDir())
	if err != nil {
		fmt.Fprintln(os.Stderr, "settingsprobe:", err)
		os.Exit(2)
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	opt := syncnode.IdentifyOptions{DataDir: config.DataDir(), Adapter: *adapter, Address: addr, Logger: logger,
		Step: func(s string) { fmt.Println("step:", s) }}
	_, err = syncnode.WithEngine(ctx, opt, func(ctx context.Context, eng *fileaccess.Engine) error {
		st := watch.NewSettings(eng.ProbeConn(), *locale)
		defer st.Close()
		if *toggle == "" {
			return show(st, ctx, uint32(*screen), *open)
		}
		a, b, ok := strings.Cut(*toggle, ":")
		sid, e1 := strconv.ParseUint(a, 10, 32)
		rid, e2 := strconv.ParseUint(b, 10, 32)
		if !ok || e1 != nil || e2 != nil {
			return fmt.Errorf("-toggle wants SCREEN:ROW")
		}
		sc, vals, err := st.Screen(ctx, uint32(sid))
		if err != nil {
			return err
		}
		var cur *bool
		for _, v := range vals.Rows {
			if v.RowID == uint32(rid) {
				cur = v.Toggle
			}
		}
		for _, r := range sc.Rows {
			if r.ID == uint32(rid) {
				if ok, why := r.Editable(); !ok || r.Type != smart.RowToggle {
					return fmt.Errorf("row %d (%s) is no editable toggle: %s", rid, r.Title, why)
				}
			}
		}
		if cur == nil {
			return fmt.Errorf("row %d has no toggle value", rid)
		}
		for i, want := range []bool{!*cur, *cur} {
			res, err := st.Change(ctx, uint32(sid), uint32(rid), smart.SettingsChange{Toggle: &want})
			if err != nil {
				return fmt.Errorf("change %d: %w", i+1, err)
			}
			fmt.Printf("change %d to %v: status %d, message %q %q, invalidate %v, exit %v\n", i+1, want, res.Status, res.Title, res.Message, res.Invalidate, res.Exit)
			_, after, err := st.Screen(ctx, uint32(sid))
			if err != nil {
				return err
			}
			for _, v := range after.Rows {
				if v.RowID == uint32(rid) {
					fmt.Printf("  now: %s\n", value(v))
				}
			}
		}
		return nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "settingsprobe:", err)
		os.Exit(1)
	}
}
