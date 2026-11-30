// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package nodeclient_test

import (
	"context"
	"io"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"github.com/muktihari/fit/profile/typedef"

	"github.com/micavoss/goarmin/internal/nodeclient"
	"github.com/micavoss/goarmin/internal/nodehub"
	"github.com/micavoss/goarmin/internal/nodeproto"
	"github.com/micavoss/goarmin/internal/store"
	"github.com/micavoss/goarmin/internal/syncnode"
	"github.com/micavoss/goarmin/pkg/bluez"
	"github.com/micavoss/goarmin/pkg/fitid/fittest"
	"github.com/micavoss/goarmin/pkg/garmin/fakewatch"
	"github.com/micavoss/goarmin/pkg/garmin/multilink"
	"github.com/micavoss/goarmin/pkg/garmin/multilink/memlink"
)

// TestNodeRecoversDelistedActivity: Garmin Connect synced the walk first, and the watch dropped
// it from FileAccess. The node recovers it over the older file transfer, the server stores it
// under its legacy name, and the run on the server counts it. Nothing is flagged on the watch's
// directory.
func TestNodeRecoversDelistedActivity(t *testing.T) {
	now := time.Now()
	s := newServer(t)
	w := fakewatch.New(fakewatch.Options{})
	w.AddFile("FIT_TYPE_32", fittest.File(typedef.FileMonitoringB, unit, now.Add(-time.Hour), 30))
	walk := w.AddFile("FIT_TYPE_4", fittest.File(typedef.FileActivity, unit, now.Add(-30*time.Hour), 40))
	w.SetSynced(walk.UID, true)
	w.SetDelisted(walk.UID, true)
	open := func(_ context.Context, _ int) (multilink.Link, io.Closer, error) {
		a, b := memlink.Pipe(memlink.Options{})
		go func() { _ = w.Serve(context.Background(), b) }()
		return a, a, nil
	}
	dataDir := t.TempDir()
	c, err := nodeclient.NewClient(s.srv.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	lr, err := c.Login(ctx, nodeproto.LoginRequest{Email: email, Password: password, Name: "laptop", Hostname: "laptop"})
	if err != nil {
		t.Fatal(err)
	}
	if err := nodeclient.SaveAuth(dataDir, nodeclient.Auth{Server: s.srv.URL, NodeID: lr.NodeID, Token: lr.Token, Account: lr.Account, Name: "laptop"}); err != nil {
		t.Fatal(err)
	}
	if err := syncnode.Save(dataDir, watchAddr, syncnode.WatchRecord{Unit: unit, Product: 4536, Name: "Fake"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.st.EnsureDevice(ctx, store.Device{UnitID: unit, Product: 4536, Name: "Fake", Address: watchAddr}); err != nil {
		t.Fatal(err)
	}
	nctx, stop := context.WithCancel(ctx)
	defer stop()
	go func() {
		_ = nodeclient.Run(nctx, nodeclient.Options{DataDir: dataDir, Adapter: "hci0", Version: "test", Interval: time.Hour,
			Hub: func(o *nodehub.Options) {
				o.Sync = func(ctx context.Context, opt syncnode.Options) (syncnode.Result, error) {
					return syncnode.SyncWith(ctx, opt, watchAddr, open, []int{0})
				}
				o.AdapterState = func(context.Context) (bluez.Adapter, error) {
					return bluez.Adapter{Name: "hci0", Powered: true, PowerState: "on"}, nil
				}
			}})
	}()
	waitFor(t, "the sync's log entry", 20*time.Second, func() bool { return len(s.runs(t)) >= 1 })
	run := s.runs(t)[0]
	if !run.OK || run.Pulled != 1 || run.LegacyPulled != 1 || run.Imported != 2 {
		t.Fatalf("run %+v", run)
	}
	dev, err := s.st.DeviceByUnit(ctx, unit)
	if err != nil {
		t.Fatal(err)
	}
	files, err := s.st.RawFilesOf(ctx, dev.ID)
	if err != nil {
		t.Fatal(err)
	}
	legacyName := regexp.MustCompile(`^legacy-\d+-\d+-\d+\.fit$`)
	recovered := 0
	for _, f := range files {
		if legacyName.MatchString(f.SourceName) {
			recovered++
			if f.FIT == nil || f.FIT.Type != uint8(typedef.FileActivity) || f.Size != int64(len(walk.Data)) {
				t.Fatalf("the recovered file %+v", f)
			}
		}
	}
	if len(files) != 2 || recovered != 1 {
		t.Fatalf("the server has %d files, %d recovered", len(files), recovered)
	}
	if left, _ := filepath.Glob(filepath.Join(dataDir, "watches", "*", "files", "*", "legacy-*.fit")); len(left) != 0 {
		t.Fatalf("still in the spool: %v", left)
	}
	if st := w.Stats(); st.Downloads != 1 || st.SetFileFlags != 0 {
		t.Fatalf("the watch sent %d files, got %d SET_FILE_FLAGs", st.Downloads, st.SetFileFlags)
	}
}
