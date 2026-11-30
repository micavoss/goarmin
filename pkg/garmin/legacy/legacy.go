// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

// Package legacy downloads files over the older GFDI file transfer (docs/protocol/03): the
// watch's file directory (DOWNLOAD_REQUEST for file index 0) and single files from it, which
// the watch sends as FILE_TRANSFER_DATA chunks the host acknowledges one at a time.
//
// The fenix 8 keeps an activity in this directory after another app (Garmin Connect) synced it
// and the watch dropped it from its FileAccess listing (docs/protocol/05). goarmin reads it
// from here. The package only reads: it never sends SET_FILE_FLAG, so nothing on the watch
// changes and the other app is not disturbed.
package legacy

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/micavoss/goarmin/pkg/clock"
	"github.com/micavoss/goarmin/pkg/garmin/gfdi"
)

// Link is what a transfer needs from a watch connection: a request on its GFDI session and a
// handler for frames the watch sends. *watch.Conn is one.
type Link interface {
	Request(ctx context.Context, id gfdi.MessageID, payload []byte) (gfdi.ResponseMessage, error)
	// HandleFrame routes the watch's frames with this ID to h (nil removes it); h runs on the
	// session's dispatch goroutine and replies itself.
	HandleFrame(id gfdi.MessageID, h func(*gfdi.Session, gfdi.Frame))
}

// DirectoryIndex is the file index of the watch's file directory.
const DirectoryIndex = 0

// DataTypeFIT is the data type of FIT files in the directory; their sub type is the FIT file
// type (4 an activity, 32 monitoring, …).
const DataTypeFIT = 128

// File flags of a directory entry (docs/protocol/03 §4.3).
const (
	FlagRead    = 0x80
	FlagWrite   = 0x40
	FlagErase   = 0x20
	FlagArchive = 0x10 // set by SET_FILE_FLAG once a host synced the file this way
)

// fitEpoch is the FIT epoch (1989-12-31 00:00 UTC) in Unix seconds.
const fitEpoch = 631065600

// Entry is one record of the directory (16 bytes, docs/protocol/03 §4.2).
type Entry struct {
	// Index is the file's handle for DOWNLOAD_REQUEST. The watch reuses indices: it does not
	// identify a file across syncs.
	Index    uint16
	DataType uint8
	SubType  uint8
	Number   uint16
	Specific uint8
	Flags    uint8
	Size     uint32
	// Time is in seconds since the FIT epoch (0: no date).
	Time uint32
}

// At is the entry's time (zero without one).
func (e Entry) At() time.Time {
	if e.Time == 0 {
		return time.Time{}
	}
	return time.Unix(int64(e.Time)+fitEpoch, 0)
}

// Archived reports the ARCHIVE flag: a host marked the file as synced over this transfer.
func (e Entry) Archived() bool { return e.Flags&FlagArchive != 0 }

// FIT reports whether the entry is a FIT file of this FIT file type.
func (e Entry) FIT(fileType uint8) bool { return e.DataType == DataTypeFIT && e.SubType == fileType }

func (e Entry) String() string {
	return fmt.Sprintf("index %d type %d/%d number %d flags %02x size %d time %d", e.Index, e.DataType, e.SubType, e.Number,
		e.Flags, e.Size, e.Time)
}

// ParseDirectory reads the directory's 16-byte records. It drops the header record the fenix
// 8 sends first ("00 90 01 00" and twelve zero bytes: no FIT data, no size, no date) and
// records that are all zero.
func ParseDirectory(b []byte) ([]Entry, error) {
	if len(b)%16 != 0 {
		return nil, fmt.Errorf("legacy: a %d-byte directory is not made of 16-byte records", len(b))
	}
	var out []Entry
	for i := 0; i+16 <= len(b); i += 16 {
		r := b[i : i+16]
		e := Entry{Index: binary.LittleEndian.Uint16(r[0:]), DataType: r[2], SubType: r[3],
			Number: binary.LittleEndian.Uint16(r[4:]), Specific: r[6], Flags: r[7],
			Size: binary.LittleEndian.Uint32(r[8:]), Time: binary.LittleEndian.Uint32(r[12:])}
		if e == (Entry{}) {
			continue
		}
		if i == 0 && e.DataType != DataTypeFIT && e.Size == 0 && e.Time == 0 {
			continue // the header (docs/protocol/03 §4.4)
		}
		out = append(out, e)
	}
	return out, nil
}

