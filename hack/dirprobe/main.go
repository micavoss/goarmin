// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

//go:build listprobe

// dirprobe is a read-only look at the watch's older GFDI file transfer (docs/protocol/03),
// through pkg/garmin/legacy as the sync's legacy pass uses it: it reads the watch's file
// directory (DOWNLOAD_REQUEST for file index 0), prints what the directory holds, and downloads
// the activity of -size bytes (or, with -all, every activity), comparing it with a USB copy.
//
// It sends only DOWNLOAD_REQUEST (and FILTER, if the plain directory request is refused) and
// acknowledges the data chunks. It never sends SET_FILE_FLAG, so nothing is marked as synced
// and nothing on the watch changes. The sync node must be stopped first: only one goarmin may
// use the watch.
//
//	go build -tags listprobe -o bin/dirprobe ./hack/dirprobe && bin/dirprobe -from YYYY-MM-DD -to YYYY-MM-DD
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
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
	"github.com/micavoss/goarmin/pkg/garmin/gfdi"
	"github.com/micavoss/goarmin/pkg/garmin/legacy"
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

func when(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.Format("2006-01-02 15:04:05")
}

// day parses a local date (YYYY-MM-DD).
func day(s string) (time.Time, error) { return time.ParseInLocation("2006-01-02", s, time.Local) }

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
	now := time.Now()
	device := flag.String("device", config.String("GOARMIN_DEVICE", ""), "the paired watch (AA:BB:CC:DD:EE:FF); empty: the only one node.json knows")
	adapter := flag.String("adapter", config.String("GOARMIN_ADAPTER", "hci0"), "Bluetooth adapter")
	from := flag.String("from", now.AddDate(0, 0, -14).Format("2006-01-02"), "count the directory's entries dated from this day (local, YYYY-MM-DD)")
	to := flag.String("to", now.Format("2006-01-02"), "to this day, inclusive")
	size := flag.Uint("size", 0, "download the activity of this many bytes (0: none)")
	all := flag.Bool("all", false, "download every activity in the directory")
	usbCopy := flag.String("usb", "", "USB copy of the activity of -size bytes, to compare with")
	stall := flag.Duration("stall", 25*time.Second, "give a download up after this long without a chunk")
	flag.Parse()

	winFrom, ferr := day(*from)
	end, terr := day(*to)
	if err := errors.Join(ferr, terr); err != nil {
		fmt.Fprintln(os.Stderr, "dirprobe: -from/-to:", err)
		os.Exit(2)
	}
	winTo := end.AddDate(0, 0, 1) // the end of the -to day
	addr, err := watchAddress(*device, config.DataDir())
	if err != nil {
		fmt.Fprintln(os.Stderr, "dirprobe:", err)
		os.Exit(2)
	}

	home, _ := os.UserHomeDir()
	outDir := filepath.Join(home, "goarmin-captures", "dirprobe-"+now.Format("20060102-150405"))
	_ = os.MkdirAll(outDir, 0o700)
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()

	opt := syncnode.IdentifyOptions{DataDir: config.DataDir(), Adapter: *adapter, Address: addr, Logger: logger,
		Step: func(s string) { fmt.Println("step:", s) }}
	id, err := syncnode.WithEngine(ctx, opt, func(ctx context.Context, eng *fileaccess.Engine) error {
		conn := eng.ProbeConn()
		conn.HandleFrame(gfdi.FileAvailable, func(s *gfdi.Session, f gfdi.Frame) {
			fmt.Printf("    watch sent FILE_AVAILABLE: %x\n", f.Payload)
			_ = s.Reply(f, gfdi.StatusACK, nil)
		})
		defer conn.HandleFrame(gfdi.FileAvailable, nil)
		c := legacy.New(conn, legacy.Options{Stall: *stall, Logger: logger})
		defer c.Close()
		fmt.Printf("watch: %s, file types from the handshake: %d\n", conn.Device.DeviceName, len(conn.FileTypes))

		// 1. The directory, as Gadgetbridge asks for it on a host-initiated sync (no FILTER).
		fmt.Println("\n=== 1  DOWNLOAD_REQUEST(0): the file directory, no FILTER first")
		start := time.Now()
		dir, err := c.Download(ctx, legacy.DirectoryIndex)
		if err != nil {
			fmt.Println("    failed:", err)
			// 2. FILTER(0 ALL_FILES), FILTER(3 ONLY_NEW), each followed by the directory again.
			for _, ft := range []byte{0, 3} {
				fmt.Printf("\n=== 2  FILTER(%d) then DOWNLOAD_REQUEST(0)\n", ft)
				fr, ferr := conn.Request(ctx, gfdi.Filter, []byte{ft})
				if ferr != nil {
					fmt.Println("    FILTER failed:", ferr)
					continue
				}
				fmt.Printf("    FILTER(%d): GFDI status %d, data %x\n", ft, fr.Status, fr.Data)
				start = time.Now()
				if dir, err = c.Download(ctx, legacy.DirectoryIndex); err == nil {
					break
				}
				fmt.Println("    failed:", err)
			}
		}
		if err != nil || len(dir) == 0 {
			return fmt.Errorf("no directory over Bluetooth: %v", err)
		}
		_ = os.WriteFile(filepath.Join(outDir, "directory.bin"), dir, 0o600)
		entries, err := legacy.ParseDirectory(dir)
		if err != nil {
			return err
		}
		fmt.Printf("\n=== directory: %d bytes in %s, %d entries (record 0 raw: %s)\n", len(dir),
			time.Since(start).Round(time.Millisecond), len(entries), hex.EncodeToString(dir[:min(16, len(dir))]))

		byType, archived, window := map[string]int{}, map[string]int{}, map[string]int{}
		var acts []legacy.Entry
		for _, e := range entries {
			k := fmt.Sprintf("%d/%d", e.DataType, e.SubType)
			byType[k]++
			if e.Archived() {
				archived[k]++
			}
			if e.FIT(4) {
				acts = append(acts, e)
			}
			if at := e.At(); !at.IsZero() && !at.Before(winFrom) && at.Before(winTo) {
				window[k]++
			}
		}
		keys := make([]string, 0, len(byType))
		for k := range byType {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool { return byType[keys[i]] > byType[keys[j]] })
		var parts []string
		for _, k := range keys {
			parts = append(parts, fmt.Sprintf("%s:%d(arch %d)", k, byType[k], archived[k]))
		}
		fmt.Println("by dataType/subType (128 = FIT):", strings.Join(parts, " "))
		var wp []string
		for k, n := range window {
			wp = append(wp, fmt.Sprintf("%s:%d", k, n))
		}
		sort.Strings(wp)
		fmt.Printf("entries dated %s to %s: %s\n", *from, *to, strings.Join(wp, " "))

		sort.Slice(acts, func(i, j int) bool { return acts[i].Time > acts[j].Time })
		fmt.Printf("\nactivities (128/4): %d, newest first:\n", len(acts))
		var fetch []legacy.Entry
		for i, e := range acts {
			mark := ""
			if *size != 0 && uint(e.Size) == *size {
				mark = "   <== the one of -size bytes"
			}
			if *all || mark != "" {
				fetch = append(fetch, e)
			}
			if i < 6 || mark != "" {
				fmt.Printf("  index %5d  %s  %7d bytes  flags %02x %-18s number %d%s\n", e.Index, when(e.At()), e.Size, e.Flags,
					flagNames(e.Flags), e.Number, mark)
			}
		}
		if *size != 0 && !*all && len(fetch) == 0 {
			fmt.Printf("\nno activity of %d bytes in the Bluetooth directory\n", *size)
		}

		// 3. Download what was asked for, and compare with the USB copy.
		for _, e := range fetch {
			fmt.Printf("\n=== 3  DOWNLOAD_REQUEST(%d): %d bytes over Bluetooth\n", e.Index, e.Size)
			start := time.Now()
			data, err := c.Download(ctx, e.Index)
			if err != nil {
				fmt.Println("    failed:", err)
				continue
			}
			bt := filepath.Join(outDir, fmt.Sprintf("activity-index-%d.fit", e.Index))
			_ = os.WriteFile(bt, data, 0o600)
			sumBT := sha256.Sum256(data)
			fmt.Printf("    Bluetooth copy: %d bytes in %s, sha256 %x\n    saved: %s\n", len(data), time.Since(start).Round(time.Millisecond),
				sumBT[:8], bt)
			if *usbCopy == "" || uint(e.Size) != *size {
				continue
			}
			if usb, uerr := os.ReadFile(*usbCopy); uerr == nil {
				sumUSB := sha256.Sum256(usb)
				fmt.Printf("    USB copy:       %d bytes, sha256 %x\n", len(usb), sumUSB[:8])
				if sumBT == sumUSB {
					fmt.Println("    IDENTICAL: the activity can be fetched over Bluetooth")
				} else {
					fmt.Println("    DIFFERENT bytes")
				}
			} else {
				fmt.Println("    USB copy:", uerr)
			}
		}
		return nil
	})
	fmt.Printf("\nwatch: %s unit %d firmware %s\noutput: %s\n", id.Record.Name, id.Record.Unit, id.Record.Firmware, outDir)
	if err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, "dirprobe:", err)
		os.Exit(1)
	}
}
