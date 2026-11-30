// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

// Package fakewatch is an in-process Garmin watch for tests. It speaks the watch side of
// Multi-Link, MLR, GFDI and FileAccess the way our Fenix 8 does in the capture of
// docs/protocol/05:
//   - DEVICE_INFORMATION in a plain frame, compact frames from CONFIGURATION on;
//   - FileAccess listings paged with session IDs, a gdxml_string_key table, a
//     next_transaction_id cursor;
//   - pulls over a file pipe the watch closes itself, followed by TransferStatusRequest;
//   - the synced flag set by ModifyFlagsRequest;
//   - the older GFDI file transfer (docs/protocol/03): a directory behind DOWNLOAD_REQUEST(0)
//     that starts with the fenix 8's header record, files sent as FILE_TRANSFER_DATA chunks in
//     compact frames, stop-and-wait, and its own ARCHIVE flag, apart from FileAccess's synced
//     flag.
//
// Faults can be injected at each step.
package fakewatch

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/encoding/protowire"

	"github.com/micavoss/goarmin/pkg/clock"
	"github.com/micavoss/goarmin/pkg/garmin/gfdi"
	"github.com/micavoss/goarmin/pkg/garmin/multilink"
	"github.com/micavoss/goarmin/pkg/garmin/smart"
)

// Fenix8Capabilities is the 79-bit CONFIGURATION bitmap our Fenix 8 sent (docs/protocol/05 §3.7).
func Fenix8Capabilities() gfdi.Capabilities {
	return gfdi.CapabilitiesFromBits(17, 0, 1, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20,
		21, 25, 29, 33, 34, 35, 36, 37, 38, 39, 41, 42, 43, 44, 46, 47, 49, 50, 51, 52, 54, 57, 58, 59, 62,
		65, 67, 68, 69, 70, 71, 72, 74, 75, 76, 77, 78, 81, 82, 84, 85, 87, 88, 89, 90, 91, 92, 94, 95, 96,
		97, 98, 100, 101, 105, 112, 115, 117, 128)
}

// fenix8FileTypes is the SUPPORTED_FILE_TYPES list our Fenix 8 returned.
var fenix8FileTypes = []struct {
	dt, st byte
	name   string
}{
	{128, 4, "FIT_TYPE_4"}, {128, 32, "FIT_TYPE_32"}, {128, 35, "FIT_TYPE_35"}, {128, 38, "FIT_TYPE_38"},
	{128, 44, "FIT_TYPE_44"}, {128, 41, "FIT_TYPE_41"}, {128, 49, "FIT_TYPE_49"},
	{255, 245, "ErrorShutdownReports"}, {255, 244, "IQErrorReports"}, {128, 58, "FIT_TYPE_58"},
	{255, 247, "ULFLogs"}, {128, 68, "FIT_TYPE_68"}, {128, 70, "FIT_TYPE_70"}, {128, 73, "FIT_TYPE_73"},
	{128, 72, "FIT_TYPE_72"}, {128, 74, "FIT_TYPE_74"},
}

// File is one item on the fake watch.
type File struct {
	UID           smart.UUID
	TypeName      string
	Data          []byte
	TransactionID uint32
	Urgency       smart.Urgency
	Synced        bool
	// Index is the file's index in the legacy directory (FIT files only).
	Index uint16
	// Archived is the legacy directory's ARCHIVE flag (SET_FILE_FLAG). The directory lists only
	// files without it, as the fenix 8 does.
	Archived bool
	// Delisted hides the file from every FileAccess listing while the legacy directory keeps
	// it: what the fenix 8 did with an activity after Garmin Connect had synced it.
	Delisted bool
}

// Faults injects failures. Each hook gets the file and how many times the operation has been
// attempted on it before (0 the first time).
type Faults struct {
	// PullResult, if it returns ok, answers PullItemDataRequest with that result instead.
	PullResult func(f *File, attempt int) (r smart.ItemAccessResult, ok bool)
	// StallPull: answer the pull but never send data on the pipe.
	StallPull func(f *File, attempt int) bool
	// AbortPull: instead of data, report FailureReason TRANSPORT_FAILED.
	AbortPull func(f *File, attempt int) bool
	// CorruptPull: flip a byte in the compressed stream.
	CorruptPull func(f *File, attempt int) bool
	// DropOnArchive: disconnect when the ModifyFlagsRequest arrives, before applying it.
	DropOnArchive func(f *File, attempt int) bool
	// DeleteResult, if it returns ok, answers DeleteItemRequest with that result and keeps
	// the file.
	DeleteResult func(f *File, attempt int) (r smart.DeleteItemResult, ok bool)
	// RefuseTypedListings answers a listing filtered by data type with
	// FAIL_INVALID_DATA_TYPE, as a watch might that knows no such filter.
	RefuseTypedListings bool
	// PushResult, if it returns ok, answers PushItemDataRequest with that result instead.
	PushResult func(typeName string, attempt int) (r smart.ItemAccessResult, ok bool)
	// DownloadStatus, if it returns ok, answers a legacy DOWNLOAD_REQUEST for the file with that
	// download status (3 is NOT_READY) and sends nothing.
	DownloadStatus func(f *File, attempt int) (status byte, ok bool)
	// CorruptChunk: flip a byte in the first chunk of the download; its resend is good.
	CorruptChunk func(f *File, attempt int) bool
	// StallDownload: announce the file but never send a chunk.
	StallDownload func(f *File, attempt int) bool
}

