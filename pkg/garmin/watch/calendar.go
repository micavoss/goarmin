// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package watch

import (
	"log/slog"
	"time"

	"github.com/micavoss/goarmin/pkg/garmin/gfdi"
	"github.com/micavoss/goarmin/pkg/garmin/smart"
)

// CalendarHandler answers the watch's calendar requests (Smart field 1, docs/protocol/10) with
// the events events returns, which must not block. Install it with Options.Handlers so the
// request the watch sends during the handshake is answered too. Each answer is logged with the
// range and the number of events, never their titles.
func CalendarHandler(log *slog.Logger, events func() []smart.CalendarEvent) ProtobufHandler {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return func(m gfdi.ProtobufMessage, env smart.Envelope) (gfdi.ProtobufReply, bool) {
		if m.Kind != gfdi.ProtobufRequest {
			return gfdi.ProtobufReply{}, false
		}
		req, ok, err := smart.ParseCalendarEventsRequest(env)
		if err != nil || !ok {
			log.Info("watch: a calendar message goarmin does not answer", "err", err)
			return gfdi.Kept(smart.CalendarUnknownReply()), true
		}
		reply, sent := smart.CalendarEventsReply(req, events())
		log.Info("watch: calendar asked", "from", time.Unix(int64(req.Start), 0).Format(time.RFC3339),
			"to", time.Unix(int64(req.End), 0).Format(time.RFC3339), "max", req.MaxEvents, "events", sent)
		return gfdi.Kept(reply), true
	}
}
