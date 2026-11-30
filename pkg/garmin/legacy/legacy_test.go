// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package legacy

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"math/rand/v2"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/micavoss/goarmin/pkg/clock"
	"github.com/micavoss/goarmin/pkg/fitid/fittest"
	"github.com/micavoss/goarmin/pkg/garmin/gfdi"
)

// chanT is an in-memory Transport end.
type chanT struct{ in, out chan []byte }

func (c chanT) Write(p []byte) error {
	c.out <- append([]byte(nil), p...)
	return nil
}
func (c chanT) Recv() <-chan []byte { return c.in }

func pipeT() (a, b chanT) {
	ab, ba := make(chan []byte, 4096), make(chan []byte, 4096)
	return chanT{in: ba, out: ab}, chanT{in: ab, out: ba}
}

// sessLink is a Link on a bare session, as *watch.Conn is one on a watch connection.
type sessLink struct {
	s  *gfdi.Session
	mu sync.Mutex
	h  map[gfdi.MessageID]func(*gfdi.Session, gfdi.Frame)
}

func (l *sessLink) Request(ctx context.Context, id gfdi.MessageID, payload []byte) (gfdi.ResponseMessage, error) {
	return l.s.Request(ctx, id, payload)
}

func (l *sessLink) HandleFrame(id gfdi.MessageID, h func(*gfdi.Session, gfdi.Frame)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if h == nil {
		delete(l.h, id)
		return
	}
	l.h[id] = h
}

func (l *sessLink) onFrame(s *gfdi.Session, f gfdi.Frame) {
	l.mu.Lock()
	h := l.h[f.ID]
	l.mu.Unlock()
	if h != nil {
		h(s, f)
		return
	}
	_ = s.Reply(f, gfdi.StatusUnsupported, nil)
}

// answer is the host's answer to one chunk.
type answer struct {
	status byte
	next   uint32
}

// peer plays the watch's side of the transfer on its own session (compact frames, as the
// fenix 8 sends them).
type peer struct {
	s     *gfdi.Session
	ctx   context.Context
	files map[uint16][]byte
	chunk int
	wg    sync.WaitGroup // the chunk senders

	mu       sync.Mutex
	got      []gfdi.MessageID // every request from the host
	answers  []answer
	compact  []bool // whether each answer to a chunk came in a compact frame
	sent     int    // chunks sent
	notReady int    // answer NOT_READY this many times
	announce int    // if > 0, the size announced instead of the file's
	stall    bool   // announce the file, never send a chunk
	early    bool   // send the first chunk before answering the request
	// faults by the number of the chunk sent (0 the first); each applies once
	corrupt, skip, again map[int]bool
}

func newPair(t *testing.T, opt Options) (*Client, *peer) {
	t.Helper()
	a, b := pipeT()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	p := &peer{ctx: ctx, files: map[uint16][]byte{}, chunk: 3969,
		corrupt: map[int]bool{}, skip: map[int]bool{}, again: map[int]bool{}}
	p.s = gfdi.NewSession(b, gfdi.SessionOptions{Compact: gfdi.CompactAlways, OnFrame: p.onFrame,
		Trace: func(dir string, f gfdi.Frame) {
			if dir == "rx" && f.ID == gfdi.Response {
				if r, err := gfdi.ParseResponse(f.Payload); err == nil && r.Original == gfdi.FileTransferData {
					p.mu.Lock()
					p.compact = append(p.compact, f.Compact)
					p.mu.Unlock()
				}
			}
		}})
	l := &sessLink{h: map[gfdi.MessageID]func(*gfdi.Session, gfdi.Frame){}}
	l.s = gfdi.NewSession(a, gfdi.SessionOptions{OnFrame: l.onFrame})
	t.Cleanup(func() {
		l.s.Close()
		p.s.Close()
	})
	c := New(l, opt)
	t.Cleanup(c.Close)
	return c, p
}