// Options configures a fake watch. The zero value is a Fenix 8 on firmware 23.40.
type Options struct {
	Device gfdi.DeviceInfo
	// PlainMaxPacket is announced when GFDI is not reliable (400 on the Fenix 8).
	PlainMaxPacket uint16
	Capabilities   gfdi.Capabilities
	// PageSize is the number of items per ItemListResponse page (25).
	PageSize int
	// CompressionWindow is announced in PullItemDataResponse (11).
	CompressionWindow uint32
	// AskTime sends a CURRENT_TIME_REQUEST after the handshake.
	AskTime bool
	// AskCalendar asks for the next 7 days of calendar events right after DEVICE_INFORMATION,
	// inside the handshake, as the Fenix 8 does (docs/protocol/10). The answer is in
	// Stats.CalendarReply.
	AskCalendar bool
	MLR         multilink.MLRConfig
	Clock       clock.Clock
	Logger      *slog.Logger
	Faults      Faults
	// CutDelay is how long after a CutWellnessFilesRequest the watch announces the files it
	// wrote (50 ms).
	CutDelay time.Duration
	// RemoveOnArchive, if set, picks files the watch removes as soon as they are flagged
	// synced, as the Fenix 8 does with its health files (docs/protocol/06, M2).
	RemoveOnArchive func(f *File) bool
	// Battery is the level it reports when asked (DeviceStatus); 0 means 80 %.
	Battery int
	// ChunkSize is the data per FILE_TRANSFER_DATA chunk of a legacy download (3969, what the
	// fenix 8 sent over MLR).
	ChunkSize int
	// RequestTimeout bounds the watch's wait for each RESPONSE, such as the host's answer to a
	// chunk (15 s).
	RequestTimeout time.Duration
	// KeepAlivePeriod is how long the watch waits before each keep-alive once the host
	// registered KEEP_ALIVE (25 s, as the fenix 8).
	KeepAlivePeriod time.Duration
}

// Watch is a fake watch with its files. One Watch can serve several connections in turn.
type Watch struct {
	opt Options
	log *slog.Logger

	mu        sync.Mutex
	files     []*File
	byUID     map[smart.UUID]*File
	nextTxn   uint32
	nextItem  uint32
	attempts  map[string]int // "<op> <uid>" → count
	stats     Stats
	conn      *conn  // the connection being served, if any
	unwritten []File // wellness data the watch writes out on a CutWellnessFilesRequest
	schedules [][]byte
	silent    bool // GoSilent: nothing is sent unasked
}

// Schedules returns the schedule files pushed to the watch, in order. The watch takes them
// into its calendar and lists none of them, as the Fenix 8 does.
func (w *Watch) Schedules() [][]byte {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([][]byte, len(w.schedules))
	for i, b := range w.schedules {
		out[i] = bytes.Clone(b)
	}
	return out
}

// Stats counts what hosts did.
type Stats struct {
	Connections, Listings, Pages, Pulls, Archives, Cancels, Deletes, Cuts, Pushes int
	BytesSent                                                                     int
	// KeepAlives counts the keep-alive periods while the host had KEEP_ALIVE registered.
	KeepAlives int
	TimeReply  []byte // data of the last CURRENT_TIME RESPONSE
	// CalendarReply is the Smart answer to the calendar request (AskCalendar).
	CalendarReply   []byte
	HostCaps        gfdi.Capabilities
	HostInfo        []byte // data of the DEVICE_INFORMATION RESPONSE
	PipeServices    []multilink.Service
	SystemEvents    []byte    // the event of each SYSTEM_EVENT, in order
	FeatureRequests int       // FeatureCapabilitiesRequests answered
	TypedListings   int       // listings filtered by data type
	PushHeaders     [][2]byte // the zlib header of each push

	// The legacy transfer: directories sent, file downloads started, FILTERs and SET_FILE_FLAGs
	// received, file bytes sent in chunks.
	Directories, Downloads, Filters, SetFileFlags, ChunkBytes int
}

// New returns a fake watch without files.
func New(opt Options) *Watch {
	if opt.Device.ProductNumber == 0 {
		opt.Device = gfdi.DeviceInfo{ProtocolVersion: 151, ProductNumber: 4536, UnitNumber: 3_500_000_001,
			SoftwareVersion: 2340, MaxPacketSize: 4000, BluetoothName: "fenix 8 - 47mm", DeviceName: "fenix",
			DeviceModel: "8 - 47mm", Tail: []byte{0, 0}}
	}
	if opt.PlainMaxPacket == 0 {
		opt.PlainMaxPacket = 400
	}
	if opt.Capabilities == nil {
		opt.Capabilities = Fenix8Capabilities()
	}
	if opt.PageSize <= 0 {
		opt.PageSize = 25
	}
	if opt.CompressionWindow == 0 {
		opt.CompressionWindow = 11
	}
	if opt.Clock == nil {
		opt.Clock = clock.Real()
	}
	if opt.Logger == nil {
		opt.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if opt.ChunkSize <= 0 {
		opt.ChunkSize = 3969
	}
	return &Watch{opt: opt, log: opt.Logger, byUID: map[smart.UUID]*File{}, nextTxn: 38000, nextItem: 0x70,
		attempts: map[string]int{}}
}

// AddFile adds a file and returns it. During a connection the host is told with an
// ItemAddedNotification.
func (w *Watch) AddFile(typeName string, data []byte) *File {
	w.mu.Lock()
	w.nextItem++
	ts := uint64(w.opt.Clock.Now().Unix() - 631065600)
	f := &File{
		// The uid layout the capture suggests: Garmin timestamp << 32 | item number, then
		// 0x01 << 56 | size.
		UID:           smart.UUID{MSB: ts<<32 | uint64(w.nextItem), LSB: 1<<56 | uint64(len(data))},
		TypeName:      typeName,
		Data:          bytes.Clone(data),
		TransactionID: w.nextTxn,
		Urgency:       smart.UrgencySlow,
		Index:         uint16(w.nextItem),
	}
	w.nextTxn++
	w.files = append(w.files, f)
	w.byUID[f.UID] = f
	c := w.conn
	w.mu.Unlock()
	if c != nil {
		c.notifyAdded(f)
	}
	return f
}

// Files returns a snapshot of the files.
func (w *Watch) Files() []File {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]File, len(w.files))
	for i, f := range w.files {
		out[i] = *f
	}
	return out
}

