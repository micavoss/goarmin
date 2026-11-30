// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

//go:build listprobe

// courseprobe answers whether the watch takes a course pushed over FileAccess, the way goarmin
// pushes workouts (Gadgetbridge sends courses over the older GFDI upload instead). It writes one
// short test course with fitwatch.EncodeCourse, pushes it as FIT_TYPE_6, prints the watch's
// answer and its announcement, and saves the file. The course is a small loop at a neutral
// place; delete it on the watch afterwards (Navigation › Courses). The sync node must be
// stopped first: only one goarmin may use the watch.
//
//	go build -tags listprobe -o bin/courseprobe ./hack/courseprobe && bin/courseprobe
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/muktihari/fit/profile/typedef"

	"github.com/micavoss/goarmin/internal/config"
	"github.com/micavoss/goarmin/internal/syncnode"
	"github.com/micavoss/goarmin/pkg/fitwatch"
	"github.com/micavoss/goarmin/pkg/garmin/fileaccess"
)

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

// testLoop is a loop of about 1.2 km around (lat, lon), with a little climb, and one mark.
func testLoop(lat, lon float64) fitwatch.Route {
	var pts []fitwatch.RoutePoint
	for i := 0; i <= 36; i++ {
		a := float64(i) / 36 * 2 * math.Pi
		alt := 1000 + 20*math.Sin(a)
		pts = append(pts, fitwatch.RoutePoint{Lat: lat + 0.0017*math.Sin(a), Lon: lon + 0.0025*math.Cos(a), AltM: &alt})
	}
	return fitwatch.Route{Name: "goarmin test", Sport: typedef.SportHiking, Points: pts,
		Marks: []fitwatch.CoursePoint{{Type: "summit", Name: "Top", Lat: pts[9].Lat, Lon: pts[9].Lon}}}
}

func main() {
	device := flag.String("device", config.String("GOARMIN_DEVICE", ""), "the paired watch (AA:BB:CC:DD:EE:FF); empty: the only one node.json knows")
	adapter := flag.String("adapter", config.String("GOARMIN_ADAPTER", "hci0"), "Bluetooth adapter")
	flag.Parse()
	addr, err := watchAddress(*device, config.DataDir())
	if err != nil {
		fmt.Fprintln(os.Stderr, "courseprobe:", err)
		os.Exit(2)
	}
	now := time.Now()
	data, err := fitwatch.EncodeCourse(testLoop(47.4211, 10.9863), fitwatch.EncodeOptions{Serial: uint32(now.Unix()), Created: now})
	if err != nil {
		fmt.Fprintln(os.Stderr, "courseprobe:", err)
		os.Exit(1)
	}
	home, _ := os.UserHomeDir()
	out := filepath.Join(home, "goarmin-captures", "courseprobe-"+now.Format("20060102-150405")+".fit")
	_ = os.MkdirAll(filepath.Dir(out), 0o700)
	_ = os.WriteFile(out, data, 0o600)
	fmt.Printf("test course: %d bytes, saved as %s\n", len(data), out)

	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	opt := syncnode.IdentifyOptions{DataDir: config.DataDir(), Adapter: *adapter, Address: addr, Logger: logger,
		Step: func(s string) { fmt.Println("step:", s) }}
	_, err = syncnode.WithEngine(ctx, opt, func(ctx context.Context, eng *fileaccess.Engine) error {
		p, err := eng.Push(ctx, "FIT_TYPE_6", data, fileaccess.PushOptions{Announce: true, AnnounceTimeout: 10 * time.Second})
		var pe *fileaccess.PushError
		switch {
		case errors.As(err, &pe):
			fmt.Printf("REFUSED: the watch answered %s\n", pe.Result)
			return nil
		case err != nil:
			return err
		}
		fmt.Printf("PUSHED: host id %s, announced %v, the watch's id %s\n", p.HostUID, p.Announced, p.UID)
		return nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "courseprobe:", err)
		os.Exit(1)
	}
}