func (p *peer) onFrame(s *gfdi.Session, f gfdi.Frame) {
	p.mu.Lock()
	p.got = append(p.got, f.ID)
	p.mu.Unlock()
	if f.ID != gfdi.DownloadRequest || len(f.Payload) < 14 {
		_ = s.Reply(f, gfdi.StatusUnsupported, nil)
		return
	}
	index := binary.LittleEndian.Uint16(f.Payload)
	p.mu.Lock()
	data, ok := p.files[index]
	notReady := p.notReady > 0
	if notReady {
		p.notReady--
	}
	size := len(data)
	if p.announce > 0 {
		size = p.announce
	}
	stall, early := p.stall, p.early
	p.mu.Unlock()
	status := func(ds DownloadStatus, n int) []byte {
		d := []byte{byte(ds), 0, 0, 0, 0}
		binary.LittleEndian.PutUint32(d[1:], uint32(n))
		return d
	}
	switch {
	case !ok:
		_ = s.Reply(f, gfdi.StatusACK, status(StatusIndexNotFound, 0))
	case notReady:
		_ = s.Reply(f, gfdi.StatusACK, status(StatusNotReady, 0))
	case stall:
		_ = s.Reply(f, gfdi.StatusACK, status(StatusOK, size))
	case early:
		p.wg.Add(1)
		go p.send(data, func() { _ = s.Reply(f, gfdi.StatusACK, status(StatusOK, size)) })
	default:
		_ = s.Reply(f, gfdi.StatusACK, status(StatusOK, size))
		p.wg.Add(1)
		go p.send(data, nil)
	}
}

// send sends data stop-and-wait, from wherever the host's answer says to go on; afterFirst runs
// once the first chunk was answered.
func (p *peer) send(data []byte, afterFirst func()) {
	defer p.wg.Done()
	off := 0
	for off < len(data) {
		end := min(off+p.chunk, len(data))
		pl := make([]byte, 7, 7+end-off)
		binary.LittleEndian.PutUint16(pl[1:], gfdi.CRC16(0, data[:end]))
		binary.LittleEndian.PutUint32(pl[3:], uint32(off))
		pl = append(pl, data[off:end]...)
		p.mu.Lock()
		n := p.sent
		p.sent++
		corrupt, skip, again := p.corrupt[n], p.skip[n], p.again[n]
		delete(p.corrupt, n)
		delete(p.skip, n)
		delete(p.again, n)
		p.mu.Unlock()
		if corrupt {
			pl[7] ^= 0xFF
		}
		if skip {
			binary.LittleEndian.PutUint32(pl[3:], uint32(off+1))
		}
		a, ok := p.chunkOut(pl)
		if !ok {
			return
		}
		if again && a.status == transferOK {
			if a, ok = p.chunkOut(pl); !ok { // as if the answer had been lost
				return
			}
		}
		if afterFirst != nil {
			afterFirst()
			afterFirst = nil
		}
		if a.status == transferAbort {
			return
		}
		off = int(a.next)
	}
}

func (p *peer) chunkOut(pl []byte) (answer, bool) {
	r, err := p.s.Request(p.ctx, gfdi.FileTransferData, pl)
	if err != nil || r.Status != gfdi.StatusACK || len(r.Data) < 5 {
		return answer{}, false
	}
	a := answer{status: r.Data[0], next: binary.LittleEndian.Uint32(r.Data[1:])}
	p.mu.Lock()
	p.answers = append(p.answers, a)
	p.mu.Unlock()
	return a, true
}

// snapshot is what the peer saw, once its chunk senders are done.
func (p *peer) snapshot() (got []gfdi.MessageID, answers []answer, compact []bool) {
	p.wg.Wait()
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]gfdi.MessageID(nil), p.got...), append([]answer(nil), p.answers...), append([]bool(nil), p.compact...)
}

func random(seed uint64, n int) []byte {
	r := rand.New(rand.NewPCG(seed, seed))
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(r.Uint32())
	}
	return b
}

// record is one 16-byte directory record.
func record(index uint16, dt, st byte, number uint16, flags byte, size, at uint32) []byte {
	r := make([]byte, 16)
	binary.LittleEndian.PutUint16(r[0:], index)
	r[2], r[3], r[7] = dt, st, flags
	binary.LittleEndian.PutUint16(r[4:], number)
	binary.LittleEndian.PutUint32(r[8:], size)
	binary.LittleEndian.PutUint32(r[12:], at)
	return r
}

// fenix8Header is the first record of the fenix 8's directory.
var fenix8Header = []byte{0x00, 0x90, 0x01, 0x00, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}

