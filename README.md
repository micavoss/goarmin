# goarmin

A self-hosted replacement for Garmin Connect. goarmin syncs your Garmin watch over Bluetooth on
Linux, imports your history from the watch on USB and from Garmin's data export, and keeps
everything on your own machine. It shows it all in a web dashboard, with an account for each
person in the household. No Garmin account, phone or cloud is needed.

![At a glance](docs/images/glance.png)

## What it does

- **Sync.** Add a watch from the browser (a pairing wizard with the watch's code). goarmin syncs
  it every 30 minutes and on request. For each watch you choose whether files stay on it for
  another app, or are marked as synced as Garmin Connect does.
- **Health.** Each by day, week, month and year:
  - sleep with stages, scores and naps;
  - HRV against its baseline, and the health status of the night (heart rate, HRV, breathing,
    skin temperature, SpO2 against your baseline), computed from the watch, no Garmin needed;
  - heart rate with ECG recordings;
  - stress and Body Battery, breathing, movement;
  - body: weigh-ins from a scale, skin temperature, hydration, fitness age.
- **Training.**
  - Activities with a map, linked charts, laps, splits and time in zones.
  - Performance over the years: VO2 max, training status, readiness, load, race predictions,
    endurance, hill score.
  - Garmin Coach's plan, a workout library (the watch's and Garmin Connect's workouts, and which
    are on each watch), courses, personal records, gear.
  - Planned routes: draw one on the map, import a GPX file or take a past activity, and goarmin
    sends it to the watch as a course to follow.
- **Calendar.** Every day with bars for what was recorded, a day view with its timeline and
  values, Garmin Coach's plan and your own planned workouts, ticked off when done.
  - Your own calendars over CalDAV (Nextcloud and others): their events beside the rest, and
    on the watch's calendar, which asks goarmin instead of Garmin Connect.
  - A 3D figure for every exercise a workout can name (1,846): View pose on a workout's steps,
    and a searchable catalogue under Training › Exercises.
- **Live.** Heart rate, stress, Body Battery, breathing, steps, calories and floors as the watch
  measures them.
- **Devices.** Watches, scales and every other device you had:
  - battery, the sync log, the files each brought, and an inspector that names every field of
    any FIT file;
  - the watch's own settings menus, read from the watch: change toggles, choices, times and
    numbers from the dashboard (actions and resets stay on the watch);
  - unpair a watch, hand it over to another account, or delete its data.
- **Import.** The Garmin Connect export (years of history in about a minute), a watch plugged in
  by USB (read-only, automatic), or any FIT files, folders and zips.
- **At a glance.** A board of cards you arrange yourself.
- **AI assistants.** goarmin speaks MCP: Claude or another assistant reads your data and, with
  a token that allows it, plans workouts, syncs a watch or changes settings for you. Tokens are
  made under Settings › MCP, read-only or with write access ([docs/mcp.md](docs/mcp.md)).
- **Accounts.** Passkeys or passwords, by invitation. Everyone sees only their own data; admins
  don't see other people's health data either.

| | |
|---|---|
| ![Sleep](docs/images/sleep.png) | ![An activity](docs/images/activity.png) |
| ![Performance](docs/images/performance.png) | ![Exercise figures](docs/images/exercises.png) |

*Screenshots show made-up data.*

## Privacy

- Your data stays in one directory (`~/.local/share/goarmin`): a SQLite database and the raw
  files, from which everything else can be rebuilt.
- The dashboard loads everything from goarmin itself and makes no requests to third parties.
- goarmin's only outside requests are for map tiles and your own CalDAV calendars, and only if
  you configure them.
- When the watch asks for its position, goarmin answers that location services are off.
- **Maximum privacy** (a watch's Settings) for anyone who keeps Garmin Connect on the phone: once
  goarmin has stored a file, the watch deletes it, so Garmin Connect finds nothing left to take. A
  checklist shows what goarmin cannot switch for you: Garmin Connect syncing first, and the
  watch's own uploads over Wi-Fi.

## Quick start

On a Linux computer with Bluetooth, near the watch:

```sh
git clone https://github.com/micavoss/goarmin.git && cd goarmin
make web-deps    # once: the dashboard's npm packages
make start       # build and start on http://localhost:8642
make logs        # the first start prints the link that creates your account
```

Then **Devices › Add a watch**, and **Devices › Import** for your Garmin Connect export. The
full walk-through is [docs/getting-started.md](docs/getting-started.md).

**In Docker:** `docker/` runs the server in a container, on a private network or behind a reverse proxy with HTTPS. See
[docker/README.md](docker/README.md). The sync role stays on the computer the watch is paired
with.

## Supported watches

goarmin is developed and tested with a **Garmin Fenix 8** on BlueZ 5.87. Other recent Garmin
watches that sync the same way (Garmin's FileAccess sync) are likely to work but are untested.
Reports are welcome. Imports read FIT files from any Garmin device, so older watches and
scales show up through the export.

## Documentation

| | |
|---|---|
| [Getting started](docs/getting-started.md) | Install, first account, add your watch, import your history |
| [User guide](docs/user-guide.md) | The dashboard, page by page |
| [Running goarmin](docs/running.md) | One computer or a server, Docker, HTTPS, backups, updates, settings |
| [Architecture](docs/architecture.md) | How the sync, imports and storage work |
| [The data](docs/data.md) | What goarmin reads from FIT files and the export, and which source wins |
| [Development](docs/development.md) | Build, test, change the code |
| [API](docs/api.md) | The HTTP API |
| [MCP](docs/mcp.md) | Connect an AI assistant |
| [Protocol notes](docs/protocol/README.md) | How a Garmin watch talks over Bluetooth |

## Status

goarmin is young and used daily by its author. The server can run anywhere (Docker) while a
**sync node** on the computer near the watch syncs it and hands the files over
(`make node-start`). Planned next is an optional bridge to Garmin for satellite data and
firmware.

goarmin was written from scratch. Gadgetbridge's open-source Garmin support and a capture of
Garmin Connect served as protocol references; none of Gadgetbridge's code is in goarmin.

Garmin, Fenix and Garmin Connect are trademarks of Garmin Ltd. goarmin is not affiliated with
or endorsed by Garmin.

## License

ISC, see [LICENSE](LICENSE).

The exercise figures use a body from Blender Studio's *Human Base Meshes* (CC0) and are drawn
with three.js (MIT). The MCP server uses the official Go SDK, `modelcontextprotocol/go-sdk`
(Apache-2.0, MIT). Security issues: see [SECURITY.md](SECURITY.md).

## Disclaimer

**Use at your own risk.** goarmin is provided "as is", without warranty of any kind, express or
implied. The authors and contributors accept no liability for any damage or loss arising from its
use or from the inability to use it, including inaccurate, incomplete or lost data.

**No medical advice.** goarmin is not a medical device. It shows what your devices recorded, as it
reads their files; the accuracy and completeness of the data and of the values derived from it
are not guaranteed. Do not base medical, health or training decisions on it; consult a physician.

**Exercise figures.** The exercise figures are simplified visualizations of each movement, without
equipment. This visualization is for illustrative purposes only; accuracy is not guaranteed.
Please consult a professional instructor. Exercise at your own risk.