// DownloadStatus is the watch's answer to a DOWNLOAD_REQUEST (docs/protocol/03 §3.2).
type DownloadStatus uint8

// Download statuses.
const (
	StatusOK               DownloadStatus = 0
	StatusIndexNotFound    DownloadStatus = 1
	StatusNotReadable      DownloadStatus = 2
	StatusNotReady         DownloadStatus = 3
	StatusInvalidRequest   DownloadStatus = 4
	StatusCRCMismatch      DownloadStatus = 5
	StatusRangeExceedsFile DownloadStatus = 6
)

func (s DownloadStatus) String() string {
	switch s {
	case StatusOK:
		return "OK"
	case StatusIndexNotFound:
		return "INDEX_NOT_FOUND"
	case StatusNotReadable:
		return "NOT_READABLE"
	case StatusNotReady:
		return "NOT_READY"
	case StatusInvalidRequest:
		return "INVALID_REQUEST"
	case StatusCRCMismatch:
		return "CRC_MISMATCH"
	case StatusRangeExceedsFile:
		return "RANGE_EXCEEDS_FILE"
	}
	return fmt.Sprintf("DOWNLOAD_STATUS_%d", uint8(s))
}

// StatusError is a download the watch refused.
type StatusError struct {
	Index  uint16
	Status DownloadStatus
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("legacy: the watch refused file %d: %s", e.Index, e.Status)
}

// Errors of a download that started.
var (
	ErrStalled    = errors.New("legacy: the download stalled")
	ErrBadChunks  = errors.New("legacy: the watch sent bad chunks")
	ErrOverrun    = errors.New("legacy: the watch sent more than it announced")
	ErrTooLarge   = errors.New("legacy: the file is larger than allowed")
	ErrClosed     = errors.New("legacy: the client is closed")
	errNoDownload = errors.New("legacy: the download ended")
)

// Transfer statuses of the host's answer to a chunk (docs/protocol/03 §5.3).
const (
	transferOK          = 0
	transferAbort       = 2
	transferCRCMismatch = 3
)

// maxBadRun is how many bad chunks in a row end a download (proto-lab's limit).
const maxBadRun = 3

// Options configures a Client.
type Options struct {
	// Stall ends a download when no good chunk arrived for this long (20 s). An Edge 520 Plus
	// resends an unacknowledged chunk after about 5 s.
	Stall time.Duration
	// RetryWait is the pause before the one retry of a file the watch is NOT_READY for (1 s, as
	// Garmin Connect does).
	RetryWait time.Duration
	// MaxSize refuses files the watch announces larger than this (64 MiB).
	MaxSize uint32
	// Clock drives the stall timer and the retry pause (the real clock by default).
	Clock  clock.Clock
	Logger *slog.Logger
}

// Client downloads files over one link, one at a time. New installs its FILE_TRANSFER_DATA
// handler; Close removes it.
type Client struct {
	link Link
	opt  Options
	log  *slog.Logger

	dl sync.Mutex // one download at a time

	mu     sync.Mutex
	rx     *receiver // the download running, nil between downloads
	closed bool
}

// receiver collects the chunks of one download.
type receiver struct {
	index  uint16
	want   uint32 // the size the watch announced, once known
	known  bool
	buf    []byte
	crc    uint16 // running CRC of buf
	prev   uint32 // offset of the last chunk taken
	chunks int
	bad    int // bad chunks in all
	badRun int // bad chunks in a row
	last   time.Time
	done   chan struct{}
	ended  bool
	err    error
}