// RemoveFile takes a file off the watch as if its owner deleted it there; it reports whether
// the watch had it.
func (w *Watch) RemoveFile(uid smart.UUID) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	f := w.byUID[uid]
	if f == nil {
		return false
	}
	w.removeLocked(f)
	return true
}

// AddUnwritten queues wellness data that the watch has not written into a file yet: it
// becomes a file, announced with ItemAddedNotification, after the next CutWellnessFilesRequest.
func (w *Watch) AddUnwritten(typeName string, data []byte) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.unwritten = append(w.unwritten, File{TypeName: typeName, Data: data})
}

func (w *Watch) cut() {
	w.mu.Lock()
	queued := w.unwritten
	w.unwritten = nil
	w.stats.Cuts++
	delay := w.opt.CutDelay
	w.mu.Unlock()
	if delay <= 0 {
		delay = 50 * time.Millisecond
	}
	if len(queued) == 0 {
		return
	}
	time.AfterFunc(delay, func() {
		for _, f := range queued {
			w.AddFile(f.TypeName, f.Data)
		}
	})
}

// SetSynced sets or clears a file's FileAccess synced flag, as a sync by another host would; it
// reports whether the watch has the file.
func (w *Watch) SetSynced(uid smart.UUID, synced bool) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	f := w.byUID[uid]
	if f != nil {
		f.Synced = synced
	}
	return f != nil
}

// SetDelisted hides a file from every FileAccess listing (or shows it again) while it stays in
// the legacy directory; it reports whether the watch has the file.
func (w *Watch) SetDelisted(uid smart.UUID, delisted bool) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	f := w.byUID[uid]
	if f != nil {
		f.Delisted = delisted
	}
	return f != nil
}

// Unsynced returns the number of files not flagged as synced.
func (w *Watch) Unsynced() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := 0
	for _, f := range w.files {
		if !f.Synced {
			n++
		}
	}
	return n
}

// Stats returns a snapshot of the counters.
func (w *Watch) Stats() Stats {
	w.mu.Lock()
	defer w.mu.Unlock()
	s := w.stats
	s.PipeServices = append([]multilink.Service(nil), s.PipeServices...)
	s.SystemEvents = append([]byte(nil), s.SystemEvents...)
	return s
}

func (w *Watch) attempt(op string, f *File) int {
	key := op + " " + f.UID.String()
	n := w.attempts[key]
	w.attempts[key] = n + 1
	return n
}

// Serve plays the watch on link until the link closes or ctx ends. It closes the link when it
// returns.
func (w *Watch) Serve(ctx context.Context, link LinkCloser) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	mux := multilink.NewDeviceMux(link, multilink.Options{Clock: w.opt.Clock, MLR: w.opt.MLR, Logger: w.log}, nil)
	c := &conn{w: w, mux: mux, link: link, keys: map[string]uint32{}, listings: map[uint32]*listing{},
		transfers: map[uint32]*transfer{}, nextHandle: 23, nextSession: 1, ctx: ctx}
	w.mu.Lock()
	w.conn = c
	w.stats.Connections++
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		if w.conn == c {
			w.conn = nil
		}
		w.mu.Unlock()
		if c.sess != nil {
			c.sess.Close()
		}
		mux.Close()
		link.Close()
	}()
	for {
		ch, err := mux.Accept(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return mux.Err()
		}
		switch svc := ch.Service(); {
		case svc == multilink.ServiceGFDI:
			c.startGFDI(ch)
		case svc == multilink.ServiceKeepAlive:
			go c.serveKeepAlive(ch)
		case svc&0x0FFF == 0x018:
			w.mu.Lock()
			w.stats.PipeServices = append(w.stats.PipeServices, svc)
			w.mu.Unlock()
			go c.servePipe(ch)
		}
	}
}

// LinkCloser is a link the fake watch can disconnect.
type LinkCloser interface {
	multilink.Link
	Close() error
}

type conn struct {
	w           *Watch
	mux         *multilink.Mux
	link        LinkCloser
	ctx         context.Context
	mu          sync.Mutex
	sess        *gfdi.Session
	ready       bool
	keys        map[string]uint32
	listings    map[uint32]*listing
	transfers   map[uint32]*transfer
	nextHandle  uint32
	nextSession uint32
}

type listing struct {
	items []*File
	next  uint32
}

type transfer struct {
	f       *File
	attempt int
	handle  uint32
	// A push: what the host offered.
	push     bool
	typeName string
	size     uint64
	hostUID  smart.UUID
}

func (c *conn) startGFDI(ch *multilink.Channel) {
	sess := gfdi.NewSession(ch, gfdi.SessionOptions{
		Compact: gfdi.CompactNever, Clock: c.w.opt.Clock, Logger: c.w.log, RequestTimeout: c.w.opt.RequestTimeout,
		OnFrame: c.onFrame, OnProtobuf: c.onProtobuf,
	})
	c.mu.Lock()
	c.sess = sess
	c.mu.Unlock()
	go c.handshake(sess, ch.Reliable())
}

