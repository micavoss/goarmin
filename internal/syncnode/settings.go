// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package syncnode

import (
	"context"
	"io"
	"log/slog"
	"time"

	"github.com/micavoss/goarmin/pkg/bluez"
	"github.com/micavoss/goarmin/pkg/garmin/gattlink"
	"github.com/micavoss/goarmin/pkg/garmin/watch"
)

// SettingsLocale is the language goarmin asks the watch to write its settings menus in.
const SettingsLocale = "en_US"

// Settings connects to the watch over BlueZ and runs fn with a client of the watch's own
// settings menus (docs/protocol/09), then disconnects. No files are synced.
func Settings(ctx context.Context, opt Options, fn func(ctx context.Context, s *watch.Settings) error) (Result, error) {
	addr, err := resolveAddress(opt)
	if err != nil {
		return Result{Address: addr, Battery: noBattery}, err
	}
	bz, err := bluez.Open()
	if err != nil {
		return Result{Address: addr, Battery: noBattery}, err
	}
	defer bz.Close()
	start := time.Now()
	gw, err := gattlink.Connect(ctx, bz, opt.Adapter, addr)
	if err != nil {
		return Result{Address: addr, Battery: noBattery}, err
	}
	defer func() {
		dctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = gw.Disconnect(dctx)
	}()
	return settingsWith(ctx, opt, addr, gw.Open, gw.Pairs, start, fn)
}

func settingsWith(ctx context.Context, opt Options, addr string, open watch.Opener, pairs []int, start time.Time,
	fn func(ctx context.Context, s *watch.Settings) error) (Result, error) {
	res := Result{Address: addr, Battery: noBattery}
	if opt.Logger == nil {
		opt.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	wopt := watchOptions(opt)
	d, err := dial(ctx, opt.DataDir, addr, open, pairs, wopt)
	res.Attempts = d.tries
	if err != nil {
		return res, err
	}
	conn := d.conn
	defer d.closer.Close()
	defer conn.Close()
	res.Handshake = time.Since(start)
	res.Device, res.Pair, res.Reliable, res.Client = conn.Device, d.pair, conn.GFDI.Reliable(), d.client
	st := watch.NewSettings(conn, SettingsLocale)
	defer st.Close()
	// The link ends with fn, or earlier when the watch drops it.
	fctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-conn.Done():
			cancel()
		case <-fctx.Done():
		}
	}()
	err = fn(fctx, st)
	if ctx.Err() == nil && fctx.Err() != nil && conn.Err() != nil {
		return res, conn.Err()
	}
	return res, err
}