// New starts a client on link.
func New(link Link, opt Options) *Client {
	if opt.Stall <= 0 {
		opt.Stall = 20 * time.Second
	}
	if opt.RetryWait <= 0 {
		opt.RetryWait = time.Second
	}
	if opt.MaxSize == 0 {
		opt.MaxSize = 64 << 20
	}
	if opt.Clock == nil {
		opt.Clock = clock.Real()
	}
	if opt.Logger == nil {
		opt.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	c := &Client{link: link, opt: opt, log: opt.Logger}
	link.HandleFrame(gfdi.FileTransferData, c.onChunk)
	return c
}

// Close removes the client's handler. A download still running ends with ErrClosed.
func (c *Client) Close() {
	c.mu.Lock()
	c.closed = true
	if r := c.rx; r != nil {
		c.endLocked(r, ErrClosed)
	}
	c.mu.Unlock()
	c.link.HandleFrame(gfdi.FileTransferData, nil)
}

// Directory downloads and parses the watch's file directory.
func (c *Client) Directory(ctx context.Context) ([]Entry, error) {
	b, err := c.Download(ctx, DirectoryIndex)
	if err != nil {
		return nil, err
	}
	return ParseDirectory(b)
}

// Download fetches the file at index (DirectoryIndex: the directory itself). A file the watch
// is NOT_READY for is asked for once more after Options.RetryWait.
func (c *Client) Download(ctx context.Context, index uint16) ([]byte, error) {
	c.dl.Lock()
	defer c.dl.Unlock()
	b, err := c.download(ctx, index)
	var se *StatusError
	if errors.As(err, &se) && se.Status == StatusNotReady {
		c.log.Debug("legacy: the watch is not ready for the file; trying once more", "index", index)
		t := c.opt.Clock.NewTimer(c.opt.RetryWait)
		select {
		case <-t.C():
		case <-ctx.Done():
			t.Stop()
			return nil, ctx.Err()
		}
		b, err = c.download(ctx, index)
	}
	return b, err
}

// requestPayload is DOWNLOAD_REQUEST as Gadgetbridge sends it: NEW, from offset 0, CRC seed 0,
// size 0, no compression (docs/protocol/03 §3.1).
func requestPayload(index uint16) []byte {
	p := make([]byte, 14)
	binary.LittleEndian.PutUint16(p[0:], index)
	p[6] = 1 // requestType NEW
	return p
}

func (c *Client) download(ctx context.Context, index uint16) ([]byte, error) {
	// The receiver is armed before the request: the first chunk may arrive before the RESPONSE
	// that announces the size.
	r, err := c.arm(index)
	if err != nil {
		return nil, err
	}
	defer c.disarm(r)
	start := c.opt.Clock.Now()
	resp, err := c.link.Request(ctx, gfdi.DownloadRequest, requestPayload(index))
	if err != nil {
		return nil, fmt.Errorf("legacy: DOWNLOAD_REQUEST(%d): %w", index, err)
	}
	if resp.Status != gfdi.StatusACK {
		return nil, fmt.Errorf("legacy: DOWNLOAD_REQUEST(%d): GFDI status %d", index, resp.Status)
	}
	if len(resp.Data) < 5 {
		return nil, fmt.Errorf("legacy: DOWNLOAD_REQUEST(%d): %d-byte status", index, len(resp.Data))
	}
	ds, size := DownloadStatus(resp.Data[0]), binary.LittleEndian.Uint32(resp.Data[1:5])
	if ds != StatusOK {
		return nil, &StatusError{Index: index, Status: ds}
	}
	if size > c.opt.MaxSize {
		return nil, fmt.Errorf("%w: file %d is %d bytes", ErrTooLarge, index, size)
	}
	c.mu.Lock()
	r.want, r.known = size, true
	c.checkLocked(r)
	c.mu.Unlock()
	for {
		c.mu.Lock()
		idle := c.opt.Clock.Now().Sub(r.last)
		if !r.ended && idle >= c.opt.Stall {
			c.endLocked(r, fmt.Errorf("%w: file %d at %d of %d bytes, no chunk for %s", ErrStalled, index, len(r.buf), size,
				idle.Round(time.Second)))
		}
		if r.ended {
			b, err, chunks, bad := r.buf, r.err, r.chunks, r.bad
			c.mu.Unlock()
			if err != nil {
				return nil, err
			}
			c.log.Debug("legacy: downloaded", "index", index, "bytes", len(b), "chunks", chunks, "bad", bad,
				"took", c.opt.Clock.Now().Sub(start).Round(time.Millisecond))
			return b, nil
		}
		c.mu.Unlock()
		t := c.opt.Clock.NewTimer(c.opt.Stall - idle)
		select {
		case <-r.done:
		case <-t.C():
		case <-ctx.Done():
			t.Stop()
			return nil, ctx.Err()
		}
		t.Stop()
	}
}

func (c *Client) arm(index uint16) (*receiver, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, ErrClosed
	}
	r := &receiver{index: index, last: c.opt.Clock.Now(), done: make(chan struct{})}
	c.rx = r
	return r, nil
}

