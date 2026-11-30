// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/micavoss/goarmin/pkg/sqlitex"
)

// Migration 23 adds legacy_pulled to the sync log: a run from before it reads 0, a new run keeps
// its count of recovered activities.
func TestSyncRunLegacyPulled(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "goarmin.db")
	now := time.Now()
	db, err := sqlitex.Open(path, sqlitex.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(ctx, migrations[:22]); err != nil {
		t.Fatal(err)
	}
	if _, err := db.W.ExecContext(ctx, `INSERT INTO devices (id, unit_id, created_at) VALUES (1, 7, ?)`, now.Unix()); err != nil {
		t.Fatal(err)
	}
	old := now.Add(-time.Hour)
	if _, err := db.W.ExecContext(ctx, `INSERT INTO sync_runs (device_id, started_at, finished_at, ok, pulled) VALUES (1, ?, ?, 1, 3)`,
		old.Unix(), old.Add(time.Minute).Unix()); err != nil {
		t.Fatal(err)
	}
	db.Close()

	st, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if v, err := st.db.Version(ctx); err != nil || v != len(migrations) || !strings.Contains(migrations[22], "legacy_pulled") {
		t.Fatalf("schema version %d of %d, %v", v, len(migrations), err)
	}
	if err := st.RecordSyncRun(ctx, SyncRun{DeviceID: 1, Started: now, Finished: now.Add(time.Minute), OK: true, Pulled: 1,
		LegacyPulled: 2}); err != nil {
		t.Fatal(err)
	}
	runs, err := st.RecentSyncRuns(ctx, 1, 10)
	if err != nil || len(runs) != 2 {
		t.Fatalf("runs %+v, %v", runs, err)
	}
	if runs[0].LegacyPulled != 2 || runs[0].Pulled != 1 || runs[1].LegacyPulled != 0 || runs[1].Pulled != 3 {
		t.Fatalf("runs %+v", runs)
	}
}
