// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

//go:build listprobe

// listprobe is a one-off, read-only experiment: it connects to the paired watch the way the
// sync node does and sends several FileAccess listings with different cursors and flags,
// then prints what each one returns. It only sends ItemListRequest (and its continuation);
// it never pulls a file and never sets a flag, so nothing on the watch changes.
//
// Build and run (the sync node must be stopped first, only one goarmin may use the watch):
//
//	go build -tags listprobe -o bin/listprobe ./hack/listprobe && bin/listprobe
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/micavoss/goarmin/internal/config"
	"github.com/micavoss/goarmin/internal/syncnode"
	"github.com/micavoss/goarmin/pkg/garmin/fileaccess"
	"github.com/micavoss/goarmin/pkg/garmin/smart"
)

// fitEpoch is 1989-12-31 00:00 UTC in Unix seconds.
const fitEpoch = 631065600

type itemRec struct {
	UID     string  `json:"uid"`
	Type    string  `json:"type"`
	Created string  `json:"created"` // from the uid's high 32 bits (FIT time), local
	Size    uint64  `json:"size"`
	Txn     uint32  `json:"txn"`
	Flags   *uint32 `json:"flags,omitempty"`
	Urgency string  `json:"urgency,omitempty"`
	Format  string  `json:"format,omitempty"`
}

type pageRec struct {
	Page      int       `json:"page"`
	Request   string    `json:"request"`
	Status    string    `json:"status"`
	SessionID *uint32   `json:"session_id,omitempty"`
	NextTxn   *uint32   `json:"next_transaction_id,omitempty"`
	ErrorCode *uint32   `json:"error_code,omitempty"`
	Abandoned *uint32   `json:"abandoned_session_id,omitempty"`
	Items     []itemRec `json:"items"`
	Took      string    `json:"took"`
}

type listingRec struct {
	Name  string    `json:"name"`
	Pages []pageRec `json:"pages"`
	Error string    `json:"error,omitempty"`
}

func describe(r *smart.ItemListRequest) string {
	var p []string
	if r.SessionID != nil {
		p = append(p, fmt.Sprintf("session_id=%d", *r.SessionID))
	}
	if r.TransactionID != nil {
		p = append(p, fmt.Sprintf("transaction_id=%d", *r.TransactionID))
	}
	if r.MaxItemCount != nil {
		p = append(p, fmt.Sprintf("max_item_count=%d", *r.MaxItemCount))
	}
	for _, f := range r.ExcludeAllFlags {
		p = append(p, "exclude_all_flags="+f.String())
	}
	for _, f := range r.GetFlags {
		p = append(p, "get_flags="+f.String())
	}
	for _, d := range r.IncludedDataTypes {
		if d.GDXMLString != nil {
			p = append(p, "included_data_type="+*d.GDXMLString)
		}
	}
	if len(p) == 0 {
		return "{}"
	}
	return "{" + strings.Join(p, " ") + "}"
}

func created(uid string) string {
	if len(uid) < 8 {
		return ""
	}
	var t uint32
	if _, err := fmt.Sscanf(uid[:8], "%08x", &t); err != nil || t == 0 {
		return ""
	}
	return time.Unix(int64(t)+fitEpoch, 0).Format("2006-01-02 15:04")
}