func (c *Client) disarm(r *receiver) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.rx == r {
		c.rx = nil
	}
	if !r.ended {
		c.endLocked(r, errNoDownload)
	}
}

// endLocked ends r: err nil means complete.
func (c *Client) endLocked(r *receiver, err error) {
	if r.ended {
		return
	}
	r.ended, r.err = true, err
	close(r.done)
}

// checkLocked ends r once it holds what the watch announced.
func (c *Client) checkLocked(r *receiver) {
	switch {
	case !r.known || r.ended:
	case uint32(len(r.buf)) == r.want:
		c.endLocked(r, nil)
	case uint32(len(r.buf)) > r.want:
		c.endLocked(r, fmt.Errorf("%w: file %d, %d bytes for %d", ErrOverrun, r.index, len(r.buf), r.want))
	}
}

// onChunk answers FILE_TRANSFER_DATA: [flags u8][running CRC u16][offset u32][data]. It runs on
// the session's dispatch goroutine and never blocks on the download.
func (c *Client) onChunk(s *gfdi.Session, f gfdi.Frame) {
	if len(f.Payload) < 7 {
		_ = s.Reply(f, gfdi.StatusLengthError, nil)
		return
	}
	st, next := c.take(f.Payload)
	d := make([]byte, 5)
	d[0] = st
	binary.LittleEndian.PutUint32(d[1:], next)
	_ = s.Reply(f, gfdi.StatusACK, d)
}

// take files one chunk and returns the transfer status and the next offset to answer with.
func (c *Client) take(p []byte) (byte, uint32) {
	crc := binary.LittleEndian.Uint16(p[1:3])
	off := binary.LittleEndian.Uint32(p[3:7])
	data := p[7:]
	c.mu.Lock()
	defer c.mu.Unlock()
	r := c.rx
	if r == nil || r.ended {
		c.log.Debug("legacy: chunk without a download", "offset", off, "bytes", len(data))
		return transferAbort, off
	}
	have := uint32(len(r.buf))
	switch {
	case off == have:
		if r.known && uint64(have)+uint64(len(data)) > uint64(r.want) {
			c.endLocked(r, fmt.Errorf("%w: file %d, a %d-byte chunk at %d for %d", ErrOverrun, r.index, len(data), off, r.want))
			return transferAbort, have
		}
		if want := gfdi.CRC16(r.crc, data); want != crc {
			c.log.Debug("legacy: chunk CRC", "index", r.index, "offset", off, "crc", crc, "want", want)
			return c.badLocked(r, transferCRCMismatch, have)
		}
		r.buf = append(r.buf, data...)
		r.crc, r.prev, r.badRun = crc, off, 0
		r.chunks++
		r.last = c.opt.Clock.Now()
		c.checkLocked(r)
		return transferOK, uint32(len(r.buf))
	case have > 0 && off == r.prev:
		// The last chunk again: the watch missed our answer to it.
		return transferOK, have
	default:
		c.log.Debug("legacy: chunk offset", "index", r.index, "offset", off, "want", have)
		return c.badLocked(r, transferOK, have) // OK with our offset: the watch resumes there
	}
}

func (c *Client) badLocked(r *receiver, st byte, have uint32) (byte, uint32) {
	r.bad++
	r.badRun++
	if r.badRun >= maxBadRun {
		c.endLocked(r, fmt.Errorf("%w: file %d, %d in a row", ErrBadChunks, r.index, r.badRun))
		return transferAbort, have
	}
	return st, have
}
