// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

/** offsetAt is tz's offset from UTC at the instant ms, in minutes ('' is the browser's zone). */
function offsetAt(ms: number, tz: string): number {
  if (!tz) return -new Date(ms).getTimezoneOffset()
  const parts = new Intl.DateTimeFormat('en-US', {
    timeZone: tz, hourCycle: 'h23', year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit',
  }).formatToParts(ms)
  const get = (t: string) => Number(parts.find((p) => p.type === t)?.value ?? 0)
  return Math.round((Date.UTC(get('year'), get('month') - 1, get('day'), get('hour'), get('minute'), get('second')) - ms) / 60000)
}

/** zonedUnix is the instant (Unix seconds) of the wall time day hh:mm in tz; on a DST change
 * the offset after it counts. */
export function zonedUnix(day: string, hhmm: string, tz: string): number {
  const [y, m, d] = day.split('-').map(Number)
  const [hh, mm] = hhmm.split(':').map(Number)
  const wall = Date.UTC(y, m - 1, d, hh, mm)
  let t = wall - offsetAt(wall, tz) * 60000
  const again = offsetAt(t, tz)
  if (wall - again * 60000 !== t) t = wall - again * 60000
  return Math.floor(t / 1000)
}

/** zonedParts is the day (YYYY-MM-DD) and the time (HH:MM) of an instant in tz. */
export function zonedParts(unix: number, tz: string): { day: string; time: string } {
  const ms = unix * 1000
  const local = new Date(ms + offsetAt(ms, tz) * 60000)
  const iso = local.toISOString()
  return { day: iso.slice(0, 10), time: iso.slice(11, 16) }
}
