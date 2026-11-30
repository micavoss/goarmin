// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package fileaccess

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/micavoss/goarmin/pkg/garmin/smart"
)

// DirStore is a durable Store in a directory, for one watch:
//
//	<dir>/state.json                      cursor, pending items, finished items, legacy files
//	<dir>/files/<type name>/<uid>.<ext>   the pulled files (.fit for FIT data, .bin otherwise)
//	<dir>/files/<type name>/legacy-….fit  files taken over the legacy transfer (LegacyItem)
//
// Every write goes to a temporary file that is synced and renamed into place, then the directory
// is synced. A file is on disk before the state says it was pulled, and the state is replaced
// in one rename, so a crash leaves either the old state or the new one.
type DirStore struct {
	dir string
	now func() time.Time

	mu sync.Mutex
	st dirState
}

type dirState struct {
	Version int                  `json:"version"`
	Cursor  *uint32              `json:"cursor,omitempty"`
	Pending []dirPending         `json:"pending"`
	Done    map[string]dirRecord `json:"done"`
	// Legacy holds the files taken over the legacy transfer, by LegacyItem.Key. They have no
	// uid, so they stay out of Pending and Done.
	Legacy map[string]legacyRecord `json:"legacy,omitempty"`
}

type legacyRecord struct {
	Index    uint16 `json:"index"`
	DataType uint8  `json:"type"`
	SubType  uint8  `json:"sub"`
	Number   uint16 `json:"number"`
	Time     uint32 `json:"time"`
	Size     uint32 `json:"size"`
	Path     string `json:"path"`
	At       int64  `json:"at"` // Unix seconds
}

type dirItem struct {
	UID           string `json:"uid"`
	TypeName      string `json:"type"`
	Format        uint32 `json:"format"`
	Size          uint64 `json:"size"`
	TransactionID uint32 `json:"txn"`
	Urgency       uint32 `json:"urgency"`
}

type dirPending struct {
	dirItem
	Pulled bool   `json:"pulled,omitempty"`
	Path   string `json:"path,omitempty"`
}

type dirRecord struct {
	dirItem
	Outcome string `json:"outcome"`
	Path    string `json:"path,omitempty"`
	At      int64  `json:"at"` // Unix seconds
}

// StoredFile is a file in a DirStore.
type StoredFile struct {
	Item
	Path    string    // absolute
	Outcome Outcome   // 0 while it is still pending (not yet archived)
	At      time.Time // when it was finished (zero while pending)
}

// ReadDirFiles lists the files a store in dir has recorded, from its state.json, without
// opening the store for writing (a sync may be running). A dir without a store has none.
func ReadDirFiles(dir string) ([]StoredFile, error) {
	b, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	s := &DirStore{dir: dir}
	if err := json.Unmarshal(b, &s.st); err != nil {
		return nil, fmt.Errorf("fileaccess: %s: %w", filepath.Join(dir, "state.json"), err)
	}
	return s.Files()
}

// OpenDirStore opens or creates the store in dir.
func OpenDirStore(dir string) (*DirStore, error) {
	if err := os.MkdirAll(filepath.Join(dir, "files"), 0o700); err != nil {
		return nil, err
	}
	s := &DirStore{dir: dir, now: time.Now, st: dirState{Version: 1, Done: map[string]dirRecord{}}}
	b, err := os.ReadFile(filepath.Join(dir, "state.json"))
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		if err := json.Unmarshal(b, &s.st); err != nil {
			return nil, fmt.Errorf("fileaccess: %s: %w", filepath.Join(dir, "state.json"), err)
		}
		if s.st.Done == nil {
			s.st.Done = map[string]dirRecord{}
		}
	}
	return s, nil
}

// Dir returns the store's directory.
func (s *DirStore) Dir() string { return s.dir }

func toDir(it Item) dirItem {
	return dirItem{UID: it.UID.String(), TypeName: it.TypeName, Format: uint32(it.Format), Size: it.Size,
		TransactionID: it.TransactionID, Urgency: uint32(it.Urgency)}
}

func (d dirItem) item() (Item, error) {
	uid, err := ParseUID(d.UID)
	if err != nil {
		return Item{}, err
	}
	return Item{UID: uid, TypeName: d.TypeName, Format: smart.DataFormat(d.Format), Size: d.Size,
		TransactionID: d.TransactionID, Urgency: smart.Urgency(d.Urgency)}, nil
}

// ParseUID reads smart.UUID.String()'s form, "<msb hex>-<lsb hex>", as the spool's file
// names and the sync output show it.
func ParseUID(s string) (smart.UUID, error) {
	a, b, ok := strings.Cut(s, "-")
	if !ok {
		return smart.UUID{}, fmt.Errorf("fileaccess: bad uid %q", s)
	}
	msb, err1 := strconv.ParseUint(a, 16, 64)
	lsb, err2 := strconv.ParseUint(b, 16, 64)
	if err1 != nil || err2 != nil {
		return smart.UUID{}, fmt.Errorf("fileaccess: bad uid %q", s)
	}
	return smart.UUID{MSB: msb, LSB: lsb}, nil
}

