// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

//go:build listprobe

// deleteprobe tries DELETE_FILE (5006) to remove an activity from the watch over Bluetooth, after
// FileAccess's DeleteItemRequest came back OPERATION_NOT_SUPPORTED on the Fenix 8 (docs/protocol/08).
// It sends the file index (uint16), or -payload; nobody is known to send the message, and the
// layout is a guess, after DOWNLOAD_REQUEST, which starts with the index. The Fenix 8 ACKs it with
// result 1 and keeps the file (docs/protocol/03 §6, 2026-11-27).
//
// The ERASE flag through SET_FILE_FLAG was tried once as well (it is a permission bit; nothing
// changes). That mode is gone: goarmin never sends SET_FILE_FLAG (internal/guard).
//
// Without -try it only lists the activities of the older file directory. With -try it acts on one
// file only: the activity whose FIT time is -time (indices are reused across syncs, so the time
// names the file) and which is already archived (goarmin flags a file only once the server has
// it). After the request it reads the directory again and says whether the file is still there.
// The sync node must be stopped first: only one goarmin may use the watch.
//
//	go build -tags listprobe -o bin/deleteprobe ./hack/deleteprobe && bin/deleteprobe
//	bin/deleteprobe -try delete-file -time 1132012345
package main

import (
	"context"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/micavoss/goarmin/internal/config"
	"github.com/micavoss/goarmin/internal/syncnode"
	"github.com/micavoss/goarmin/pkg/garmin/fileaccess"
	"github.com/micavoss/goarmin/pkg/garmin/gfdi"
	"github.com/micavoss/goarmin/pkg/garmin/legacy"
	"github.com/micavoss/goarmin/pkg/garmin/watch"
)

func flagNames(f byte) string {
	var p []string
	for _, x := range []struct {
		b byte
		n string
	}{{0x80, "READ"}, {0x40, "WRITE"}, {0x20, "ERASE"}, {0x10, "ARCHIVE"}, {0x08, "APPEND"}, {0x04, "CRYPTO"}, {0x02, "b1"}, {0x01, "b0"}} {
		if f&x.b != 0 {
			p = append(p, x.n)
		}
	}
	return strings.Join(p, "|")
}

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

// directory reads the older file directory and returns its activities (FIT 4), newest first.
// With all it sends FILTER(0 ALL_FILES) first, so archived files are listed too.
func directory(ctx context.Context, conn *watch.Conn, c *legacy.Client, all bool) ([]legacy.Entry, error) {
	if all {
		fr, err := conn.Request(ctx, gfdi.Filter, []byte{0})
		if err != nil {
			return nil, fmt.Errorf("FILTER(0): %w", err)
		}
		fmt.Printf("FILTER(0 ALL_FILES): status %v, data %x\n", fr.Status, fr.Data)
	}
	dir, err := c.Download(ctx, legacy.DirectoryIndex)
	if err != nil {
		return nil, err
	}
	entries, err := legacy.ParseDirectory(dir)
	if err != nil {
		return nil, err
	}
	var acts []legacy.Entry
	for _, e := range entries {
		if e.FIT(4) {
			acts = append(acts, e)
		}
	}
	sort.Slice(acts, func(i, j int) bool { return acts[i].Time > acts[j].Time })
	return acts, nil
}

func byTime(acts []legacy.Entry, t uint32) (legacy.Entry, bool) {
	for _, e := range acts {
		if e.Time == t {
			return e, true
		}
	}
	return legacy.Entry{}, false
}

func main() {
	device := flag.String("device", config.String("GOARMIN_DEVICE", ""), "the paired watch (AA:BB:CC:DD:EE:FF); empty: the only one node.json knows")
	adapter := flag.String("adapter", config.String("GOARMIN_ADAPTER", "hci0"), "Bluetooth adapter")
	try := flag.String("try", "", "delete-file; empty: only list the activities")
	fitTime := flag.Uint("time", 0, "with -try: the FIT time of the one activity to act on (from the list)")
	all := flag.Bool("all", false, "send FILTER(0 ALL_FILES) before reading the directory, to list archived files too")
	raw := flag.String("payload", "", "with -try delete-file: send this payload (hex) instead of the index, to try other layouts")
	stored := flag.Bool("stored", false, "with -try: act on a file that is not archived (only after checking goarmin has it)")
	flag.Parse()
	if *try != "" && *try != "delete-file" {
		fmt.Fprintln(os.Stderr, "deleteprobe: -try is delete-file")
		os.Exit(2)
	}
	if *try != "" && *fitTime == 0 {
		fmt.Fprintln(os.Stderr, "deleteprobe: -try needs -time")
		os.Exit(2)
	}
	addr, err := watchAddress(*device, config.DataDir())
	if err != nil {
		fmt.Fprintln(os.Stderr, "deleteprobe:", err)
		os.Exit(2)
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()

	opt := syncnode.IdentifyOptions{DataDir: config.DataDir(), Adapter: *adapter, Address: addr, Logger: logger,
		Step: func(s string) { fmt.Println("step:", s) }}
	_, err = syncnode.WithEngine(ctx, opt, func(ctx context.Context, eng *fileaccess.Engine) error {
		conn := eng.ProbeConn()
		c := legacy.New(conn, legacy.Options{Stall: 25 * time.Second, Logger: logger})
		defer c.Close()
		acts, err := directory(ctx, conn, c, *all)
		if err != nil {
			return fmt.Errorf("the directory: %w", err)
		}
		fmt.Printf("watch: %s, %d activities in the older directory, newest first:\n", conn.Device.DeviceName, len(acts))
		for _, e := range acts {
			fmt.Printf("  index %5d  time %d (%s)  %8d bytes  flags %#02x %s\n", e.Index, e.Time, e.At().Local().Format("2006-01-02 15:04"),
				e.Size, e.Flags, flagNames(e.Flags))
		}
		if *try == "" {
			return nil
		}

		e, ok := byTime(acts, uint32(*fitTime))
		switch {
		case !ok:
			return fmt.Errorf("no activity with FIT time %d", *fitTime)
		case !e.Archived() && !*stored:
			return fmt.Errorf("index %d is not archived: goarmin has not flagged it, so it may not be stored", e.Index)
		}
		idx := []byte{byte(e.Index), byte(e.Index >> 8)}
		id, payload := gfdi.DeleteFile, idx
		if *raw != "" {
			if payload, err = hex.DecodeString(*raw); err != nil {
				return fmt.Errorf("-payload: %w", err)
			}
		}
		fmt.Printf("\n=== %s: %v for index %d (time %d), payload %x\n", *try, id, e.Index, e.Time, payload)
		resp, err := conn.Request(ctx, id, payload)
		if err != nil {
			fmt.Println("    no answer:", err)
		} else {
			fmt.Printf("    answer: status %v, data %x\n", resp.Status, resp.Data)
		}
		time.Sleep(2 * time.Second)
		after, err := directory(ctx, conn, c, *all)
		if err != nil {
			return fmt.Errorf("the directory afterwards: %w", err)
		}
		if a, still := byTime(after, e.Time); still {
			fmt.Printf("    afterwards: still there (index %d, flags %#02x %s); %d activities\n", a.Index, a.Flags, flagNames(a.Flags), len(after))
		} else {
			fmt.Printf("    afterwards: GONE from the directory; %d activities (was %d)\n", len(after), len(acts))
		}
		return nil
	})
	if err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, "deleteprobe:", err)
		os.Exit(1)
	}
}
