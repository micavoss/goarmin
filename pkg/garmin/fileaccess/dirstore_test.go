// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package fileaccess_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"sync/atomic"
	"testing"
	"time"

	"github.com/micavoss/goarmin/pkg/fitid/fittest"
	"github.com/micavoss/goarmin/pkg/garmin/fakewatch"
	"github.com/micavoss/goarmin/pkg/garmin/fileaccess"
	"github.com/micavoss/goarmin/pkg/garmin/smart"
)

func TestDirStoreRoundTrip(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	s, err := fileaccess.OpenDirStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	a := fileaccess.Item{UID: smart.UUID{MSB: 0x4551174800000075, LSB: 0x1000000000000ce}, TypeName: "FIT_TYPE_32", Size: 4}
	b := fileaccess.Item{UID: smart.UUID{MSB: 1, LSB: 2}, TypeName: "../evil", Size: 3}
	next := uint32(38519)
	if n, err := s.SaveListing(ctx, []fileaccess.Item{a, b, a}, &next); err != nil || n != 2 {
		t.Fatalf("SaveListing: %d, %v", n, err)
	}
	fitBytes := []byte{14, 0x10, 0, 0, 0, 0, 0, 0, '.', 'F', 'I', 'T', 0, 0}
	if err := s.Persist(ctx, a, fitBytes); err != nil {
		t.Fatal(err)
	}
	if err := s.Persist(ctx, b, []byte("xyz")); err != nil {
		t.Fatal(err)
	}

	// A new process sees the same state.
	s, err = fileaccess.OpenDirStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if c, ok, _ := s.Cursor(ctx); !ok || c != 38519 {
		t.Fatalf("cursor %d %v", c, ok)
	}
	pend, _ := s.Pending(ctx)
	if len(pend) != 2 || !pend[0].Pulled || pend[0].UID != a.UID || pend[0].TypeName != "FIT_TYPE_32" {
		t.Fatalf("pending %+v", pend)
	}
	if err := s.Finish(ctx, a.UID, fileaccess.Archived); err != nil {
		t.Fatal(err)
	}
	s, _ = fileaccess.OpenDirStore(dir)
	if n, _ := s.SaveListing(ctx, []fileaccess.Item{a}, nil); n != 0 {
		t.Fatal("a finished item became pending again")
	}
	files, err := s.Files()
	if err != nil || len(files) != 2 {
		t.Fatalf("files %+v, %v", files, err)
	}
	for _, f := range files {
		got, err := os.ReadFile(f.Path)
		if err != nil {
			t.Fatal(err)
		}
		rel, _ := filepath.Rel(dir, f.Path)
		switch f.UID {
		case a.UID:
			if rel != filepath.Join("files", "FIT_TYPE_32", a.UID.String()+".fit") || f.Outcome != fileaccess.Archived || !bytes.Equal(got, fitBytes) {
				t.Errorf("a: %s %v", rel, f.Outcome)
			}
		case b.UID:
			if rel != filepath.Join("files", "unknown", b.UID.String()+".bin") || f.Outcome != 0 {
				t.Errorf("b: %s %v (the type name must not escape the store)", rel, f.Outcome)
			}
		}
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*", "*", ".tmp-*")); len(left) != 0 {
		t.Fatalf("temporary files left: %v", left)
	}
}

// The process dies between storing a file and archiving it: a new process with a fresh
// DirStore on the same directory finishes the job without pulling the file again.
func TestDirStoreCrashRecovery(t *testing.T) {
	var drops atomic.Int32
	w := newWatch(fakewatch.Options{Faults: fakewatch.Faults{
		DropOnArchive: func(_ *fakewatch.File, attempt int) bool { return attempt == 0 && drops.Add(1) == 2 },
	}})
	for i := range 4 {
		w.AddFile("FIT_TYPE_44", payload(uint64(i), 2500))
	}
	dir := t.TempDir()
	s1, err := fileaccess.OpenDirStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fileaccess.New(connect(t, w, 0, 0).conn, s1, fileaccess.Options{}).Sync(syncCtx(t)); err == nil {
		t.Fatal("first run survived the link loss")
	}
	s2, err := fileaccess.OpenDirStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	rep, err := fileaccess.New(connect(t, w, 0, 0).conn, s2, fileaccess.Options{}).Sync(syncCtx(t))
	if err != nil || rep.Pulled != 2 || rep.Archived != 3 || w.Unsynced() != 0 || w.Stats().Pulls != 4 {
		t.Fatalf("second run %+v, %v; unsynced %d, pulls %d", rep, err, w.Unsynced(), w.Stats().Pulls)
	}
	files, _ := s2.Files()
	if len(files) != 4 {
		t.Fatalf("%d files stored", len(files))
	}
	for _, f := range files {
		got, _ := os.ReadFile(f.Path)
		for _, wf := range w.Files() {
			if wf.UID == f.UID && !bytes.Equal(got, wf.Data) {
				t.Errorf("%s differs", f.Path)
			}
		}
	}
}