// handshake sends what the Fenix 8 sends unprompted: DEVICE_INFORMATION, then CONFIGURATION.
func (c *conn) handshake(sess *gfdi.Session, reliable bool) {
	ctx, cancel := context.WithTimeout(c.ctx, 20*time.Second)
	defer cancel()
	d := c.w.opt.Device
	if !reliable {
		d.MaxPacketSize = c.w.opt.PlainMaxPacket
	}
	sess.SetMaxPacket(int(d.MaxPacketSize))
	r, err := sess.Request(ctx, gfdi.DeviceInformation, d.Payload())
	if err != nil {
		c.w.log.Debug("fakewatch: DEVICE_INFORMATION", "err", err)
		return
	}
	c.w.mu.Lock()
	c.w.stats.HostInfo = r.Data
	c.w.mu.Unlock()
	sess.SetCompact(true)
	if c.w.opt.AskCalendar {
		go c.askCalendar(sess)
	}
	if _, err := sess.Request(ctx, gfdi.Configuration, c.w.opt.Capabilities.Payload()); err != nil {
		c.w.log.Debug("fakewatch: CONFIGURATION", "err", err)
	}
}

func (c *conn) onFrame(s *gfdi.Session, f gfdi.Frame) {
	switch f.ID {
	case gfdi.Configuration:
		caps, _ := gfdi.ParseConfiguration(f.Payload)
		c.w.mu.Lock()
		c.w.stats.HostCaps = caps
		c.w.mu.Unlock()
		_ = s.Reply(f, gfdi.StatusACK, nil)
	case gfdi.SupportedFileTypesRequest:
		data := []byte{byte(len(fenix8FileTypes))}
		for _, t := range fenix8FileTypes {
			data = append(data, t.dt, t.st, byte(len(t.name)))
			data = append(data, t.name...)
		}
		_ = s.Reply(f, gfdi.StatusACK, data)
	case gfdi.DeviceSettings:
		_ = s.Reply(f, gfdi.StatusACK, []byte{1})
	case gfdi.SystemEvent:
		_ = s.Reply(f, gfdi.StatusACK, []byte{0})
		if len(f.Payload) > 0 {
			c.w.mu.Lock()
			c.w.stats.SystemEvents = append(c.w.stats.SystemEvents, f.Payload[0])
			c.w.mu.Unlock()
		}
		if len(f.Payload) > 0 && f.Payload[0] == 8 { // SYNC_READY
			c.mu.Lock()
			c.ready = true
			c.mu.Unlock()
			if c.w.opt.AskTime {
				go c.askTime(s)
			}
		}
	case gfdi.DownloadRequest:
		c.download(s, f)
	case gfdi.Filter:
		c.w.mu.Lock()
		c.w.stats.Filters++
		c.w.mu.Unlock()
		_ = s.Reply(f, gfdi.StatusACK, []byte{0}) // supported
	case gfdi.SetFileFlag:
		c.setFileFlag(s, f)
	default:
		_ = s.Reply(f, gfdi.StatusACK, nil)
	}
}

func (c *conn) askTime(s *gfdi.Session) {
	ctx, cancel := context.WithTimeout(c.ctx, 10*time.Second)
	defer cancel()
	r, err := s.Request(ctx, gfdi.CurrentTimeRequest, []byte{0x91, 0x3C, 0x1B, 0x00})
	if err != nil {
		return
	}
	c.w.mu.Lock()
	c.w.stats.TimeReply = r.Data
	c.w.mu.Unlock()
}

// askCalendar asks for the next 7 days of events, field for field as the Fenix 8 does.
func (c *conn) askCalendar(s *gfdi.Session) {
	ctx, cancel := context.WithTimeout(c.ctx, 10*time.Second)
	defer cancel()
	start := uint64(c.w.opt.Clock.Now().Unix())
	var req []byte
	for _, f := range [][2]uint64{{1, start}, {2, start + 7*86400}, {4, 1}, {5, 1}, {6, 1}, {7, 1}, {8, 1}, {9, 1},
		{11, 34}, {12, 68}, {13, 127}, {14, 16}} {
		req = protowire.AppendVarint(protowire.AppendTag(req, protowire.Number(f[0]), protowire.VarintType), f[1])
	}
	svc := protowire.AppendBytes(protowire.AppendTag(nil, 1, protowire.BytesType), req)
	m, err := s.Call(ctx, smart.Envelope{Service: smart.ServiceCalendar, Payload: svc}.Marshal())
	if err != nil {
		c.w.log.Debug("fakewatch: calendar request", "err", err)
		return
	}
	c.w.mu.Lock()
	c.w.stats.CalendarReply = m.Data
	c.w.mu.Unlock()
}

func fileAccessReply(fa smart.FileAccess) gfdi.ProtobufReply { return gfdi.Kept(fa.Smart()) }