// Cursor implements Store.
func (s *DirStore) Cursor(context.Context) (uint32, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.st.Cursor == nil {
		return 0, false, nil
	}
	return *s.st.Cursor, true, nil
}

// SaveListing implements Store.
func (s *DirStore) SaveListing(_ context.Context, items []Item, next *uint32) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.cloneLocked()
	added := 0
	for _, it := range items {
		uid := it.UID.String()
		if _, done := st.Done[uid]; done {
			continue
		}
		if slices.ContainsFunc(st.Pending, func(p dirPending) bool { return p.UID == uid }) {
			continue
		}
		st.Pending = append(st.Pending, dirPending{dirItem: toDir(it)})
		added++
	}
	if next != nil {
		n := *next
		st.Cursor = &n
	}
	if added == 0 && next == nil {
		return 0, nil
	}
	return added, s.commitLocked(st)
}

// Pending implements Store.
func (s *DirStore) Pending(context.Context) ([]PendingItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]PendingItem, 0, len(s.st.Pending))
	for _, p := range s.st.Pending {
		it, err := p.item()
		if err != nil {
			return nil, err
		}
		out = append(out, PendingItem{Item: it, Pulled: p.Pulled})
	}
	return out, nil
}

// Persist implements Store: the file first, synced, then the state.
func (s *DirStore) Persist(_ context.Context, it Item, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	uid := it.UID.String()
	i := slices.IndexFunc(s.st.Pending, func(p dirPending) bool { return p.UID == uid })
	if i < 0 {
		return errors.New("fileaccess: persisting an item that is not pending")
	}
	ext := ".bin"
	if len(data) >= 12 && string(data[8:12]) == ".FIT" {
		ext = ".fit"
	}
	typ := it.TypeName
	if typ == "" || strings.ContainsAny(typ, `/\`) || strings.HasPrefix(typ, ".") {
		typ = "unknown"
	}
	rel := filepath.Join("files", typ, uid+ext)
	if err := writeAtomic(filepath.Join(s.dir, rel), data); err != nil {
		return err
	}
	st := s.cloneLocked()
	st.Pending[i].Pulled, st.Pending[i].Path = true, rel
	return s.commitLocked(st)
}

// Finish implements Store.
func (s *DirStore) Finish(_ context.Context, uid smart.UUID, o Outcome) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := uid.String()
	st := s.cloneLocked()
	rec := dirRecord{dirItem: dirItem{UID: key}, Outcome: o.String(), At: s.now().Unix()}
	if i := slices.IndexFunc(st.Pending, func(p dirPending) bool { return p.UID == key }); i >= 0 {
		rec.dirItem, rec.Path = st.Pending[i].dirItem, st.Pending[i].Path
		st.Pending = slices.Delete(st.Pending, i, i+1)
	} else if old, ok := st.Done[key]; ok {
		// A finished item finishing again (deleted after it was kept): keep what is known.
		rec.dirItem, rec.Path = old.dirItem, old.Path
	}
	st.Done[key] = rec
	return s.commitLocked(st)
}

// Holds reports whether the store has a record of an item, pending or finished, for which
// match is true.
func (s *DirStore) Holds(match func(Item) bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.st.Pending {
		if it, err := p.item(); err == nil && match(it) {
			return true
		}
	}
	for _, r := range s.st.Done {
		if it, err := r.item(); err == nil && match(it) {
			return true
		}
	}
	return false
}

// LegacyItem is a file taken over the watch's older GFDI file transfer (pkg/garmin/legacy)
// rather than over FileAccess. It has no uid.
type LegacyItem struct {
	// Index is where the watch's directory had the file. The watch reuses indices, so it is
	// not part of the Key.
	Index             uint16
	DataType, SubType uint8
	Number            uint16
	Time              uint32 // seconds since the FIT epoch (0: no date)
	Size              uint32
}

// Key identifies the file across syncs: what it is, not where the directory had it.
func (it LegacyItem) Key() string {
	return fmt.Sprintf("%d/%d/%d/%d/%d", it.DataType, it.SubType, it.Number, it.Time, it.Size)
}

// Name is the file's name in the spool and on the server. It never has a uid's form, so the
// server does not take it for a FileAccess item.
func (it LegacyItem) Name() string {
	return fmt.Sprintf("legacy-%d-%d-%d.fit", it.Number, it.Time, it.Size)
}

// HasLegacy reports whether the store took this file before.
func (s *DirStore) HasLegacy(it LegacyItem) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.st.Legacy[it.Key()]
	return ok
}

// PersistLegacy stores a FIT file taken over the legacy transfer and records it, in one commit:
// the file first, synced, then the state. The stored file it returns has no uid.
func (s *DirStore) PersistLegacy(_ context.Context, it LegacyItem, data []byte) (StoredFile, error) {
	if it.DataType != 128 {
		return StoredFile{}, fmt.Errorf("fileaccess: legacy data type %d is not FIT", it.DataType)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	typ := "FIT_TYPE_" + strconv.Itoa(int(it.SubType))
	rel := filepath.Join("files", typ, it.Name())
	if err := writeAtomic(filepath.Join(s.dir, rel), data); err != nil {
		return StoredFile{}, err
	}
	st := s.cloneLocked()
	if st.Legacy == nil {
		st.Legacy = map[string]legacyRecord{}
	}
	at := s.now()
	st.Legacy[it.Key()] = legacyRecord{Index: it.Index, DataType: it.DataType, SubType: it.SubType, Number: it.Number,
		Time: it.Time, Size: it.Size, Path: rel, At: at.Unix()}
	if err := s.commitLocked(st); err != nil {
		return StoredFile{}, err
	}
	return StoredFile{Item: Item{TypeName: typ, Size: uint64(len(data))},
		Path: filepath.Join(s.dir, rel), At: time.Unix(at.Unix(), 0)}, nil
}

// Stored reports whether the store holds a file of uid on disk (pending or finished).
func (s *DirStore) Stored(uid smart.UUID) bool {
	s.mu.Lock()
	key := uid.String()
	path := ""
	if i := slices.IndexFunc(s.st.Pending, func(p dirPending) bool { return p.UID == key }); i >= 0 {
		path = s.st.Pending[i].Path
	} else if r, ok := s.st.Done[key]; ok {
		path = r.Path
	}
	s.mu.Unlock()
	if path == "" {
		return false
	}
	fi, err := os.Stat(filepath.Join(s.dir, path))
	return err == nil && fi.Mode().IsRegular() && fi.Size() > 0
}

// File returns the stored file of uid, pending or finished, as Files lists it; ok is false
// when the store has no record of a file for it. The file may be gone from disk since (a spool
// removes a file once the server has it): check before reading it.
func (s *DirStore) File(uid smart.UUID) (StoredFile, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := uid.String()
	var d dirItem
	path := ""
	var o Outcome
	var at int64
	if i := slices.IndexFunc(s.st.Pending, func(p dirPending) bool { return p.UID == key }); i >= 0 {
		d, path = s.st.Pending[i].dirItem, s.st.Pending[i].Path
	} else if r, ok := s.st.Done[key]; ok {
		d, path, at = r.dirItem, r.Path, r.At
		o = map[string]Outcome{"archived": Archived, "kept": Kept, "gone": Gone, "deleted": Deleted}[r.Outcome]
	}
	if path == "" {
		return StoredFile{}, false
	}
	it, err := d.item()
	if err != nil {
		return StoredFile{}, false
	}
	f := StoredFile{Item: it, Path: filepath.Join(s.dir, path), Outcome: o}
	if at != 0 {
		f.At = time.Unix(at, 0)
	}
	return f, true
}

// Files lists every stored file, finished or still waiting to be archived.
func (s *DirStore) Files() ([]StoredFile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []StoredFile
	add := func(d dirItem, path string, o Outcome, at int64) error {
		if path == "" {
			return nil
		}
		it, err := d.item()
		if err != nil {
			return err
		}
		f := StoredFile{Item: it, Path: filepath.Join(s.dir, path), Outcome: o}
		if at != 0 {
			f.At = time.Unix(at, 0)
		}
		out = append(out, f)
		return nil
	}
	for _, p := range s.st.Pending {
		if err := add(p.dirItem, p.Path, 0, 0); err != nil {
			return nil, err
		}
	}
	for _, r := range s.st.Done {
		o := map[string]Outcome{"archived": Archived, "kept": Kept, "gone": Gone, "deleted": Deleted}[r.Outcome]
		if err := add(r.dirItem, r.Path, o, r.At); err != nil {
			return nil, err
		}
	}
	slices.SortFunc(out, func(a, b StoredFile) int { return strings.Compare(a.Path, b.Path) })
	return out, nil
}

func (s *DirStore) cloneLocked() dirState {
	st := s.st
	st.Pending = slices.Clone(s.st.Pending)
	st.Done = make(map[string]dirRecord, len(s.st.Done)+1)
	for k, v := range s.st.Done {
		st.Done[k] = v
	}
	if s.st.Legacy != nil {
		st.Legacy = make(map[string]legacyRecord, len(s.st.Legacy)+1)
		for k, v := range s.st.Legacy {
			st.Legacy[k] = v
		}
	}
	return st
}

// commitLocked writes st and makes it current only once it is on disk.
func (s *DirStore) commitLocked(st dirState) error {
	b, err := json.MarshalIndent(st, "", " ")
	if err != nil {
		return err
	}
	if err := writeAtomic(filepath.Join(s.dir, "state.json"), b); err != nil {
		return err
	}
	s.st = st
	return nil
}

// writeAtomic writes data to path through a synced temporary file and a rename, then syncs the
// directory so the rename itself is durable.
func writeAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp) // a no-op after the rename
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
