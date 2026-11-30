// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

//go:build listprobe

// usbls is a one-off, read-only look at the watch's data folders over USB (MTP): it lists
// every file in them and copies the ones modified since -since into -out. It never writes to
// the watch. Maps, audio, apps and other bulky folders are skipped.
//
//	go build -tags listprobe -o bin/usbls ./hack/usbls && bin/usbls
package main

import (
	"context"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/micavoss/goarmin/internal/config"
	"github.com/micavoss/goarmin/internal/usbsource"
	"github.com/micavoss/goarmin/pkg/mtp"
)

var dataFolders = map[string]bool{
	"Activity": true, "Monitor": true, "Sleep": true, "HRVStatus": true, "Metrics": true, "SkinTemp": true,
	"SUMMARY": true, "HSA": true, "ComAct": true, "NewFiles": true, "TempFIT": true, "Quarantine": true,
	"Temp": true, "TMP": true, "SlpDisr": true, "Totals": true, "Records": true, "ChngLog": true, "Backup": true,
}

func main() {
	since := flag.String("since", time.Now().AddDate(0, 0, -14).Format("2006-01-02"), "copy files modified on or after this day (local, YYYY-MM-DD)")
	out := flag.String("out", "", "copy into this folder (default ~/goarmin-captures/fenix8-usb-<time>)")
	flag.Parse()
	from, err := time.ParseInLocation("2006-01-02", *since, time.Local)
	if err != nil {
		fmt.Fprintln(os.Stderr, "usbls: -since:", err)
		os.Exit(2)
	}
	if *out == "" {
		home, _ := os.UserHomeDir()
		*out = filepath.Join(home, "goarmin-captures", "fenix8-usb-"+time.Now().Format("20060102-150405"))
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	devs, err := mtp.Devices()
	if err != nil {
		fmt.Fprintln(os.Stderr, "usbls:", err)
		os.Exit(1)
	}
	var d *mtp.Info
	for i := range devs {
		if usbsource.IsGarmin(devs[i]) {
			d = &devs[i]
			break
		}
	}
	if d == nil {
		fmt.Fprintln(os.Stderr, "usbls: no Garmin MTP device on USB")
		os.Exit(1)
	}
	unlock, err := usbsource.Lock(config.DataDir())
	if err != nil {
		fmt.Fprintln(os.Stderr, "usbls:", err)
		os.Exit(1)
	}
	defer unlock()
	s, err := mtp.Open(ctx, *d, 0)
	if err != nil {
		fmt.Fprintln(os.Stderr, "usbls:", err)
		os.Exit(1)
	}
	defer s.Close()
	fmt.Printf("%s %s, version %s\n", s.Info.Manufacturer, s.Info.Model, s.Info.DeviceVersion)

	type rec struct {
		folder string
		e      mtp.Entry
	}
	var all []rec
	err = s.Walk(ctx, "GARMIN", func(e mtp.Entry) error {
		parts := strings.Split(e.Path, "/") // GARMIN/<folder>/...
		if e.Folder {
			if len(parts) == 2 && !dataFolders[parts[1]] {
				return fs.SkipDir
			}
			return nil
		}
		if len(parts) >= 3 {
			all = append(all, rec{folder: parts[1], e: e})
		}
		return nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "usbls: walk:", err)
	}

	// Per folder: total files, files since -since, newest file.
	type agg struct {
		n, recent int
		newest    mtp.Entry
	}
	per := map[string]*agg{}
	days := map[string]map[string]int{}
	for _, r := range all {
		a := per[r.folder]
		if a == nil {
			a = &agg{}
			per[r.folder] = a
		}
		a.n++
		if r.e.Modified.After(a.newest.Modified) {
			a.newest = r.e
		}
		if !r.e.Modified.Before(from) {
			a.recent++
			day := r.e.Modified.In(time.Local).Format("01-02")
			if days[r.folder] == nil {
				days[r.folder] = map[string]int{}
			}
			days[r.folder][day]++
		}
	}
	var names []string
	for k := range per {
		names = append(names, k)
	}
	sort.Strings(names)
	fmt.Printf("\nfolder        files  since %s  newest\n", *since)
	for _, k := range names {
		a := per[k]
		fmt.Printf("%-12s %6d  %6d  %s %s\n", k, a.n, a.recent, a.newest.Modified.In(time.Local).Format("2006-01-02 15:04"), a.newest.Name)
		if dd := days[k]; len(dd) > 0 {
			var ks []string
			for x := range dd {
				ks = append(ks, x)
			}
			sort.Strings(ks)
			var p []string
			for _, x := range ks {
				p = append(p, fmt.Sprintf("%s:%d", x, dd[x]))
			}
			fmt.Printf("             per day: %s\n", strings.Join(p, " "))
		}
	}

	fmt.Printf("\nActivity files modified since %s:\n", *since)
	for _, r := range all {
		if r.folder == "Activity" && !r.e.Modified.Before(from) {
			fmt.Printf("  %s  %8d bytes  %s\n", r.e.Modified.In(time.Local).Format("2006-01-02 15:04:05"), r.e.Size, r.e.Path)
		}
	}

	// Copy what changed since -since (read-only on the watch).
	copied, failed := 0, 0
	for _, r := range all {
		if r.e.Modified.Before(from) {
			continue
		}
		to := filepath.Join(*out, filepath.FromSlash(r.e.Path))
		if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
			failed++
			continue
		}
		f, err := os.OpenFile(to+".part", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
		if err != nil {
			failed++
			continue
		}
		_, gerr := s.Get(ctx, r.e.Handle, f)
		cerr := f.Close()
		if gerr != nil || cerr != nil {
			failed++
			os.Remove(to + ".part")
			fmt.Fprintf(os.Stderr, "usbls: %s: %v %v\n", r.e.Path, gerr, cerr)
			continue
		}
		os.Rename(to+".part", to)
		if !r.e.Modified.IsZero() {
			os.Chtimes(to, r.e.Modified, r.e.Modified)
		}
		copied++
	}
	fmt.Printf("\ncopied %d files since %s into %s (%d failed)\n", copied, *since, *out, failed)
}