func (c *conn) onProtobuf(_ *gfdi.Session, m gfdi.ProtobufMessage) gfdi.ProtobufReply {
	env, err := smart.ParseEnvelope(m.Data)
	if err == nil && m.Kind == gfdi.ProtobufRequest && smart.IsCutWellnessFilesRequest(env) {
		c.w.cut()
		return gfdi.Kept(smart.CutWellnessFilesResponse(smart.CutWellnessSuccess))
	}
	if err == nil && m.Kind == gfdi.ProtobufRequest && smart.IsFeatureCapabilitiesRequest(env) {
		c.w.mu.Lock()
		c.w.stats.FeatureRequests++
		c.w.mu.Unlock()
		return gfdi.Kept(smart.FeatureCapabilitiesResponse())
	}
	if err == nil && m.Kind == gfdi.ProtobufRequest && smart.IsBatteryRequest(env) {
		level := c.w.opt.Battery
		if level == 0 {
			level = 80
		}
		return gfdi.Kept(smart.BatteryResponse(level))
	}
	if err != nil || env.Service != smart.ServiceFileAccess || m.Kind != gfdi.ProtobufRequest {
		return gfdi.Kept(nil)
	}
	fa, err := env.FileAccess()
	if err != nil {
		return gfdi.ProtobufReply{ChunkStatus: gfdi.ChunkDiscarded, Code: gfdi.ProtobufParseError}
	}
	switch {
	case fa.ItemListRequest != nil:
		return fileAccessReply(smart.FileAccess{ItemListResponse: c.list(fa.ItemListRequest)})
	case fa.PullItemRequest != nil:
		return fileAccessReply(smart.FileAccess{PullItemResponse: c.pull(fa.PullItemRequest)})
	case fa.ModifyFlagsRequest != nil:
		resp, drop := c.modifyFlags(fa.ModifyFlagsRequest)
		if drop {
			c.link.Close()
			return gfdi.Kept(nil)
		}
		return fileAccessReply(smart.FileAccess{ModifyFlagsResponse: resp})
	case fa.DeleteItemRequest != nil:
		return fileAccessReply(smart.FileAccess{DeleteItemResponse: c.deleteItem(fa.DeleteItemRequest)})
	case fa.PushItemRequest != nil:
		return fileAccessReply(smart.FileAccess{PushItemResponse: c.push(fa.PushItemRequest)})
	case fa.CancelTransferRequest != nil:
		c.w.mu.Lock()
		c.w.stats.Cancels++
		c.w.mu.Unlock()
		return fileAccessReply(smart.FileAccess{CancelTransferResponse: &smart.CancelTransferResponse{Status: smart.Ptr(smart.CancelTransferSuccess)}})
	}
	return gfdi.Discarded()
}

// itemRef builds a listing entry; a type name is spelled out only the first time its key is
// used on the connection, as the Fenix 8 does.
func (c *conn) itemRefLocked(f *File) smart.ItemReference {
	dt := &smart.DataType{Format: smart.Ptr(smart.FormatGDXMLDataType)}
	key, ok := c.keys[f.TypeName]
	if !ok {
		key = uint32(len(c.keys))
		c.keys[f.TypeName] = key
		dt.GDXMLString = smart.S(f.TypeName)
	}
	dt.GDXMLStringKey = smart.U32(key)
	return smart.ItemReference{
		UID: smart.Ptr(f.UID), DataType: dt, DataSize: smart.U64(uint64(len(f.Data))),
		RequestedFlags: smart.U32(0), TransactionID: smart.U32(f.TransactionID), Urgency: smart.Ptr(f.Urgency),
	}
}

func (c *conn) list(req *smart.ItemListRequest) *smart.ItemListResponse {
	c.mu.Lock()
	defer c.mu.Unlock()
	w := c.w
	w.mu.Lock()
	defer w.mu.Unlock()
	w.stats.Pages++
	var l *listing
	if req.SessionID != nil {
		l = c.listings[*req.SessionID]
		if l == nil {
			return &smart.ItemListResponse{Status: smart.Ptr(smart.ItemListFailUnknownSessionID)}
		}
		delete(c.listings, *req.SessionID)
	} else {
		w.stats.Listings++
		excludeSynced := false
		for _, u := range req.ExcludeAllFlags {
			if u == smart.SyncedFlag {
				excludeSynced = true
			}
		}
		l = &listing{next: w.nextTxn}
		types := map[string]bool{} // included_data_types by name; empty: every type
		for _, dt := range req.IncludedDataTypes {
			if dt.GDXMLString != nil {
				types[*dt.GDXMLString] = true
			}
		}
		if len(req.IncludedDataTypes) > 0 {
			w.stats.TypedListings++
			if w.opt.Faults.RefuseTypedListings {
				return &smart.ItemListResponse{Status: smart.Ptr(smart.ItemListFailInvalidDataType)}
			}
		}
		for _, f := range w.files {
			if f.Delisted || excludeSynced && f.Synced {
				continue
			}
			if len(types) > 0 && !types[f.TypeName] {
				continue
			}
			if req.TransactionID != nil && f.TransactionID < *req.TransactionID {
				continue
			}
			l.items = append(l.items, f)
		}
	}
	resp := &smart.ItemListResponse{Status: smart.Ptr(smart.ItemListSuccess)}
	n := min(w.opt.PageSize, len(l.items))
	for _, f := range l.items[:n] {
		resp.Items = append(resp.Items, c.itemRefLocked(f))
	}
	l.items = l.items[n:]
	if len(l.items) > 0 {
		id := c.nextSession
		c.nextSession++
		c.listings[id] = l
		resp.SessionID = smart.U32(id)
	} else {
		resp.NextTransactionID = smart.U32(l.next)
	}
	return resp
}

