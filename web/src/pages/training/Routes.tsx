// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

import { FilePlus2, Upload } from 'lucide-react'
import { useRef, useState } from 'react'
import { Link, useNavigate } from 'react-router-dom'
import { errorText } from '../../api/client'
import { useMe } from '../../api/hooks/auth'
import { useDevices } from '../../api/hooks/data'
import { useImportRoute, useRoutes } from '../../api/hooks/routes'
import type { Device, PlannedRoute, RouteSport, RouteWatch } from '../../api/types'
import { HeaderActions } from '../../app/section/HeaderSlot'
import { sportIcon } from '../../glance/cards/sport'
import { deviceName, isWatch } from '../../lib/devices'
import { ago, distance, elevation } from '../../lib/format'
import { RouteSvg } from '../../map/RouteSvg'
import { useToast } from '../../ui/Toast'
import { Loaded } from '../health/parts'

/** routeSportWords names a route's sport. */
export const routeSportWords: Record<RouteSport, string> = {
  hiking: 'Hiking', walking: 'Walking', running: 'Running', trail_running: 'Trail running', cycling: 'Cycling', mountain_biking: 'Mountain biking',
}

/** watchStateWords says where a route stands on a watch. */
export function watchStateWords(w: RouteWatch): string {
  switch (w.state) {
    case 'waiting':
      return 'goes to the watch at the next sync'
    case 'on_watch':
      return `on the watch${w.at ? ` (${ago(w.at)})` : ''}`
    case 'older_on_watch':
      return 'an older version is on the watch'
    case 'refused':
      return `the watch refused it${w.error ? `: ${w.error}` : ''}`
    case 'failed':
      return `sending failed${w.error ? `: ${w.error}` : ''}; tried again at the next sync`
  }
  return 'not sent'
}

function stateLine(r: PlannedRoute, devices: Device[]): string {
  const parts = r.watches.filter((w) => w.state !== 'none').map((w) => {
    const d = devices.find((x) => x.id === w.device_id)
    return `${d ? deviceName(d) : 'a watch'}: ${watchStateWords(w)}`
  })
  return parts.length ? parts.join(' · ') : 'not sent to a watch yet'
}

/** Routes lists the routes planned in goarmin, to send to a watch as courses. */
export default function Routes() {
  const q = useRoutes()
  const devices = useDevices().data ?? []
  const units = useMe().data?.units ?? 'metric'
  const nav = useNavigate()
  const toast = useToast()
  const imp = useImportRoute()
  const file = useRef<HTMLInputElement>(null)
  const [reading, setReading] = useState(false)

  const onFile = async (f: File | undefined) => {
    if (!f) return
    setReading(true)
    try {
      const r = await imp.mutateAsync({ gpx: await f.text(), sport: 'hiking' })
      nav(`/training/routes/${r.id}`)
    } catch (e) {
      toast({ tone: 'error', text: errorText(e) })
    } finally {
      setReading(false)
      if (file.current) file.current.value = ''
    }
  }

  return (
    <>
      <HeaderActions>
        <button type="button" onClick={() => file.current?.click()} disabled={reading}
          className="flex items-center gap-2 rounded-full border border-border px-4 py-2 text-[14px] hover:border-lime hover:text-lime disabled:opacity-40">
          <Upload size={15} aria-hidden /> Import GPX
        </button>
        <Link to="/training/routes/new" className="flex items-center gap-2 rounded-full bg-lime px-4 py-2 text-[14px] font-medium text-bg">
          <FilePlus2 size={15} aria-hidden /> New route
        </Link>
      </HeaderActions>
      <input ref={file} type="file" accept=".gpx,application/gpx+xml" className="hidden" aria-label="GPX file" onChange={(e) => void onFile(e.target.files?.[0])} />
      <Loaded q={[q]}>
        {() => (q.data ?? []).length === 0 ? (
          <section className="card grid place-items-center px-6 py-12 text-center">
            <p className="m-0 font-display text-[22px] uppercase">No planned routes</p>
            <p className="m-0 mt-2 max-w-[520px] text-[14px] text-muted">
              Draw a route on the map, import a GPX file, or plan one from an activity. goarmin sends it to your watch as a course
              (Navigation › Courses).
            </p>
          </section>
        ) : (
          <ul className="m-0 grid list-none gap-4 p-0 sm:grid-cols-2 xl:grid-cols-3" aria-label="Planned routes">
            {q.data!.map((r) => {
              const Icon = sportIcon(r.sport.replace(/^trail_/, '').replace('mountain_biking', 'cycling'))
              return (
                <li key={r.id}>
                  <Link to={`/training/routes/${r.id}`} className="card card-hover group flex h-full flex-col overflow-hidden">
                    <div className="h-[150px] border-b border-border bg-bg2">
                      {r.polyline ? <RouteSvg polyline={r.polyline} width={420} height={150} label={`Route of ${r.name}`} className="h-full w-full" />
                        : <div className="grid h-full place-items-center text-faint"><Icon size={34} strokeWidth={1.25} aria-hidden /></div>}
                    </div>
                    <div className="flex flex-col gap-2 p-4">
                      <span className="truncate text-[15px] font-medium text-text">{r.name}</span>
                      <span className="font-mono text-[11px] text-faint">
                        {routeSportWords[r.sport]} · {distance(r.distance_m, units)} · +{elevation(r.ascent_m, units)}
                      </span>
                      <span className="text-[12px] text-muted">{stateLine(r, devices.filter(isWatch))}</span>
                    </div>
                  </Link>
                </li>
              )
            })}
          </ul>
        )}
      </Loaded>
    </>
  )
}
