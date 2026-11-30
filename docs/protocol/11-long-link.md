# 11 - A link held open ("Stay connected")

How goarmin keeps one Bluetooth link to a watch open for hours instead of connecting every 30
minutes, what the watch does on such a link, and what is still to be measured. Back to the
[index](README.md).

**Sources:**
- Garmin Connect captures of 2026-11-07 and 2026-11-09 (`~/goarmin-captures`, outside the
  repository), read with `btmon` and goarmin's snoop decoder.
- Gadgetbridge `eb3550358d`: `GarminSupport.java`, `FileSyncServiceHandler.kt`,
  `messages/SynchronizationMessage.java`, `BtLEQueue.java`.

## Why
- **The watch expects a phone that stays connected.** Its Calendar glance says "Reconnect to
  phone to refresh data" whenever no host is connected. On firmware 23.40 it asks for the
  calendar only when a link opens ([10](10-calendar.md)).
- **What the watch starts itself only reaches a host that is there:** its Sync control,
  notifications, music control, find-my-phone.

## The keep-alive
- **Garmin Connect registers the Multi-Link KEEP_ALIVE service (22)** at connect. Handles were
  0x31, 0x34 and 0x69 in the three captures.
  - About 0.4 s later the watch sends `<handle> 02 00`.
  - After that it sends `<handle> 00 <counter>`, counting up, each one 25.0 s after its last
    transmission on GFDI, a live service or a file pipe.
  - The host never writes on that handle. GFDI has no keep-alive of its own.
- **goarmin** registers it on a held link (`watch.Options.KeepAlive`) and counts what arrives.
  - `Conn.LastHeard` is when anything at all last arrived (`multilink.Mux.LastReceive`).
  - A held link that hears nothing for three periods (75 s) counts as gone
    (`syncnode.StaleAfter`) and is closed. The keeper then connects again.
  - Without this, an idle link that died quietly would never be noticed: MLR only retransmits
    unacknowledged data.

## Connection intervals
The watch sets them itself, through L2CAP connection parameter requests:

| | Interval | Peripheral latency | Supervision timeout |
|---|---|---|---|
| Active | 30-45 ms | 0 | 4 s |
| Idle, about 10 s after activity | 75-90 ms | 4 | 4 s |

With latency 4 an idle watch wakes only about every 450 ms. During a large push it never went
idle.

## What the watch does to ask for a sync
| Message | Seen from a Fenix 8 | goarmin on a held link |
|---|---|---|
| GFDI SYNCHRONIZATION 5037 (type 0 manual, 1 automatic; a category bit mask) | never, in any capture or goarmin trace | ACK, trigger `sync_request` |
| FileAccess SyncButtonNotification (43/22) | never captured (nobody pressed Sync) | KEPT, trigger `sync_button` |
| WellnessThresholdMet (47/5), after the host's feature request | never | KEPT, trigger `wellness` |
| ItemAddedNotification (43/12) | only right after a host's wellness cut or push | KEPT; with no sync running, trigger `item_added` |

- **Garmin Connect drives every sync itself:** on connect, when the app comes to the foreground
  (HOST_DID_ENTER_FOREGROUND, sent twice), and when its dashboard opens. Each time it sends a
  wellness cut, then a listing, then the pulls.
- **Too-close cuts are refused:** a cut only seconds after the previous one is answered IGNORED.
  So goarmin keeps at least 2 minutes between the passes the watch's triggers start
  (`nodehub.MinPassGap`).

## How goarmin holds the link
- **The switch:** per watch, "Stay connected" (`devices.stay_connected`, off by default). It
  reaches a sync node with its hello (`WatchConfig.StayConnected`).
- **The keeper** (`internal/nodehub/keeper.go`) holds the link (`syncnode.Hold`) and runs over
  it:
  - a sync pass at connect, then on the schedule, on Sync now, and on the watch's triggers;
  - live views and settings sessions;
  - the watch's own requests: time, calendar, web requests.
- **One FileAccess engine per link:** the watch spells out a data type's name only the first
  time it uses its key on a connection, so the engine and its key table live as long as the
  link (`syncnode.Held.Pass`).
- **The lane:** a pass takes the Bluetooth lane like a sync; the open link does not. Other
  watches' syncs and pairing still interleave, and Bluetooth counts as free while the link
  idles.
- **The calendar:** when a pass brings a changed calendar, the keeper closes the link and opens
  it again at once, because the watch asks for the calendar only when a link opens.
- **Reconnect:** when the link goes, the keeper waits 30 s, then 1, 2, 4 minutes and so on, up
  to 10 minutes. Not in range shows as away, as with scheduled syncs.
- **Garmin Connect:** while a host holds the watch, the watch stops advertising, so the phone's
  Garmin Connect cannot connect meanwhile.

## Still to measure on the watch
- Whether the Fenix 8 drops an idle goarmin link, with or without KEEP_ALIVE.
- What its Sync control sends to goarmin (5037, 43/22, or nothing).
- Whether WellnessThresholdMet ever comes on a link held for hours.
- Whether a held link clears "Reconnect to phone" in the Calendar glance, and whether the watch
  asks for the calendar again later on a long link.
- The battery cost over a day, against a day with the switch off.
- Reconnect after out of range, and after the laptop's suspend.