func (c *conn) pull(req *smart.PullItemDataRequest) *smart.PullItemDataResponse {
	w := c.w
	w.mu.Lock()
	var f *File
	if req.Item != nil && req.Item.UID != nil {
		f = w.byUID[*req.Item.UID]
	}
	if f == nil {
		w.mu.Unlock()
		return &smart.PullItemDataResponse{Result: smart.Ptr(smart.ItemAccessUnknownItem)}
	}
	n := w.attempt("pull", f)
	w.stats.Pulls++
	w.mu.Unlock()
	if hook := w.opt.Faults.PullResult; hook != nil {
		if r, ok := hook(f, n); ok {
			return &smart.PullItemDataResponse{Result: smart.Ptr(r)}
		}
	}
	c.mu.Lock()
	handle := c.nextHandle
	c.nextHandle++
	c.transfers[handle] = &transfer{f: f, attempt: n, handle: handle}
	c.mu.Unlock()
	return &smart.PullItemDataResponse{
		Result: smart.Ptr(smart.ItemAccessSuccess), Transport: smart.Ptr(smart.TransportMultilinkPipe),
		TransferHandle: smart.U32(handle), CompressionWindow: smart.U32(w.opt.CompressionWindow),
	}
}

// servePipe answers the host's pipe configure with the file of that transfer.
func (c *conn) servePipe(ch *multilink.Channel) {
	ctx, cancel := context.WithTimeout(c.ctx, 60*time.Second)
	defer cancel()
	var cfg []byte
	for len(cfg) < 6 {
		select {
		case p, ok := <-ch.Recv():
			if !ok {
				return
			}
			cfg = append(cfg, p...)
		case <-ctx.Done():
			return
		}
	}
	handle := uint32(binary.LittleEndian.Uint16(cfg[2:4]))
	c.mu.Lock()
	t := c.transfers[handle]
	delete(c.transfers, handle)
	sess := c.sess
	c.mu.Unlock()
	if t != nil && t.push && cfg[0] == 0 && cfg[1] == 1 {
		c.receivePush(ctx, ch, sess, t, cfg[6:])
		return
	}
	if t == nil || t.push || cfg[0] != 0 || cfg[1] != 0 {
		_ = ch.Write([]byte{1, 0, 0})
		return
	}
	faults := c.w.opt.Faults
	if faults.StallPull != nil && faults.StallPull(t.f, t.attempt) {
		_ = ch.Write([]byte{0, 0, 0})
		<-ctx.Done()
		return
	}
	if faults.AbortPull != nil && faults.AbortPull(t.f, t.attempt) {
		_ = ch.Write([]byte{0, 0, 0})
		c.transferStatus(ctx, sess, t, smart.Ptr(smart.FailureTransportFailed))
		return
	}
	var z bytes.Buffer
	zw := zlib.NewWriter(&z)
	_, _ = zw.Write(t.f.Data)
	_ = zw.Close()
	body := z.Bytes()
	if faults.CorruptPull != nil && faults.CorruptPull(t.f, t.attempt) {
		body[len(body)/2] ^= 0xFF
	}
	_ = ch.Write(append([]byte{0, 0, 0}, body...))
	if err := ch.Flush(ctx); err != nil {
		return
	}
	_ = ch.Close(ctx) // the watch closes the pipe itself
	c.w.mu.Lock()
	c.w.stats.BytesSent += len(body)
	c.w.mu.Unlock()
	c.transferStatus(ctx, sess, t, nil)
}

// push answers a PushItemDataRequest as the Fenix 8 did: a handle and window 11.
func (c *conn) push(req *smart.PushItemDataRequest) *smart.PushItemDataResponse {
	w := c.w
	if req.Item == nil || req.Item.UID == nil || req.Item.DataType == nil || req.Item.DataType.GDXMLString == nil || req.Item.DataSize == nil {
		return &smart.PushItemDataResponse{Result: smart.Ptr(smart.ItemAccessUnknownItem)}
	}
	name := *req.Item.DataType.GDXMLString
	w.mu.Lock()
	n := w.attempts["push "+name]
	w.attempts["push "+name] = n + 1
	w.mu.Unlock()
	if hook := w.opt.Faults.PushResult; hook != nil {
		if r, ok := hook(name, n); ok {
			return &smart.PushItemDataResponse{Result: smart.Ptr(r)}
		}
	}
	c.mu.Lock()
	handle := c.nextHandle
	c.nextHandle++
	c.transfers[handle] = &transfer{push: true, typeName: name, size: *req.Item.DataSize, hostUID: *req.Item.UID, handle: handle}
	c.mu.Unlock()
	return &smart.PushItemDataResponse{
		Result: smart.Ptr(smart.ItemAccessSuccess), Offset: smart.U64(0), Transport: smart.Ptr(smart.TransportMultilinkPipe),
		TransferHandle: smart.U32(handle), CompressionWindow: smart.U32(w.opt.CompressionWindow),
	}
}

// receivePush takes a pushed file: the configure reply, the zlib stream until the host closes
// the pipe, then the transfer status. A workout is filed under the watch's own id and
// announced; a schedule goes to the calendar, unlisted.
func (c *conn) receivePush(ctx context.Context, ch *multilink.Channel, sess *gfdi.Session, t *transfer, first []byte) {
	_ = ch.Write([]byte{0, 0, 0})
	body := append([]byte(nil), first...)
	for done := false; !done; {
		select {
		case p, ok := <-ch.Recv():
			if !ok {
				done = true
				continue
			}
			body = append(body, p...)
		case <-ctx.Done():
			return
		}
	}
	var failure *smart.FailureReason
	data, err := inflateWithin(body, c.w.opt.CompressionWindow)
	if err != nil || uint64(len(data)) != t.size {
		c.w.log.Debug("fakewatch: bad push", "type", t.typeName, "err", err, "got", len(data), "want", t.size)
		failure = smart.Ptr(smart.FailureTransportFailed)
	}
	// The watch holds the file before it reports the transfer done; a workout is announced
	// after the report.
	w := c.w
	if failure == nil {
		w.mu.Lock()
		w.stats.Pushes++
		if len(body) >= 2 {
			w.stats.PushHeaders = append(w.stats.PushHeaders, [2]byte{body[0], body[1]})
		}
		if t.typeName == "FIT_TYPE_7" {
			w.schedules = append(w.schedules, data)
		}
		w.mu.Unlock()
	}
	req := smart.FileAccess{TransferStatusRequest: &smart.TransferStatusRequest{
		UID: smart.Ptr(t.hostUID), TransferHandle: smart.U32(t.handle), FailureReason: failure,
	}}
	if _, err := sess.Call(ctx, req.Smart()); err != nil {
		w.log.Debug("fakewatch: TransferStatusRequest", "err", err)
	}
	if failure == nil && t.typeName != "FIT_TYPE_7" {
		w.AddFile(t.typeName, data)
	}
}