func TestParseDirectory(t *testing.T) {
	now := time.Now()
	walk := fittest.FITTime(now.Add(-72 * time.Hour))
	mon := fittest.FITTime(now.Add(-time.Hour))
	dir := bytes.Clone(fenix8Header)
	dir = append(dir, record(183, 128, 4, 77, FlagRead|FlagWrite|FlagErase, 116438, walk)...)
	dir = append(dir, record(190, 128, 32, 12, FlagRead|FlagErase, 4096, mon)...)
	dir = append(dir, make([]byte, 16)...) // all zero: dropped
	dir = append(dir, record(191, 128, 35, 3, FlagRead|FlagArchive, 512, mon)...)
	es, err := ParseDirectory(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(es) != 3 {
		t.Fatalf("%d entries: %v", len(es), es)
	}
	w := es[0]
	if w.Index != 183 || !w.FIT(4) || w.Number != 77 || w.Size != 116438 || w.Archived() || w.At().Unix() != now.Add(-72*time.Hour).Unix() {
		t.Fatalf("walk %v at %v", w, w.At())
	}
	if !es[2].Archived() || es[2].FIT(4) {
		t.Fatalf("archived monitoring entry %v", es[2])
	}
	if (Entry{}).At() != (time.Time{}) {
		t.Fatal("an entry without a time has one")
	}
	// A first record that is a real file is kept (watches without the header).
	es, _ = ParseDirectory(record(5, 128, 4, 1, FlagRead, 100, walk))
	if len(es) != 1 || es[0].Index != 5 {
		t.Fatalf("headerless directory %v", es)
	}
	if _, err := ParseDirectory(dir[:20]); err == nil {
		t.Fatal("a directory of 20 bytes parsed")
	}
}

func TestDirectoryAndMultiChunkDownload(t *testing.T) {
	now := time.Now()
	c, p := newPair(t, Options{})
	walk := random(1, 116438)
	dir := bytes.Clone(fenix8Header)
	dir = append(dir, record(183, 128, 4, 77, 0xE0, uint32(len(walk)), fittest.FITTime(now.Add(-time.Hour)))...)
	p.files[DirectoryIndex] = dir
	p.files[183] = walk
	es, err := c.Directory(p.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(es) != 1 || es[0].Index != 183 || es[0].Size != uint32(len(walk)) {
		t.Fatalf("directory %v", es)
	}
	got, err := c.Download(p.ctx, 183)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, walk) {
		t.Fatalf("%d bytes, not the file", len(got))
	}
	ids, answers, compact := p.snapshot()
	// One chunk for the directory, 30 of 3969 bytes for the walk (as the fenix 8 sent it).
	if len(answers) != 31 {
		t.Fatalf("%d chunks answered", len(answers))
	}
	for i, a := range answers {
		if a.status != transferOK || !compact[i] {
			t.Fatalf("answer %d: %+v, compact %v", i, a, compact[i])
		}
	}
	if answers[1].next != 3969 || answers[30].next != uint32(len(walk)) {
		t.Fatalf("next offsets %d … %d", answers[1].next, answers[30].next)
	}
	for _, id := range ids {
		if id != gfdi.DownloadRequest {
			t.Fatalf("the host sent %s", id)
		}
	}
}

// Bad chunks are asked for again; the file arrives whole.
func TestDownloadRecoversFromBadChunks(t *testing.T) {
	c, p := newPair(t, Options{})
	data := random(2, 20000)
	p.files[7] = data
	p.chunk = 1000
	p.corrupt[2] = true // CRC mismatch: resent from the same offset
	p.skip[5] = true    // a wrong offset: the host answers with its own
	p.again[8] = true   // the same chunk twice: answered again, taken once
	got, err := c.Download(p.ctx, 7)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, data) {
		t.Fatal("the file came out different")
	}
	_, answers, _ := p.snapshot()
	var crc, resync int
	for _, a := range answers {
		if a.status == transferCRCMismatch {
			crc++
			if a.next != 2000 {
				t.Fatalf("CRC mismatch answered with offset %d", a.next)
			}
		}
	}
	for i, a := range answers {
		if i > 0 && a.status == transferOK && a.next == answers[i-1].next {
			resync++ // the skipped offset and the repeated chunk
		}
	}
	if crc != 1 || resync != 2 || len(answers) != 23 {
		t.Fatalf("%d answers, %d CRC mismatches, %d repeats", len(answers), crc, resync)
	}
}

// The first chunk may arrive before the RESPONSE that announces the size.
func TestDownloadChunkBeforeStatus(t *testing.T) {
	c, p := newPair(t, Options{})
	data := random(3, 5000)
	p.files[9] = data
	p.chunk = 2000
	p.early = true
	got, err := c.Download(p.ctx, 9)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("%d bytes, %v", len(got), err)
	}
}

