// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package syncnode

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/muktihari/fit/profile/typedef"

	"github.com/micavoss/goarmin/pkg/fitid/fittest"
	"github.com/micavoss/goarmin/pkg/garmin/fakewatch"
	"github.com/micavoss/goarmin/pkg/garmin/fileaccess"
	"github.com/micavoss/goarmin/pkg/garmin/multilink"
	"github.com/micavoss/goarmin/pkg/garmin/multilink/memlink"
)

func opener(w *fakewatch.Watch) func(context.Context, int) (multilink.Link, io.Closer, error) {
	return func(_ context.Context, _ int) (multilink.Link, io.Closer, error) {
		a, b := memlink.Pipe(memlink.Options{})
		go func() { _ = w.Serve(context.Background(), b) }()
		return a, a, nil
	}
}

// legacyName is how a recovered file is named: never like a FileAccess uid.
var legacyName = regexp.MustCompile(`^legacy-\d+-\d+-\d+\.fit$`)

// Another app synced an activity, and the watch dropped it from every FileAccess listing: the
// legacy pass recovers it from the watch's directory and hands it over, once. Activities that
// came over FileAccess, in this sync or before, are not downloaded again, and nothing on the
// watch is flagged.
func TestLegacyRecoversDelistedActivity(t *testing.T) {
	now := time.Now()
	serial := uint32(3_500_000_001)
	w := fakewatch.New(fakewatch.Options{})
	earlier := w.AddFile("FIT_TYPE_4", fittest.File(typedef.FileActivity, serial, now.Add(-50*time.Hour), 25))
	w.AddFile("FIT_TYPE_32", fittest.File(typedef.FileMonitoringB, serial, now.Add(-time.Hour), 30))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	dir := t.TempDir()
	server := map[string][]byte{} // by the name it was handed under
	hand := func(_ context.Context, f fileaccess.StoredFile) error {
		b, err := os.ReadFile(f.Path)
		if err != nil {
			return err
		}
		server[filepath.Base(f.Path)] = b
		return nil
	}

	// A first sync, by goarmin: the earlier activity comes over FileAccess.
	res, err := SyncWith(ctx, Options{DataDir: dir, NoArchive: true, Hand: hand, Legacy: true}, addr, opener(w), []int{0})
	if err != nil {
		t.Fatalf("first sync: %v", err)
	}
	if res.Report.Pulled != 2 || res.Legacy != (LegacyReport{Listed: 1}) {
		t.Fatalf("first sync %+v, legacy %+v", res.Report, res.Legacy)
	}

	// The walk, which Garmin Connect then synced; and the earlier activity, delisted as well.
	walkData := fittest.File(typedef.FileActivity, serial, now.Add(-30*time.Hour), 40)
	walk := w.AddFile("FIT_TYPE_4", walkData)
	fresh := w.AddFile("FIT_TYPE_4", fittest.File(typedef.FileActivity, serial, now.Add(-10*time.Minute), 15))
	for _, f := range []*fakewatch.File{walk, earlier} {
		w.SetSynced(f.UID, true)
		w.SetDelisted(f.UID, true)
	}
	res, err = SyncWith(ctx, Options{DataDir: dir, NoArchive: true, Hand: hand, Legacy: true}, addr, opener(w), []int{0})
	if err != nil {
		t.Fatalf("second sync: %v", err)
	}
	if res.Report.Pulled != 1 { // the fresh activity, over FileAccess
		t.Fatalf("second sync %+v", res.Report)
	}
	if l := res.Legacy; l.Listed != 3 || l.Pulled != 1 || l.Failed != 0 || l.Bytes != int64(len(walkData)) {
		t.Fatalf("legacy %+v", l)
	}
	var recovered []string
	for name, b := range server {
		if legacyName.MatchString(name) {
			recovered = append(recovered, name)
			if !bytes.Equal(b, walkData) {
				t.Fatalf("%s: not the walk's bytes", name)
			}
		}
	}
	if len(recovered) != 1 || server[fresh.UID.String()+".fit"] == nil {
		t.Fatalf("the server has %d recovered files; names %v", len(recovered), keys(server))
	}
	// Handed: gone from the spool, kept in the record.
	if _, err := os.Stat(filepath.Join(res.StoreDir, "files", "FIT_TYPE_4", recovered[0])); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the handed file is still in the spool: %v", err)
	}
	state, _ := os.ReadFile(filepath.Join(res.StoreDir, "state.json"))
	if !strings.Contains(string(state), `"legacy"`) {
		t.Fatal("no legacy record in the spool's state")
	}

	// The next sync downloads nothing again.
	res, err = SyncWith(ctx, Options{DataDir: dir, NoArchive: true, Hand: hand, Legacy: true}, addr, opener(w), []int{0})
	if err != nil || res.Legacy.Pulled != 0 || res.Legacy.Listed != 3 {
		t.Fatalf("third sync: legacy %+v, %v", res.Legacy, err)
	}
	st := w.Stats()
	if st.Directories != 3 || st.Downloads != 1 || st.SetFileFlags != 0 {
		t.Fatalf("the watch sent %d directories and %d files, got %d SET_FILE_FLAGs", st.Directories, st.Downloads, st.SetFileFlags)
	}
	for _, f := range w.Files() {
		if f.Archived {
			t.Fatalf("%s: flagged in the legacy directory", f)
		}
	}
}