// inflateWithin inflates a zlib stream, refusing one whose header declares a window larger
// than 2^window bytes, as a watch with a small buffer must.
func inflateWithin(body []byte, window uint32) ([]byte, error) {
	if len(body) < 2 {
		return nil, errors.New("short stream")
	}
	if cinfo := uint32(body[0]>>4) + 8; body[0]&0x0f != 8 || cinfo > window {
		return nil, fmt.Errorf("zlib header %02x %02x declares a window of 2^%d, more than 2^%d", body[0], body[1], cinfo, window)
	}
	zr, err := zlib.NewReader(bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	return io.ReadAll(zr)
}

func (c *conn) transferStatus(ctx context.Context, sess *gfdi.Session, t *transfer, failure *smart.FailureReason) {
	req := smart.FileAccess{TransferStatusRequest: &smart.TransferStatusRequest{
		UID: smart.Ptr(t.f.UID), TransferHandle: smart.U32(t.handle), FailureReason: failure,
	}}
	if _, err := sess.Call(ctx, req.Smart()); err != nil {
		c.w.log.Debug("fakewatch: TransferStatusRequest", "err", err)
	}
}

func (c *conn) modifyFlags(req *smart.ModifyFlagsRequest) (*smart.ModifyFlagsResponse, bool) {
	w := c.w
	w.mu.Lock()
	var f *File
	if req.UID != nil {
		f = w.byUID[*req.UID]
	}
	if f == nil {
		w.mu.Unlock()
		return &smart.ModifyFlagsResponse{Status: smart.Ptr(smart.ModifyFlagsFailItemNotFound)}, false
	}
	n := w.attempt("archive", f)
	w.mu.Unlock()
	if hook := w.opt.Faults.DropOnArchive; hook != nil && hook(f, n) {
		return nil, true
	}
	w.mu.Lock()
	for _, u := range req.SetFlags {
		if u == smart.SyncedFlag {
			f.Synced = true
			w.stats.Archives++
		}
	}
	for _, u := range req.ClearFlags {
		if u == smart.SyncedFlag {
			f.Synced = false
		}
	}
	if f.Synced && w.opt.RemoveOnArchive != nil && w.opt.RemoveOnArchive(f) {
		w.removeLocked(f)
	}
	w.mu.Unlock()
	go c.notify(smart.FileAccess{ItemUpdated: &smart.ItemUpdatedNotification{UID: smart.Ptr(f.UID), ChangedFlagsSet: req.SetFlags}})
	return &smart.ModifyFlagsResponse{Status: smart.Ptr(smart.ModifyFlagsSuccess)}, false
}

func (c *conn) deleteItem(req *smart.DeleteItemRequest) *smart.DeleteItemResponse {
	w := c.w
	w.mu.Lock()
	defer w.mu.Unlock()
	var f *File
	if req.UID != nil {
		f = w.byUID[*req.UID]
	}
	if f == nil {
		return &smart.DeleteItemResponse{Result: smart.Ptr(smart.DeleteItemDoesNotExist)}
	}
	n := w.attempt("delete", f)
	if hook := w.opt.Faults.DeleteResult; hook != nil {
		if r, ok := hook(f, n); ok {
			return &smart.DeleteItemResponse{Result: smart.Ptr(r)}
		}
	}
	w.removeLocked(f)
	w.stats.Deletes++
	return &smart.DeleteItemResponse{Result: smart.Ptr(smart.DeleteItemSuccess)}
}

// removeLocked takes a file off the watch.
func (w *Watch) removeLocked(f *File) {
	delete(w.byUID, f.UID)
	w.files = slices.DeleteFunc(w.files, func(x *File) bool { return x == f })
}

func (c *conn) notifyAdded(f *File) {
	c.mu.Lock()
	ready := c.ready
	var ref smart.ItemReference
	if ready {
		ref = c.itemRefLocked(f)
		ref.Urgency = smart.Ptr(smart.UrgencyNormal)
	}
	c.mu.Unlock()
	if ready {
		go c.notify(smart.FileAccess{ItemAdded: &smart.ItemAddedNotification{Items: []smart.ItemReference{ref}}})
	}
}

func (c *conn) notify(fa smart.FileAccess) {
	c.mu.Lock()
	sess := c.sess
	c.mu.Unlock()
	if sess == nil {
		return
	}
	ctx, cancel := context.WithTimeout(c.ctx, 10*time.Second)
	defer cancel()
	if err := sess.Notify(ctx, fa.Smart()); err != nil && !errors.Is(err, context.Canceled) {
		c.w.log.Debug("fakewatch: notification", "kind", fa.Kind(), "err", err)
	}
}

// String describes a file for test messages.
func (f File) String() string {
	return fmt.Sprintf("%s %s (%d bytes, txn %d, synced %v)", f.TypeName, f.UID, len(f.Data), f.TransactionID, f.Synced)
}

// Legacy directory records (docs/protocol/03 §4).
var directoryHeader = []byte{0x00, 0x90, 0x01, 0x00, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0} // the fenix 8's first record

// directoryLocked is the legacy directory: the header record, then a record for each FIT file
// without the ARCHIVE flag.
func (w *Watch) directoryLocked() []byte {
	dir := bytes.Clone(directoryHeader)
	for _, f := range w.files {
		sub, ok := fitSubType(f.TypeName)
		if !ok || f.Archived {
			continue
		}
		r := make([]byte, 16)
		binary.LittleEndian.PutUint16(r[0:], f.Index)
		r[2], r[3] = 128, sub
		binary.LittleEndian.PutUint16(r[4:], f.Index) // the file number
		r[7] = 0xA0                                   // READ | ERASE
		if sub == 4 {
			r[7] = 0xE0 // and WRITE, as the fenix 8 lists an activity
		}
		binary.LittleEndian.PutUint32(r[8:], uint32(len(f.Data)))
		binary.LittleEndian.PutUint32(r[12:], uint32(f.UID.MSB>>32)) // the FIT time in the uid
		dir = append(dir, r...)
	}
	return dir
}

// fitSubType is the FIT file type of a FIT_TYPE_<n> type name.
func fitSubType(name string) (byte, bool) {
	s, ok := strings.CutPrefix(name, "FIT_TYPE_")
	n, err := strconv.ParseUint(s, 10, 8)
	return byte(n), ok && err == nil
}

// download answers DOWNLOAD_REQUEST: [download status u8][size u32], then the chunks.
func (c *conn) download(s *gfdi.Session, req gfdi.Frame) {
	reply := func(status byte, size int) {
		d := []byte{status, 0, 0, 0, 0}
		binary.LittleEndian.PutUint32(d[1:], uint32(size))
		_ = s.Reply(req, gfdi.StatusACK, d)
	}
	if len(req.Payload) < 13 {
		reply(4, 0) // INVALID_REQUEST
		return
	}
	index := binary.LittleEndian.Uint16(req.Payload)
	w := c.w
	faults := w.opt.Faults
	w.mu.Lock()
	var data []byte
	var f *File
	if index == 0 {
		data = w.directoryLocked()
		w.stats.Directories++
	} else {
		for _, x := range w.files {
			if _, fit := fitSubType(x.TypeName); fit && x.Index == index {
				f = x
				break
			}
		}
		if f == nil {
			w.mu.Unlock()
			reply(1, 0) // INDEX_NOT_FOUND
			return
		}
		data = bytes.Clone(f.Data)
	}
	n := 0
	if f != nil {
		n = w.attempt("download", f)
	}
	w.mu.Unlock()
	if f != nil && faults.DownloadStatus != nil {
		if st, ok := faults.DownloadStatus(f, n); ok {
			reply(st, 0)
			return
		}
	}
	if f != nil {
		w.mu.Lock()
		w.stats.Downloads++
		w.mu.Unlock()
	}
	reply(0, len(data))
	if f != nil && faults.StallDownload != nil && faults.StallDownload(f, n) {
		return
	}
	corrupt := f != nil && faults.CorruptChunk != nil && faults.CorruptChunk(f, n)
	go c.sendChunks(s, data, corrupt)
}

// sendChunks sends data stop-and-wait: each chunk once the host answered the one before, from
// the offset the host's answer names. ABORT, or no answer, ends it.
func (c *conn) sendChunks(s *gfdi.Session, data []byte, corrupt bool) {
	size := c.w.opt.ChunkSize
	off := 0
	for tries := 0; off < len(data) && tries < 4*(len(data)/size+1)+8; tries++ {
		end := min(off+size, len(data))
		p := make([]byte, 7, 7+end-off)
		binary.LittleEndian.PutUint16(p[1:], gfdi.CRC16(0, data[:end])) // over everything so far
		binary.LittleEndian.PutUint32(p[3:], uint32(off))
		p = append(p, data[off:end]...)
		if corrupt && end > off {
			p[7] ^= 0xFF
			corrupt = false
		}
		r, err := s.Request(c.ctx, gfdi.FileTransferData, p)
		if err != nil || r.Status != gfdi.StatusACK || len(r.Data) < 5 {
			c.w.log.Debug("fakewatch: chunk not answered", "offset", off, "err", err, "status", r.Status)
			return
		}
		next := int(binary.LittleEndian.Uint32(r.Data[1:]))
		if r.Data[0] == 2 || next > len(data) { // ABORT
			return
		}
		if next > off {
			c.w.mu.Lock()
			c.w.stats.ChunkBytes += next - off
			c.w.mu.Unlock()
		}
		off = next
	}
}

// setFileFlag counts SET_FILE_FLAG ([index u16][flags u8]) and applies its ARCHIVE bit.
func (c *conn) setFileFlag(s *gfdi.Session, req gfdi.Frame) {
	w := c.w
	w.mu.Lock()
	w.stats.SetFileFlags++
	if len(req.Payload) >= 3 {
		index := binary.LittleEndian.Uint16(req.Payload)
		for _, f := range w.files {
			if f.Index == index {
				f.Archived = req.Payload[2]&0x10 != 0
			}
		}
	}
	w.mu.Unlock()
	_ = s.Reply(req, gfdi.StatusACK, []byte{0})
}