func TestDownloadRefusals(t *testing.T) {
	c, p := newPair(t, Options{RetryWait: time.Millisecond})
	p.files[4] = random(4, 300)

	// NOT_READY once: asked again.
	p.notReady = 1
	if got, err := c.Download(p.ctx, 4); err != nil || len(got) != 300 {
		t.Fatalf("after NOT_READY: %d bytes, %v", len(got), err)
	}
	// NOT_READY twice: given up.
	p.notReady = 2
	var se *StatusError
	if _, err := c.Download(p.ctx, 4); !errors.As(err, &se) || se.Status != StatusNotReady {
		t.Fatalf("got %v, want NOT_READY", err)
	}
	if _, err := c.Download(p.ctx, 5); !errors.As(err, &se) || se.Status != StatusIndexNotFound || se.Index != 5 {
		t.Fatalf("got %v, want INDEX_NOT_FOUND", err)
	}
	// More data than announced.
	p.announce = 100
	if _, err := c.Download(p.ctx, 4); !errors.Is(err, ErrOverrun) {
		t.Fatalf("got %v, want ErrOverrun", err)
	}
}

func TestDownloadGivesUpOnBadChunks(t *testing.T) {
	c, p := newPair(t, Options{})
	p.files[3] = random(5, 4000)
	p.chunk = 1000
	for i := range 10 {
		p.corrupt[i] = true
	}
	if _, err := c.Download(p.ctx, 3); !errors.Is(err, ErrBadChunks) {
		t.Fatalf("got %v, want ErrBadChunks", err)
	}
	_, answers, _ := p.snapshot()
	if n := len(answers); n != maxBadRun || answers[n-1].status != transferAbort {
		t.Fatalf("answers %+v", answers)
	}
}

func TestDownloadStalls(t *testing.T) {
	clk := clock.NewFake(time.Now())
	c, p := newPair(t, Options{Clock: clk, Stall: 20 * time.Second})
	p.files[2] = random(6, 1000)
	p.stall = true
	errc := make(chan error, 1)
	go func() {
		_, err := c.Download(p.ctx, 2)
		errc <- err
	}()
	if err := clk.WaitForTimers(p.ctx, 1); err != nil {
		t.Fatal(err)
	}
	clk.Advance(19 * time.Second)
	select {
	case err := <-errc:
		t.Fatalf("gave up early: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	clk.Advance(time.Second)
	select {
	case err := <-errc:
		if !errors.Is(err, ErrStalled) {
			t.Fatalf("got %v, want ErrStalled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the download did not give up")
	}
}

// A chunk while no download runs is answered ABORT; after Close the client is gone.
func TestChunkWithoutDownload(t *testing.T) {
	c, p := newPair(t, Options{})
	pl := make([]byte, 7+4)
	binary.LittleEndian.PutUint32(pl[3:], 40)
	a, ok := p.chunkOut(pl)
	if !ok || a.status != transferAbort || a.next != 40 {
		t.Fatalf("answer %+v, %v", a, ok)
	}
	c.Close()
	r, err := p.s.Request(p.ctx, gfdi.FileTransferData, pl)
	if err != nil || r.Status != gfdi.StatusUnsupported {
		t.Fatalf("after Close: %+v, %v", r, err)
	}
	if _, err := c.Download(p.ctx, 1); !errors.Is(err, ErrClosed) {
		t.Fatalf("download after Close: %v", err)
	}
}

// The package only reads: no SET_FILE_FLAG in its code, none on the wire.
func TestNeverSetsFileFlags(t *testing.T) {
	fset := token.NewFileSet()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, e.Name(), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.SelectorExpr:
				if x.Sel.Name == "SetFileFlag" {
					t.Errorf("%s: uses SetFileFlag", fset.Position(x.Pos()))
				}
			case *ast.BasicLit:
				if x.Value == "5008" {
					t.Errorf("%s: SET_FILE_FLAG's message ID", fset.Position(x.Pos()))
				}
			}
			return true
		})
	}

	c, p := newPair(t, Options{})
	p.files[DirectoryIndex] = append(bytes.Clone(fenix8Header), record(10, 128, 4, 1, 0xE0, 64, 0)...)
	p.files[10] = random(7, 64)
	if _, err := c.Directory(p.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Download(p.ctx, 10); err != nil {
		t.Fatal(err)
	}
	ids, _, _ := p.snapshot()
	for _, id := range ids {
		if id == gfdi.SetFileFlag {
			t.Fatal("the host sent SET_FILE_FLAG")
		}
	}
}