// IncludeSynced finds files another host already archived.
func TestSyncIncludeSynced(t *testing.T) {
	w := newWatch(fakewatch.Options{})
	for i := range 3 {
		w.AddFile("FIT_TYPE_4", payload(uint64(i), 1200))
	}
	// Another host archives all three.
	other := fileaccess.NewMemStore()
	if _, err := fileaccess.New(connect(t, w, 0, 0).conn, other, fileaccess.Options{}).Sync(syncCtx(t)); err != nil {
		t.Fatal(err)
	}
	ours := fileaccess.NewMemStore()
	rep, err := fileaccess.New(connect(t, w, 0, 0).conn, ours, fileaccess.Options{NoArchive: true}).Sync(syncCtx(t))
	if err != nil || rep.Pulled != 0 {
		t.Fatalf("default listing pulled %+v, %v", rep, err)
	}
	rep, err = fileaccess.New(connect(t, w, 0, 0).conn, ours, fileaccess.Options{NoArchive: true, IncludeSynced: true}).Sync(syncCtx(t))
	if err != nil || rep.Pulled != 3 {
		t.Fatalf("listing with synced items: %+v, %v", rep, err)
	}
}

// A file taken over the legacy transfer is recorded by what it is, not by its index, beside the
// FileAccess items and out of their lists.
func TestDirStoreLegacy(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	s, err := fileaccess.OpenDirStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	walk := fileaccess.LegacyItem{Index: 183, DataType: 128, SubType: 4, Number: 183,
		Time: fittest.FITTime(time.Now().Add(-72 * time.Hour)), Size: 6}
	if s.HasLegacy(walk) {
		t.Fatal("an empty store has the walk")
	}
	f, err := s.PersistLegacy(ctx, walk, []byte("walk.."))
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(dir, "files", "FIT_TYPE_4", walk.Name()); f.Path != want || f.TypeName != "FIT_TYPE_4" || f.Size != 6 {
		t.Fatalf("stored %+v, want it at %s", f, want)
	}
	if b, err := os.ReadFile(f.Path); err != nil || string(b) != "walk.." {
		t.Fatalf("file %q, %v", b, err)
	}
	if !regexp.MustCompile(`^legacy-183-\d+-6\.fit$`).MatchString(walk.Name()) ||
		regexp.MustCompile(`^[0-9a-f]{16}-[0-9a-f]{16}\.fit$`).MatchString(walk.Name()) {
		t.Fatalf("name %s", walk.Name())
	}

	// A new process knows it, also at another index; FileAccess's lists stay without it.
	s, err = fileaccess.OpenDirStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	moved := walk
	moved.Index = 12
	if !s.HasLegacy(walk) || !s.HasLegacy(moved) {
		t.Fatal("the walk is forgotten")
	}
	other := walk
	other.Size++
	if s.HasLegacy(other) {
		t.Fatal("another file counts as the walk")
	}
	if files, _ := s.Files(); len(files) != 0 {
		t.Fatalf("files %+v", files)
	}
	if pend, _ := s.Pending(ctx); len(pend) != 0 {
		t.Fatalf("pending %+v", pend)
	}
	if _, err := s.PersistLegacy(ctx, fileaccess.LegacyItem{DataType: 255, SubType: 1}, []byte("x")); err == nil {
		t.Fatal("a file that is not FIT was stored")
	}

	// Holds sees FileAccess items, pending and finished, and keeps the legacy record through
	// their commits.
	act := fileaccess.Item{UID: smart.UUID{MSB: 7, LSB: 1<<56 | 900}, TypeName: "FIT_TYPE_4", Size: 900}
	isAct := func(it fileaccess.Item) bool { return it.TypeName == "FIT_TYPE_4" && uint32(it.UID.LSB) == 900 }
	if s.Holds(isAct) {
		t.Fatal("holds an activity before its listing")
	}
	if _, err := s.SaveListing(ctx, []fileaccess.Item{act}, nil); err != nil {
		t.Fatal(err)
	}
	if !s.Holds(isAct) {
		t.Fatal("a pending activity is not held")
	}
	if err := s.Finish(ctx, act.UID, fileaccess.Kept); err != nil {
		t.Fatal(err)
	}
	s, _ = fileaccess.OpenDirStore(dir)
	if !s.Holds(isAct) || !s.HasLegacy(walk) {
		t.Fatal("lost a record in the commit")
	}
}