func run(ctx context.Context, eng *fileaccess.Engine, name string, req smart.FileAccess) listingRec {
	rec := listingRec{Name: name}
	for page := 0; page < 500; page++ {
		start := time.Now()
		desc := describe(req.ItemListRequest)
		resp, err := eng.ProbeCall(ctx, req)
		if err != nil {
			rec.Error = fmt.Sprintf("page %d: %v", page, err)
			return rec
		}
		lr := resp.ItemListResponse
		if lr == nil {
			rec.Error = fmt.Sprintf("page %d: answer is %s, not ItemListResponse", page, resp.Kind())
			return rec
		}
		pr := pageRec{Page: page, Request: desc, SessionID: lr.SessionID, NextTxn: lr.NextTransactionID,
			ErrorCode: lr.ErrorCode, Abandoned: lr.AbandonedSessionID, Took: time.Since(start).Round(time.Millisecond).String()}
		if lr.Status != nil {
			pr.Status = fmt.Sprint(*lr.Status)
		}
		for _, ref := range lr.Items {
			it, ok := eng.ProbeItem(ref)
			if !ok {
				pr.Items = append(pr.Items, itemRec{UID: "(no uid)"})
				continue
			}
			ir := itemRec{UID: it.UID.String(), Type: it.TypeName, Size: it.Size, Txn: it.TransactionID, Flags: ref.RequestedFlags}
			ir.Created = created(ir.UID)
			if ref.Urgency != nil {
				ir.Urgency = fmt.Sprint(*ref.Urgency)
			}
			if ref.DataType != nil && ref.DataType.Format != nil {
				ir.Format = fmt.Sprint(*ref.DataType.Format)
			}
			pr.Items = append(pr.Items, ir)
		}
		rec.Pages = append(rec.Pages, pr)
		if lr.Status != nil && *lr.Status != smart.ItemListSuccess {
			return rec
		}
		if lr.SessionID == nil {
			return rec
		}
		req = fileaccess.ContinueListRequest(*lr.SessionID)
	}
	rec.Error = "stopped after 500 pages"
	return rec
}

func summarize(l listingRec, gapFrom, gapTo uint32, since string) {
	var items []itemRec
	for _, p := range l.Pages {
		items = append(items, p.Items...)
	}
	fmt.Printf("\n=== %s\n", l.Name)
	for _, p := range l.Pages {
		next := "-"
		if p.NextTxn != nil {
			next = fmt.Sprint(*p.NextTxn)
		}
		sess := "-"
		if p.SessionID != nil {
			sess = fmt.Sprint(*p.SessionID)
		}
		fmt.Printf("  page %d  %-72s status=%s items=%d session=%s next_txn=%s (%s)\n",
			p.Page, p.Request, p.Status, len(p.Items), sess, next, p.Took)
	}
	if l.Error != "" {
		fmt.Printf("  ERROR: %s\n", l.Error)
	}
	if len(items) == 0 {
		fmt.Println("  no items")
		return
	}
	byType := map[string]int{}
	var minT, maxT uint32 = ^uint32(0), 0
	inGap, flagged := 0, 0
	var acts []itemRec
	days := map[string]int{}
	for _, it := range items {
		byType[strings.TrimPrefix(it.Type, "FIT_TYPE_")]++
		minT, maxT = min(minT, it.Txn), max(maxT, it.Txn)
		if it.Txn >= gapFrom && it.Txn <= gapTo {
			inGap++
		}
		if it.Flags != nil && *it.Flags != 0 {
			flagged++
		}
		if it.Type == "FIT_TYPE_4" {
			acts = append(acts, it)
		}
		if len(it.Created) >= 10 {
			days[it.Created[:10]]++
		}
	}
	keys := make([]string, 0, len(byType))
	for k := range byType {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return byType[keys[i]] > byType[keys[j]] })
	var parts []string
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s:%d", k, byType[k]))
	}
	fmt.Printf("  total %d items, txn %d..%d, %d in the gap %d..%d, %d with a flag set\n",
		len(items), minT, maxT, inGap, gapFrom, gapTo, flagged)
	fmt.Printf("  by FIT type: %s\n", strings.Join(parts, " "))
	var dk []string
	for d := range days {
		dk = append(dk, d)
	}
	sort.Strings(dk)
	var dp []string
	for _, d := range dk {
		if d >= since {
			dp = append(dp, fmt.Sprintf("%s:%d", d[5:], days[d]))
		}
	}
	fmt.Printf("  files per day since %s: %s\n", since, strings.Join(dp, " "))
	sort.Slice(acts, func(i, j int) bool { return acts[i].Created > acts[j].Created })
	fmt.Printf("  activities (FIT 4): %d", len(acts))
	if len(acts) > 0 {
		fl := "-"
		if acts[0].Flags != nil {
			fl = fmt.Sprint(*acts[0].Flags)
		}
		fmt.Printf(", newest %s txn %d size %d flags %s", acts[0].Created, acts[0].Txn, acts[0].Size, fl)
	}
	fmt.Println()
}

