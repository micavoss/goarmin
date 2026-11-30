// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package watch_test

import (
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protowire"

	"github.com/micavoss/goarmin/pkg/garmin/fakewatch"
	"github.com/micavoss/goarmin/pkg/garmin/smart"
	"github.com/micavoss/goarmin/pkg/garmin/watch"
)

// calendarReply reads the status and the event titles out of a Smart calendar answer.
func calendarReply(t *testing.T, b []byte) (status uint64, titles []string) {
	t.Helper()
	fields := func(b []byte, fn func(num protowire.Number, v uint64, data []byte)) {
		for len(b) > 0 {
			num, typ, n := protowire.ConsumeTag(b)
			if n < 0 {
				t.Fatalf("bad tag in % X", b)
			}
			b = b[n:]
			switch typ {
			case protowire.VarintType:
				v, m := protowire.ConsumeVarint(b)
				fn(num, v, nil)
				b = b[m:]
			case protowire.BytesType:
				d, m := protowire.ConsumeBytes(b)
				fn(num, 0, d)
				b = b[m:]
			default:
				t.Fatalf("wire type %d", typ)
			}
		}
	}
	fields(b, func(num protowire.Number, _ uint64, svc []byte) {
		if num != smart.ServiceCalendar {
			t.Fatalf("service %d", num)
		}
		fields(svc, func(num protowire.Number, _ uint64, resp []byte) {
			fields(resp, func(num protowire.Number, v uint64, ev []byte) {
				switch num {
				case 1:
					status = v
				case 2:
					fields(ev, func(num protowire.Number, _ uint64, d []byte) {
						if num == 2 {
							titles = append(titles, string(d))
						}
					})
				}
			})
		})
	})
	return status, titles
}

// TestCalendarDuringHandshake: the Fenix 8 asks for its calendar right after
// DEVICE_INFORMATION, before the handshake is done; a handler given in Options.Handlers answers
// it with the events of the asked week.
func TestCalendarDuringHandshake(t *testing.T) {
	now := time.Now()
	w := fakewatch.New(fakewatch.Options{AskCalendar: true})
	events := []smart.CalendarEvent{
		{Title: "Dentist", Start: uint64(now.Add(26 * time.Hour).Unix()), End: uint64(now.Add(27 * time.Hour).Unix())},
		{Title: "Next month", Start: uint64(now.AddDate(0, 1, 0).Unix()), End: uint64(now.AddDate(0, 1, 0).Add(time.Hour).Unix())},
	}
	c, err := watch.Handshake(ctxT(t), serve(t, w), watch.Options{Handlers: map[int]watch.ProtobufHandler{
		smart.ServiceCalendar: watch.CalendarHandler(nil, func() []smart.CalendarEvent { return events }),
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	deadline := time.Now().Add(5 * time.Second)
	for len(w.Stats().CalendarReply) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	status, titles := calendarReply(t, w.Stats().CalendarReply)
	if status != smart.CalendarStatusOK || len(titles) != 1 || titles[0] != "Dentist" {
		t.Fatalf("status %d, events %v", status, titles)
	}
}

// TestCalendarWithoutHandler: without a calendar the request is discarded as before, so the
// watch keeps what it showed.
func TestCalendarWithoutHandler(t *testing.T) {
	w := fakewatch.New(fakewatch.Options{AskCalendar: true})
	c, err := watch.Handshake(ctxT(t), serve(t, w), watch.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	time.Sleep(200 * time.Millisecond)
	if r := w.Stats().CalendarReply; len(r) != 0 {
		t.Fatalf("answered without a calendar: % X", r)
	}
}
