// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

import { useDevicePrivacy } from '../../api/hooks/devices'
import type { Device, DevicePrivacy } from '../../api/types'
import { ago } from '../../lib/format'

type State = 'ok' | 'open' | 'unknown'

interface Check {
  title: string
  state: State
  text: string
}

const stateWord: Record<State, string> = { ok: 'done', open: 'open', unknown: 'not known yet' }
const stateMark: Record<State, string> = { ok: '✓', open: '!', unknown: '?' }
const stateColor: Record<State, string> = { ok: 'text-lime', open: 'text-amber', unknown: 'text-faint' }

const plural = (n: number, one: string, many: string) => `${n} ${n === 1 ? one : many}`

/** checks weighs what keeps the watch's data from Garmin, where goarmin can see it. */
export function checks(d: Device, p: DevicePrivacy | undefined): Check[] {
  const on = d.after_fetch === 'archive_delete'
  const out: Check[] = [{
    title: 'Files leave the watch once goarmin has them',
    state: on ? 'ok' : 'open',
    text: on ? 'After fetching: marked as synced, activities deleted. The watch deletes its health files itself.'
      : d.after_fetch === 'archive' ? 'Now: marked as synced. Health files go, activities stay on the watch.'
        : 'Now: kept on the watch, so another app can still sync every file.',
  }]
  out.push(d.delete_support === 'yes'
    ? { title: 'The watch deletes files for goarmin', state: 'ok', text: 'It has deleted files when goarmin asked.' }
    : d.delete_support === 'no'
      ? { title: 'The watch deletes files for goarmin', state: 'open', text: 'This watch refused to delete a file, so its activities stay on it. Health files still go once they are marked as synced.' }
      : { title: 'The watch deletes files for goarmin', state: 'unknown', text: 'Not known yet: the first delete shows it.' })
  if (!p) return out

  const f = p.last_fetch
  const marked: Check = { title: 'goarmin marks what it fetched as synced', state: 'unknown', text: 'No sync has fetched files yet.' }
  if (f && d.after_fetch === 'keep') {
    Object.assign(marked, { state: 'open', text: 'Nothing is marked while the watch keeps its files.' })
  } else if (f && f.archived > 0) {
    Object.assign(marked, {
      state: 'ok',
      text: `The last sync that fetched files (${ago(f.at)}) marked ${f.archived} of ${f.pulled} as synced${f.deleted ? ` and deleted ${f.deleted}` : ''}.`,
    })
  } else if (f) {
    Object.assign(marked, {
      state: 'open',
      text: `The last sync that fetched files (${ago(f.at)}) marked none of its ${f.pulled} as synced. If it ran after you turned this on, check that the sync computer is not started with -no-archive.`,
    })
  }
  out.push(marked)

  out.push(p.recovered
    ? {
      title: 'Garmin Connect does not sync this watch first',
      state: 'open',
      text: `goarmin recovered ${plural(p.recovered.count, 'activity', 'activities')} that another app had synced first (${ago(p.recovered.at)}); health files from then went to that app. Turn off Garmin Connect's background sync, or remove the watch from the phone.`,
    }
    : {
      title: 'Garmin Connect does not sync this watch first',
      state: 'ok',
      text: 'No sign of it in the syncs. Only activities leave a trace; health files another app takes do not.',
    })

  const w = p.wifi
  const wifi: Check = { title: 'The watch does not upload over Wi-Fi by itself', state: 'unknown', text: "Not known yet: it comes with the watch's settings file, which the watch sends after a settings change." }
  if (w && w.enabled === false) {
    Object.assign(wifi, {
      state: 'ok',
      text: `Wi-Fi is off on the watch (settings sent ${ago(w.recorded_at)}).${w.auto_upload ? ' If you turn it on, the watch uploads to Garmin by itself.' : ''}`,
    })
  } else if (w && w.auto_upload === false) {
    Object.assign(wifi, { state: 'ok', text: 'The watch does not upload over Wi-Fi by itself.' })
  } else if (w && w.enabled === true) {
    Object.assign(wifi, { state: 'open', text: "The watch uploads to Garmin over Wi-Fi by itself. Turn Wi-Fi or its automatic upload off in the watch's Wi-Fi settings." })
  }
  out.push(wifi)
  return out
}

/** PrivacyCard is a watch's "Maximum privacy" switch and its checklist: once goarmin has stored a
 * file, the watch deletes it, so Garmin Connect finds nothing left to take; the list shows what
 * else decides it. The switch opens the same confirmation as choosing it under After fetching. */
export function PrivacyCard({ d, onTurnOn }: { d: Device; onTurnOn: () => void }) {
  const p = useDevicePrivacy(d.id).data
  const on = d.after_fetch === 'archive_delete'
  return (
    <section className="card p-5" aria-labelledby="privacy-title">
      <div className="flex flex-wrap items-start gap-3">
        <div className="min-w-[240px] flex-1">
          <h2 id="privacy-title" className="caps m-0">Maximum privacy</h2>
          <p className="m-0 mt-1 text-[13px] text-muted">
            Keeps this watch's data away from Garmin: once goarmin has stored a file, the watch deletes it, so Garmin Connect finds
            nothing left to take. The list shows what else decides it.
          </p>
        </div>
        {on
          ? <span className="rounded-full border border-lime-dim bg-lime-fill px-3 py-1.5 text-[13px] text-lime">On</span>
          : <button type="button" onClick={onTurnOn}
            className="rounded-full border border-border px-4 py-2 text-[14px] hover:border-lime hover:text-lime">Turn on maximum privacy</button>}
      </div>
      <ul aria-label="Privacy checklist" className="m-0 mt-4 grid list-none gap-2 p-0">
        {checks(d, p).map((c) => (
          <li key={c.title} className="flex gap-3 rounded-xl border border-border px-4 py-3">
            <span aria-hidden="true" className={`num w-4 shrink-0 text-center text-[15px] ${stateColor[c.state]}`}>{stateMark[c.state]}</span>
            <div>
              <p className="m-0 text-[14px] text-text">{c.title}<span className="sr-only">: {stateWord[c.state]}</span></p>
              <p className="m-0 mt-0.5 text-[13px] text-muted">{c.text}</p>
            </div>
          </li>
        ))}
      </ul>
    </section>
  )
}
