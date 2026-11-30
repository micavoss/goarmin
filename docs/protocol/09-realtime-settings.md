# 09 - The watch's own settings (realtime settings)

How a host reads and changes the settings menus of a Garmin watch over Bluetooth, as Garmin
Connect does with a Fenix 8 (firmware 23.40), and what goarmin does with it. Back to the
[index](README.md).

**Sources:**
- Gadgetbridge `eb3550358d`: `gdi_realtime_settings.proto`, `ProtocolBufferHandler.java:650-675`
  and `GarminRealtimeSettingsFragment.java`.
- The 2026-11-07 capture of Garmin Connect ([05](05-fenix8-capture.md)): it opened the settings
  home once.
- goarmin's own reads and changes on the same watch (`hack/settingsprobe`), 2026-11-27.

## The service

Realtime settings is Smart protobuf field 42 (`RealtimeSettingsService`) over GFDI
PROTOBUF_REQUEST 5043 ([04](04-protobuf-fileaccess-http.md)). The watch announces it with
capability bit 92. Gadgetbridge gives a watch with this capability no FIT alarm slots: its alarms,
like every other setting, live in these menus.

The watch describes its menus itself, screen by screen:

| Message (field of the service) | Direction | Content |
|---|---|---|
| CompositionRequest (1) | host to watch | `{id, depth 0, locale "en_US"}` |
| CompositionResponse (2) | watch to host | the screen: title, rows (type, title, link options), menu items |
| SettingsRequest (3) | host to watch | `{id}` |
| SettingsResponse (4) | watch to host | each row's current value and state (0 visible, 1 hidden, 2 disabled) |
| ChangeRequest (5) | host to watch | `{screen id, row id, exactly one new value}` |
| ChangeResponse (6) | watch to host | status (0 ok, 1 failed, 2 unavailable), an information message, updated values, invalidate, exit |
| ChangeNotification (7) | watch to host | the settings changed on the watch |

- **The root** is screen 36352 (DEVICE_SETTINGS_HOME).
- **Garmin Connect sent no StartUpDataRequest**, only a CompositionRequest and a SettingsRequest
  for the home screen. goarmin does the same.
- **Request bytes:** a SettingsRequest for the home is `d2 02 06 1a 04 08 80 9c 02`. The unit
  tests in `pkg/garmin/smart/rtsettings_test.go` build every request from scratch.

### The watch answers with requests

The Fenix 8 answers each request with a PROTOBUF_REQUEST of its own, under a new request id, never
with a PROTOBUF_RESPONSE.
- A host therefore sends the requests as notifications (`Session.Notify`) and takes the answers in
  a handler for service 42.
- The handler acknowledges each answer as KEPT, as Gadgetbridge does.
- `watch.Settings` does both and runs one call at a time.

### Rows and links

A row's type says how it looks: header, text, toggle, single or double label, action, reorder
item, edit text, slider and more. A row with a link says what it opens:

| Link type | What it is |
|---|---|
| 0 internal, 9 internal (made fresh) | another screen, by id |
| 1 selection, 15 selection with confirmation | one of several choices, by index |
| 2 time | a duration in seconds |
| 3 time of day | seconds after midnight |
| 4 float, 5 integer | a number within min..max, with a step (and decimals for a float) |
| 6 external, 7 device only, 12 Connect IQ, 14 internal app | a phone app page, or set on the watch only |
| 8 integer input, 10 date, 11 multi-selection, 13 height | other pickers |

**Value encoding:**
- Floats are protobuf `float` (fixed32).
- Integer values and IntegerValue changes are plain `uint32` varints, not zigzag.

## What goarmin changes

**Version 1 changes these:**
- toggles;
- single selections;
- time, time-of-day, integer and float pickers within their bounds.

**Shown but never sent** (`smart.SettingsRow.Editable`, `Check`):
- action rows and menu items (Sync, Manage Device Priority, Remove Device);
- rows and choices that ask for confirmation;
- links to phone pages and settings the watch keeps to itself;
- reorder, edit-text, multi-selection and slider rows;
- rows the watch shows disabled or hides.

So no reset or removal starts from goarmin. The sync node checks every change against the row as
the watch describes it at that moment, before it sends anything. The server and the dashboard
check as well.

## What the Fenix 8 sent

- **The home screen** (36352, "Settings") has 34 rows: headers, and internal links such as
  Sound & Vibe (16779041), Connectivity (131575) and System (1901).
- **Its menu** has Sync, Manage Device Priority and Remove Device. The watch flags none of them as
  destructive, so goarmin never runs a menu item, whatever the flag says.
- **Sound & Vibe** has toggles and selections whose values decode.
- **Changing a toggle works:** Button Tones (16779041 row 4) went on and back off. Both changes had
  status 0, and the screen read afterwards showed each new state.
- **Screen 36357** (ALARM_SETTINGS in Gadgetbridge's list) does not exist on this watch: the
  composition answers status 2. Its alarms are reached through the menus.

## How goarmin runs it

- **One link per watch:** the sync node opens a Bluetooth link for the watch's settings with the
  first read (about 10 s) and keeps it while calls come.
  - The link holds the watch's Bluetooth lane, so syncs skip it meanwhile.
  - It closes a minute after the last call, and after 10 minutes in all.
- **A busy watch:** while a sync, a live view or pairing holds Bluetooth, a settings call answers
  409 with who holds it.
- **The API:**
  - `GET /api/devices/{id}/settings/{screen}` reads a screen (`home` is the root);
  - `POST /api/devices/{id}/settings/{screen}/rows/{row}` changes a row
    ([api.md](../api.md)).
- **MCP:** `get_watch_settings` and `change_watch_setting` ([mcp.md](../mcp.md)).
- **The probe:** `hack/settingsprobe` reads a screen, or every screen one level down with
  `-open`, without the sync node. `-toggle SCREEN:ROW` flips a toggle and flips it back.
