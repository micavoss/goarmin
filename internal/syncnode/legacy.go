// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package syncnode

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/muktihari/fit/profile/typedef"

	"github.com/micavoss/goarmin/pkg/fitid"
	"github.com/micavoss/goarmin/pkg/garmin/fileaccess"
	"github.com/micavoss/goarmin/pkg/garmin/legacy"
)

// The legacy pass (Options.Legacy) runs after a good FileAccess sync. The fenix 8 drops an
// activity from its FileAccess listing once another app, Garmin Connect on the phone, synced it,
// but its older GFDI file directory keeps it (docs/protocol/05). The pass downloads such
// activities from there (pkg/garmin/legacy). It only reads: it never sends SET_FILE_FLAG, so
// nothing on the watch changes and the other app is not disturbed.

// LegacyReport is what the legacy pass of a sync did.
type LegacyReport struct {
	Listed int // activities in the watch's legacy directory
	// Pulled counts the activities recovered from it: stored in the spool, and handed to the
	// server with Options.Hand.
	Pulled int
	Bytes  int64
	// Failed counts a directory that could not be read and activities that could not be
	// recovered; those are tried again in the next sync.
	Failed int
}

// The legacy pass's bounds by default: a download without a chunk for legacyStall fails, and
// the pass ends after legacyMax (the 116 KB walk took 5.4 s on the fenix 8).
const (
	legacyStall = 20 * time.Second
	legacyMax   = 5 * time.Minute
)

// legacyPass recovers the activities the watch's legacy directory has and the store has not:
// none it took before, none FileAccess brought.
func legacyPass(ctx context.Context, link legacy.Link, store *fileaccess.DirStore, opt Options) LegacyReport {
	var rep LegacyReport
	stall, budget := opt.LegacyStall, opt.LegacyMax
	if stall <= 0 {
		stall = legacyStall
	}
	if budget <= 0 {
		budget = legacyMax
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	log := opt.Logger
	c := legacy.New(link, legacy.Options{Stall: stall, Logger: log})
	defer c.Close()
	entries, err := c.Directory(ctx)
	if err != nil {
		log.Warn("syncnode: reading the watch's legacy file directory", "err", err)
		rep.Failed++
		return rep
	}
	for _, e := range entries {
		if !e.FIT(uint8(typedef.FileActivity)) {
			continue
		}
		rep.Listed++
		it := fileaccess.LegacyItem{Index: e.Index, DataType: e.DataType, SubType: e.SubType, Number: e.Number, Time: e.Time, Size: e.Size}
		if store.HasLegacy(it) || store.Holds(sameActivity(e.Size)) {
			continue
		}
		data, err := c.Download(ctx, e.Index)
		if err == nil {
			err = checkLegacyActivity(data, e.Size)
		}
		if err != nil {
			rep.Failed++
			log.Warn("syncnode: recovering an activity from the watch's legacy directory", "index", e.Index, "size", e.Size, "err", err)
			if ctx.Err() != nil {
				break // out of time: the rest waits for the next sync
			}
			continue
		}
		f, err := store.PersistLegacy(ctx, it, data)
		if err != nil {
			rep.Failed++
			log.Warn("syncnode: storing an activity from the watch's legacy directory", "index", e.Index, "err", err)
			continue
		}
		rep.Pulled++
		rep.Bytes += int64(len(data))
		log.Info("syncnode: recovered an activity another app had synced", "index", e.Index, "recorded", e.At(), "size", len(data),
			"name", it.Name())
		if opt.Hand != nil {
			handLegacy(ctx, opt, f)
		}
	}
	return rep
}

// handLegacy gives a recovered activity to the server and removes the spool copy once it did;
// otherwise the spool keeps it for the next sync's import.
func handLegacy(ctx context.Context, opt Options, f fileaccess.StoredFile) {
	if err := opt.Hand(ctx, f); err != nil {
		opt.Logger.Info("syncnode: the server does not have the recovered activity yet; it waits in the spool", "path", f.Path, "err", err)
		return
	}
	if err := os.Remove(f.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
		opt.Logger.Warn("syncnode: removing a handed file from the spool", "path", f.Path, "err", err)
	}
}

// sameActivity matches a FileAccess activity of size bytes. The low 32 bits of a FileAccess
// uid are the file's size (FIT_TYPE_74 …-01000000000049e0 is 18912 bytes on the fenix 8).
func sameActivity(size uint32) func(fileaccess.Item) bool {
	return func(it fileaccess.Item) bool {
		return IsActivity(it) && (uint32(it.UID.LSB) == size || it.Size == uint64(size))
	}
}

// checkLegacyActivity accepts a complete, valid FIT activity of the size the directory gave.
func checkLegacyActivity(data []byte, size uint32) error {
	if uint64(len(data)) != uint64(size) {
		return fmt.Errorf("syncnode: %d bytes arrived, the directory says %d", len(data), size)
	}
	info, err := fitid.Inspect(data)
	if err != nil {
		return err
	}
	if info.Type != typedef.FileActivity {
		return fmt.Errorf("syncnode: a FIT file of type %d, not an activity", info.Type)
	}
	return nil
}
