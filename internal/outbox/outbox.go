// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

// Package outbox turns what a watch should get from its owner's workout library into files to
// push at its next sync, and records what became of them. The server builds it (for its own
// hub, or for a sync node over the node API); the sync pushes the files.
package outbox

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/fnv"
	"strconv"
	"strings"
	"time"

	"github.com/micavoss/goarmin/internal/figures"
	"github.com/micavoss/goarmin/internal/store"
	"github.com/micavoss/goarmin/pkg/blobstore"
	"github.com/micavoss/goarmin/pkg/fitwatch"
)

// WorkoutType is the GDXML type name a workout is pushed as.
const WorkoutType = "FIT_TYPE_5"

// CourseType is the GDXML type name a planned route is pushed as (a FIT course).
const CourseType = "FIT_TYPE_6"

// MaxFiles is the most files one sync pushes; the rest follow at the next.
const MaxFiles = 50

// File is one file for the watch.
type File struct {
	// Key names what it is: "<reason>:<library entry key>".
	Key      string
	Type     string
	Data     []byte
	Announce bool
}

// Result is what became of one pushed file.
type Result struct {
	Key    string
	SHA256 string
	UID    string // the watch's id for it ("" if it named none)
	Err    string // why the push failed ("" if it did not)
	// Refused says the watch said no; Unsupported that it takes no pushes of that kind.
	Refused, Unsupported bool
}

// Key is the name of a file sent for a reason (store.SendReason*) and a library entry.
func Key(reason, entryKey string) string { return reason + ":" + entryKey }

// ParseKey splits a file's Key into its reason and library entry.
func ParseKey(k string) (reason, entryKey string, ok bool) {
	return strings.Cut(k, ":")
}

// Build returns the files device should get from user's library at its next sync: a watch's
// original bytes where the version shown is a watch's file, else the version written as a
// workout file (a rename, Garmin Connect's). A version that cannot be written is left out and
// returned in the error, joined.
func Build(ctx context.Context, st *store.Store, blobs *blobstore.Store, user, device int64) ([]File, error) {
	entries, err := st.WatchOutbox(ctx, user, device)
	if err != nil {
		return nil, err
	}
	var out []File
	var errs []error
	for _, e := range entries {
		if len(out) == MaxFiles {
			break
		}
		data, err := FileOf(ctx, st, blobs, e.EntryKey, e.Version)
		if err != nil {
			errs = append(errs, fmt.Errorf("outbox: %s: %w", e.Version.Name, err))
			continue
		}
		out = append(out, File{Key: Key(store.SendReasonLibrary, e.EntryKey), Type: WorkoutType, Data: data, Announce: true})
	}
	routes, last, err := st.WantedRoutes(ctx, user, device)
	if err != nil {
		return out, errors.Join(append(errs, err)...)
	}
	for _, r := range routes {
		if len(out) == MaxFiles {
			break
		}
		data, err := RouteFile(r)
		if err != nil {
			errs = append(errs, fmt.Errorf("outbox: route %q: %w", r.Name, err))
			continue
		}
		// The watch has this course, or refused it: nothing to send until the route changes.
		if x, ok := last[r.ID]; ok && x.Sent && x.SHA256 == SHA256(data) && (x.OK || x.Refused) {
			continue
		}
		out = append(out, File{Key: Key(store.SendReasonRoute, strconv.FormatInt(r.ID, 10)), Type: CourseType, Data: data, Announce: true})
	}
	return out, errors.Join(errs...)
}

// RouteFile is the FIT course a watch gets of route r. The same route version gives the same
// bytes (its serial and time come from the id and the last change), so the watch is not sent the
// same course twice, and an edited route is a new course.
func RouteFile(r store.Route) ([]byte, error) {
	sport, sub, ok := fitwatch.RouteSport(r.Sport)
	if !ok {
		return nil, fmt.Errorf("unknown sport %q", r.Sport)
	}
	h := fnv.New32a()
	fmt.Fprint(h, "route:", r.ID, ":", r.Updated.Unix())
	return fitwatch.EncodeCourse(fitwatch.Route{Name: r.Name, Sport: sport, SubSport: sub, Points: r.Points, Marks: r.Marks},
		fitwatch.EncodeOptions{Serial: h.Sum32() | 1, Created: r.Updated})
}

// SHA256 is the hex sha256 of data, as sends are recorded.
func SHA256(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// FileOf is the file a watch gets of version v of the library entry entryKey: a watch's own
// file as it came, else the version written as Garmin Connect writes a workout, its exercises
// titled from the catalogue.
func FileOf(ctx context.Context, st *store.Store, blobs *blobstore.Store, entryKey string, v store.WorkoutRow) ([]byte, error) {
	if v.Origin == store.OriginWatch && v.RawFileID != 0 {
		f, err := st.RawFile(ctx, v.RawFileID)
		if err != nil {
			return nil, err
		}
		return blobs.ReadFile(f.SHA256)
	}
	// A file of goarmin's own: the same bytes for the same version, so a resend is the same
	// workout to the watch.
	h := fnv.New32a()
	h.Write([]byte(entryKey))
	fmt.Fprint(h, v.ID)
	w := v.Workout
	if cat, err := figures.Load(); err == nil {
		w.Steps = append([]fitwatch.Step(nil), w.Steps...)
		for i, s := range w.Steps {
			if e := s.Exercise; e != nil && e.Title == "" {
				if x, _, ok := cat.Lookup(e.Category, e.Number); ok {
					t := *e
					t.Title = x.Title
					w.Steps[i].Exercise = &t
				}
			}
		}
	}
	return fitwatch.EncodeWorkout(w, fitwatch.EncodeOptions{Serial: h.Sum32() | 1, Created: v.RecordedAt})
}

// Record keeps what became of the files pushed to device for user at at.
func Record(ctx context.Context, st *store.Store, user, device int64, results []Result, at time.Time) error {
	var recs []store.SendRecord
	for _, r := range results {
		reason, entry, ok := ParseKey(r.Key)
		if !ok || (reason != store.SendReasonLibrary && reason != store.SendReasonRoute) || entry == "" {
			continue
		}
		recs = append(recs, store.SendRecord{EntryKey: entry, Reason: reason, SHA256: r.SHA256, UID: r.UID, Err: r.Err,
			Refused: r.Refused, Unsupported: r.Unsupported})
	}
	return st.RecordSends(ctx, user, device, recs, at)
}