// watchAddress is -device, $GOARMIN_DEVICE, or the only watch node.json knows.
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

func main() {
	adapter := flag.String("adapter", config.String("GOARMIN_ADAPTER", "hci0"), "Bluetooth adapter")
	device := flag.String("device", config.String("GOARMIN_DEVICE", ""), "the paired watch (AA:BB:CC:DD:EE:FF); empty: the only one node.json knows")
	since := flag.String("since", time.Now().AddDate(0, 0, -14).Format("2006-01-02"), "count files per day from this day (YYYY-MM-DD)")
	from := flag.Uint("from", 39914, "an explicit cursor from before the gap")
	gapFrom := flag.Uint("gap-from", 39915, "first transaction number of the gap")
	gapTo := flag.Uint("gap-to", 40525, "last transaction number of the gap")
	out := flag.String("out", "", "JSON dump of every page (default ~/goarmin-captures/listprobe-<time>.json)")
	flag.Parse()
	addr, err := watchAddress(*device, config.DataDir())
	if err != nil {
		fmt.Fprintln(os.Stderr, "listprobe:", err)
		os.Exit(2)
	}

	if *out == "" {
		home, _ := os.UserHomeDir()
		*out = filepath.Join(home, "goarmin-captures", "listprobe-"+time.Now().Format("20060102-150405")+".json")
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	u32 := func(v uint) *uint32 { x := uint32(v); return &x }
	specs := []struct {
		name string
		req  smart.FileAccess
	}{
		{"A  not-yet-synced, no cursor (what a first or -full-listing sync sends)", fileaccess.ListRequest(nil)},
		{"B  everything incl. synced, no cursor (what include_synced sends)", fileaccess.ListAllRequest(nil)},
		{"C  everything incl. synced, cursor 0", fileaccess.ListAllRequest(u32(0))},
		{fmt.Sprintf("D  everything incl. synced, cursor %d (before the gap)", *from), fileaccess.ListAllRequest(u32(*from))},
		{fmt.Sprintf("E  not-yet-synced, cursor %d (before the gap)", *from), fileaccess.ListRequest(u32(*from))},
		{"F  by type FIT_TYPE_4 (activities)", fileaccess.InventoryRequest([]string{"FIT_TYPE_4"})},
		{"G  by type FIT_TYPE_32 (monitoring)", fileaccess.InventoryRequest([]string{"FIT_TYPE_32"})},
	}

	var all []listingRec
	opt := syncnode.IdentifyOptions{DataDir: config.DataDir(), Adapter: *adapter, Address: addr, Logger: logger,
		Step: func(s string) { fmt.Println("step:", s) }}
	id, err := syncnode.WithEngine(ctx, opt, func(ctx context.Context, eng *fileaccess.Engine) error {
		for _, s := range specs {
			l := run(ctx, eng, s.name, s.req)
			all = append(all, l)
			summarize(l, uint32(*gapFrom), uint32(*gapTo), *since)
		}
		return nil
	})
	fmt.Printf("\nwatch: %s unit %d firmware %s\n", id.Record.Name, id.Record.Unit, id.Record.Firmware)
	if err := os.MkdirAll(filepath.Dir(*out), 0o700); err == nil {
		if b, jerr := json.MarshalIndent(all, "", " "); jerr == nil {
			if werr := os.WriteFile(*out, b, 0o600); werr == nil {
				fmt.Println("full dump:", *out)
			}
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "listprobe:", err)
		os.Exit(1)
	}
}