// Without Options.Legacy nothing asks the watch's directory.
func TestLegacyOff(t *testing.T) {
	now := time.Now()
	w := fakewatch.New(fakewatch.Options{})
	walk := w.AddFile("FIT_TYPE_4", fittest.File(typedef.FileActivity, 3_500_000_001, now.Add(-30*time.Hour), 40))
	w.SetSynced(walk.UID, true)
	w.SetDelisted(walk.UID, true)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	res, err := SyncWith(ctx, Options{DataDir: t.TempDir(), NoArchive: true}, addr, opener(w), []int{0})
	if err != nil {
		t.Fatal(err)
	}
	if res.Report.Listed != 0 || res.Legacy != (LegacyReport{}) || w.Stats().Directories != 0 || w.Stats().Downloads != 0 {
		t.Fatalf("report %+v, legacy %+v, watch %+v", res.Report, res.Legacy, w.Stats())
	}
}

// A corrupt chunk is asked for again; a file the watch is not ready for, or that stalls, fails
// and is recovered in a later sync. Without Hand the spool keeps what was recovered.
func TestLegacyFaults(t *testing.T) {
	now := time.Now()
	serial := uint32(3_500_000_001)
	var corrupt, notReady, stall *fakewatch.File
	w := fakewatch.New(fakewatch.Options{ChunkSize: 500, Faults: fakewatch.Faults{
		CorruptChunk: func(f *fakewatch.File, attempt int) bool { return f == corrupt && attempt == 0 },
		DownloadStatus: func(f *fakewatch.File, attempt int) (byte, bool) {
			return 3, f == notReady && attempt < 2 // NOT_READY, also on the retry
		},
		StallDownload: func(f *fakewatch.File, attempt int) bool { return f == stall && attempt == 0 },
	}})
	corrupt = w.AddFile("FIT_TYPE_4", fittest.File(typedef.FileActivity, serial, now.Add(-3*time.Hour), 30))
	notReady = w.AddFile("FIT_TYPE_4", fittest.File(typedef.FileActivity, serial, now.Add(-2*time.Hour), 20))
	stall = w.AddFile("FIT_TYPE_4", fittest.File(typedef.FileActivity, serial, now.Add(-time.Hour), 10))
	for _, f := range []*fakewatch.File{corrupt, notReady, stall} {
		w.SetSynced(f.UID, true)
		w.SetDelisted(f.UID, true)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	dir := t.TempDir()
	opt := Options{DataDir: dir, NoArchive: true, Legacy: true, LegacyStall: 300 * time.Millisecond}
	res, err := SyncWith(ctx, opt, addr, opener(w), []int{0})
	if err != nil {
		t.Fatal(err)
	}
	if l := res.Legacy; l.Listed != 3 || l.Pulled != 1 || l.Failed != 2 {
		t.Fatalf("first sync: legacy %+v", l)
	}
	res, err = SyncWith(ctx, opt, addr, opener(w), []int{0})
	if err != nil {
		t.Fatal(err)
	}
	if l := res.Legacy; l.Pulled != 2 || l.Failed != 0 {
		t.Fatalf("second sync: legacy %+v", l)
	}
	spool, _ := filepath.Glob(filepath.Join(res.StoreDir, "files", "FIT_TYPE_4", "legacy-*.fit"))
	if len(spool) != 3 {
		t.Fatalf("spool %v", spool)
	}
	for _, f := range []*fakewatch.File{corrupt, notReady, stall} {
		found := false
		for _, p := range spool {
			b, _ := os.ReadFile(p)
			found = found || bytes.Equal(b, f.Data)
		}
		if !found {
			t.Fatalf("%s is not in the spool", f)
		}
	}
	if w.Stats().SetFileFlags != 0 {
		t.Fatal("SET_FILE_FLAG sent")
	}
}

func keys(m map[string][]byte) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}
