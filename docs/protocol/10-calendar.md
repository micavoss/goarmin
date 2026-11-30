# 10 - The calendar on the watch

How a Garmin watch gets calendar events from its host, as the Fenix 8 (firmware 23.40) asks
Garmin Connect, and what goarmin answers. Back to the [index](README.md).

**Sources:**
- Gadgetbridge `eb3550358d`: `gdi_calendar.proto` and `ProtocolBufferHandler.java:341-428`.
- Garmin Connect captures of 2026-11-07 and 2026-11-09 (`~/goarmin-captures`, outside the repository).

garmin-proto-lab does not cover the calendar.

## The exchange

**The watch asks; the host never pushes.**

The request is Smart field 1 (`calendar_events_service`), carrying a `CalendarEventsRequest`
(service field 1) in a PROTOBUF_REQUEST 5043.
- **On firmware 23.40:** the Fenix 8 sends it about 2.5 s after DEVICE_INFORMATION, inside its
  startup burst, before the host's handshake is done.
- **On 23.39:** it came again 206 s into a session, with nothing from the host before it.

The host answers in three steps:
1. a RESPONSE 5000 with the protobuf status KEPT;
2. a PROTOBUF_RESPONSE 5044 under the request's id, carrying a `CalendarEventsResponse` (service
   field 2);
3. the watch acknowledges that.

**The request** (all varints; dates are Unix seconds, not Garmin's 1989 epoch):

| Field | Meaning | The Fenix 8 sends |
|---|---|---|
| 1 | start date | now |
| 2 | end date | now + 7 days |
| 3 | include organizer | (omitted) |
| 4 to 9 | include title, location, description, start, end, all-day | all true |
| 10 | longest organizer | (omitted) |
| 11, 12, 13 | longest title, location, description | 34, 68, 127 |
| 14 | at most this many events | 16 |

The whole Smart message is 36 bytes and the same in every capture, apart from the dates.

**The answer:**
- `status` (1): 1 is OK, 0 unknown, 2 an invalid date range.
- One `CalendarEvent` (2) per event. Its fields:
  - organizer (1);
  - title (2);
  - location (3);
  - description (4);
  - start (5);
  - end (6), both Unix seconds;
  - all_day (7);
  - reminders in seconds (8, repeated).

Garmin Connect answered the 2026-11-07 request as follows:
- status OK and two all-day holidays;
- each with a title, an empty location, a description, start, end and all_day;
- no organizer and no reminders;
- the all-day events start at local midnight (CET) and end a day later;
- one description is exactly 127 bytes of UTF-8, so the limits seem to count bytes.

**Not used by the Fenix 8:** the newer "expanded calendar" (`CalendarRequest`, field 3, with a
data-transfer file and delta hashes). Garmin Connect announces it in its feature capabilities
(field 39), but the Fenix 8's answer has no field 39, so the watch stays on the request above.
The host capability bit 49 CALENDAR is set in Garmin Connect's CONFIGURATION, which goarmin
sends as is.

## What goarmin answers

- **Where the events come from:** the user's own calendars over CalDAV, under Settings ›
  Calendar.
  - The server fetches them every 15 minutes and expands recurring events (`internal/calfeed`).
  - A sync node gets the owner's events from a day back to two weeks ahead with every sync
    (`GET /api/node/v1/calendar`). It keeps the last list for live and settings links, and for
    when the server is away.
- **Answered from the first moment:** the handler is installed before the handshake starts
  (`watch.Options.Handlers`), so the request from the startup burst is answered.
- **The answer:**
  - status OK;
  - the events that overlap the asked range, soonest first, all-day before timed at the same
    start, at most the asked number;
  - title, start, end and all_day always set;
  - location and description when asked;
  - each text cut to its limit in UTF-8 bytes, on a character boundary;
  - all-day events from midnight to midnight in the owner's zone;
  - no organizer and no reminders, as Garmin Connect.
- **Changes from goarmin** (an event added, changed or deleted in the dashboard) are written to
  the CalDAV server and fetched back at once; the watch gets them at its next sync.
- **Without a calendar account** the request stays unanswered (DISCARDED, as before), so the watch
  keeps what it shows.
- **Any other calendar message** gets status 0 (unknown), as Gadgetbridge answers it.
- **The log:** the node logs each answer as "watch: calendar asked", with the range and the
  number of events, never their titles.
