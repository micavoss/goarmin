# The data goarmin reads

What goarmin takes from a watch's FIT files and from a Garmin Connect export, where each piece
shows up, and the rules it uses when two sources describe the same thing. How files arrive is
in [architecture.md](architecture.md).

Every stored file stays readable even where no table uses it yet: **Devices › Files** opens any
FIT file in the inspector, with every message and field named after the FIT profile (the
official one plus the community's names for undocumented messages, `pkg/fitprofile`).

## FIT files from the watch

FIT files have a type in their header. goarmin reads these:

| FIT type | File | What goarmin takes | Shown in |
|---|---|---|---|
| 4 | Activity | Sessions (one activity each, multisport split), laps, the 1-second track, time in zones, training effects, the workout it followed | Training › Activities, Calendar |
| 20 | Activity summary | Sessions without a track (activities another device recorded) | Training › Activities |
| 32 | Monitoring | Heart rate, steps, distance, calories, active time, intensity minutes, ascent, stress, Body Battery, respiration, SpO2 | Health, At a glance |
| 49 | Sleep | The night's stages (end-marked levels), scores, the sleep insight | Health › Sleep |
| 68 | HRV status | Overnight 5-minute HRV, last night, the balanced range | Health › HRV |
| 72 | Daily health | Each night's summary (about 100 nights back), 28 nights of HRV, naps, daily altitude, max and minimum heart rate | Health › Sleep, HRV |
| 44 | Metrics | VO2 max, training readiness, acute and chronic load, training status, race predictions, endurance and hill score, recovery time, thresholds, acclimation | Training › Performance |
| 77 | Garmin Coach | The suggested workout for each day | Training › Coach |
| 9 | Weight | Weigh-ins from a scale: weight, body fat, water, bone and muscle mass, BMI, metabolic age | Health › Body |
| 73 | Skin temperature | Overnight deviation from the baseline, raw and per night | Health › Body |
| 79 | Sleep disruption | Disruption periods and the night's severity | Health › Sleep |
| 61 | ECG | Recordings with the watch's classification, heart rate, RMSSD and the waveform | Health › Heart |
| 74 | Physiology backup | VO2 max, lactate threshold, FTP, max heart rate snapshots | Training › Performance |
| 2 | Settings | Clock, units, resting heart rate, sleep window, step lengths, zones, bikes | Devices › a watch › Settings |
| 3 | Sport profiles | Each profile's heart rate zones | Zones in activities |
| 5 | Workouts | Steps, repeats, targets, exercises (category and number, which pick each exercise's [3D figure](figures.md)) | Training › Workouts |
| 6 | Courses | Track, course points, laps | Training › Courses |
| 10 | Totals | Lifetime time, distance, calories and sessions per sport | Activities, Performance |
| 11 | Goals | Step, floor and intensity goals | Preferences defaults |
| 29 | Records | Personal records | Training › Records |
| 87 | Gear | Shoes and bikes | Training › Gear |
| 37 | Golf clubs | Clubs | Account data |
| 41 | Settings change log | Which setting changed when, named | Devices › a watch |
| 58 | Device data | Solar charging | Devices › a watch |
| 1, 33 | Device, multisport | Kept as documents | Devices › a watch |

The daily-health and monitoring readers are message-driven: they read the messages they know in
whichever file carries them. A physiology message inside an activity file counts too.

## The Garmin Connect export

Garmin's data export is a zip of zips. goarmin recognises it by its `DI_CONNECT/` folder and:

- **stores every FIT file** inside (usually the bulk: years of uploads from every device) and
  ingests it like a watch's own file;
- **keeps every other file** (JSON, CSV, GPX, images) as a raw file and reads the ones it knows:

| Export files | Become |
|---|---|
| Daily summaries (UDS) | Steps, distance, calories, floors, intensity minutes, heart rate, stress, Body Battery, respiration per day; a day summary where the watch's own files are missing |
| Sleep data | Night parts (merged with the watch's nights) and naps |
| Training readiness, acute load, training history, max met (VO2 max), race predictions, endurance, hill score, heat and altitude acclimation, running tolerance, cycling ability | Daily values for Training › Performance |
| Health status | Garmin's verdict on the overnight metrics against their baselines (Health › HRV); nights without it are computed from the watch (Health status, below) |
| Biometrics, fitness age, nutrition | Weigh-ins (where the scale's files lack them), VO2 max, thresholds, fitness age, calorie goal |
| Hydration | Drinks per day (Health › Body) |
| Health snapshots | Snapshot summaries |
| Summarized activities | Extra fields on the watch's activities, or activities of their own until a FIT file replaces them |
| Gear, personal records, ECG | Training › Gear and Records; ECGs the watch's files lack |
| Workouts | The account's Garmin Connect workouts in the workout library (Training › Workouts): sports as a watch writes them, steps flattened, exercises by their FIT numbers |
| Profile, settings, goals, workouts, courses, golf clubs, device registrations, orders, consents, social data, Connect IQ, LiveTrack, inReach, media | Account documents (Settings › Account data) |

## When two sources disagree

- **The watch wins.** A day's value from a watch's FIT file outranks the export's JSON value for
  the same day (`daily_values.rank`: FIT 2, export 1; then the newer one). JSON fills only what
  FIT lacks.
- **Copies collapse.** The same FIT file arriving over Bluetooth, from USB and inside the export
  is stored once (sha256, then FIT identity).
- **One night per sleep.** Several files describe the same night: the sleep file with stages,
  the daily-health summary, the export's JSON. Each is kept as a part; parts that overlap are
  one night.

```mermaid
flowchart LR
  s49["Sleep file (49):<br/>stages"] --> parts[("sleep_parts")]
  s72["Daily health (72):<br/>summary, scores"] --> parts
  sjs["Export JSON:<br/>sleepData"] --> parts
  parts --> merge{"overlap?"}
  merge --> night["One night:<br/>times and stages from 49,<br/>else 72, else JSON;<br/>scores, lowest HR, Body Battery<br/>from whichever has them"]
```

## Health status

The health status (Health › HRV) needs no Garmin. For every night, each of five metrics is set
against the personal baseline:

| Metric | The night's value, from the watch |
|---|---|
| `hr` | the mean heart rate during the night's sleep |
| `hrv` | the watch's nightly HRV (`hrv_nightly`), else the mean of its 5-minute HRV values |
| `respiration` | the mean breathing rate during the sleep |
| `skin_temp_c` | the watch's nightly deviation from its skin temperature baseline |
| `spo2` | the mean SpO2 during the sleep, when pulse ox ran at night |

- **The night** is the longest sleep that ended that day (the day you woke up).
- **The baseline** is the nights with a value among the 90 days before. It needs at least 17 of
  them; until then the status is `onboarding`.
- **The range** is the mean ± k standard deviations of those nights, rounded as the value is
  shown. k is 2 for heart rate, 1.75 for HRV, 2.25 for breathing and skin temperature, and 2 for
  SpO2. The value below the range is `below`, above it `above`, else `in_range`.
- **An imported Garmin Connect export wins for its nights.** Its rows are Garmin's own verdict
  and are shown as they are (`source: export`); every other night is computed
  (`source: goarmin`). Unlike the daily values, where the watch wins, the export keeps the
  nights it covers, because Garmin saw files that may never have reached goarmin.

The rule was fitted against 362 nights of a Garmin export. On the nights where goarmin had the
watch's data, it gave Garmin's verdict on 98.0% (heart rate), 98.2% (HRV), 99.7% (breathing) and
99.4% (skin temperature) of them. SpO2 is not checked: that export never rated it.

## Routes

A planned route is goarmin's own course: points (with altitude where a GPX or an activity had
it) and marks, kept in `routes`, apart from the courses read off a watch (`courses`).
- **The file:** `fitwatch.EncodeCourse` writes it as Gadgetbridge writes a GPX route: file_id
  type course, the course's name and sport, one lap with the totals, the timer start, a record
  per point (a time at the sport's pace, so the watch's virtual partner has one), the timer stop
  last, then the marks as course points.
- **Sending:** `route_targets` switches a route on per watch. The outbox adds the route's course
  (`FIT_TYPE_6`, pushed over FileAccess, announced) when the watch has not taken its current
  bytes yet. The serial and time come from the route's id and last change, so the same version
  is the same file and an edit is a new course. The push lands in `watch_sends` (entry key the
  route's id, reason `route`).
- **The Fenix 8** takes courses this way: a test course was accepted and announced on
  2026-11-27 (`hack/courseprobe`).

## Calendars

The user's own calendars, read over CalDAV (`internal/calfeed`), for goarmin's Calendar page and
the watch ([protocol/10](protocol/10-calendar.md)).
- **`calendar_accounts`:** a CalDAV address, a user name and the app password, sealed with
  AES-256-GCM under the key file `secret.key` in the data directory (`internal/sealed`, made at
  first use). `goarmin backup` leaves `secret.key` out, so a backup carries no
  usable password. After a restore on another computer the account says to enter the password
  again.
- **`calendar_sources`:** the calendars an account holds, found by CalDAV discovery
  (current-user-principal, calendar-home-set, the calendars holding events), each with its name,
  colour and a switch. A calendar gone from the account is dropped with its events.
- **`calendar_events`:** each calendar's occurrences from 92 days back to 92 days ahead, replaced
  at every fetch.
  - Timed ones are kept by instant, all-day ones by local date (end exclusive).
  - Recurring events are expanded (RRULE, RDATE, EXDATE, lists of dates included); an instance
    changed on its own (RECURRENCE-ID) replaces its occurrence.
  - Cancelled events are left out.
  - A TZID Go does not know (Outlook's "W. Europe Standard Time") falls back to the user's zone,
    as do floating times.
- **The refresher** runs in `goarmin serve`: every 15 minutes, and at once when an account is
  added or changed. A calendar that fails keeps its last events; the account keeps the error.
- **Writing back** (`calfeed/write.go`): each occurrence keeps the object it came from (`href`,
  `etag`), whether that object holds a series (`recurring`), and each calendar whether the
  server lets the user write to it (`read_only`, from its privilege set).
  - A new event is a new object, `<calendar>/<uuid>.ics` with that uuid as its UID, PUT with
    `If-None-Match: *`; timed events in UTC, all-day ones as dates.
  - A change fetches the object, checks its ETag against the one goarmin last saw, sets only the
    fields edited (goarmin keeps texts shortened, so it never writes back what it did not edit),
    keeps an existing TZID when Go knows the zone, counts SEQUENCE up and PUTs with `If-Match`.
    A delete uses `If-Match` too. A mismatch either way (412) is a conflict: nothing is
    overwritten, and the calendar is fetched again.
  - Objects with a series or moved instances are not written.

## The workout library

Training › Workouts lists every workout goarmin keeps, once each, whether a watch has it now
or not:

- **Versions.** A watch's workout file and Garmin Connect's list (from the export) can hold the
  same workout. Versions with the same name (case and spacing aside) and sport are one workout;
  the page shows a watch's version, which is what the watch runs, and says where the others came
  from.
- **The Connect format.** Connect's step types become intensities (interval → active), its
  repeat groups become a watch's repeat steps, its exercise names their FIT numbers. Checked on
  a real export: the seven workouts that were also on the Fenix 8 come out step for step the
  same as the watch's files. An AMRAP (Connect's "iterations" in milliseconds) becomes a repeat
  for a time.
- **On the watch or not.** At the end of each sync the watch lists every workout it keeps
  (synced or not, read-only), and the server records the list per watch. A workout is *on* a
  watch while it is listed, and *removed* once it no longer is (deleted on the watch, or by
  Garmin Connect). A workout file is stored under its item's id (`<uid>.fit`), so a listed item
  finds its workout; the same bytes sent to the watch again under a new item find it too.
- **Sent to a watch.** A workout switched on for a watch goes to it at the next sync, pushed as
  Garmin Connect does ([protocol 08](protocol/08-workout-transfer.md)): a watch's own file as
  its bytes, a rename or Garmin Connect's version written as a workout file (a description over
  FIT's 255 bytes is cut). The watch names the new item, so the library shows the workout on it
  at once; the next sync pulls the file back, the same bytes. `workout_targets` holds the
  switches, `watch_sends` what was sent and the watch's answer.
- **Built in goarmin.** The builder writes workout files exactly as Garmin Connect does: each
  of the 30 Garmin Connect workout files on the Fenix 8, read and written again, says the same
  message by message (protocol 08). What a file holds beyond the FIT profile (the stated total,
  field 16, the software version, the titles' order) is kept in `workouts.extra`, so an edited
  original keeps it. A changed workout states its own total: the timed steps and 3 s a
  repetition.
- **Renamed in goarmin.** A rename (or a new description) is goarmin's own version of the
  workout (origin `goarmin`, no file), one per workout, shown in place of the others; the
  originals stay, and *Back to the original* drops the rename. The workout stays one entry
  (`workouts.entry_key`), also when the watch later hands back a file under the new name.

## Time and days

- All times are stored as Unix seconds (UTC).
- **A day is the wearer's day.** The watch writes its own UTC offset into its files
  (`tz_offsets`); day boundaries, "today" and the daily totals follow it, across travel and
  daylight saving. The account's time zone setting is optional; the watch's clock replies use
  it when it is set.
- **Running totals** (steps, distance, calories, ascent) count from local midnight. A total
  stamped exactly at midnight closes the day before.
- **Floors** are the day's ascent and descent in whole floors of 10 ft (3.048 m), rounded down,
  as the watch counts them. The floors goal is a day's own goal where a Garmin Connect export
  gives one (`userFloorsAscendedGoal`); otherwise it is the watch's ascent goal from its goals
  file (kept in metres: 30 m is 10 floors).

## What the watch does not send

Some values exist only on Garmin's servers or in the phone app (hydration logged in the app,
nutrition, challenges, social data). goarmin shows them when they come in an export and doesn't
pretend to have them otherwise.
