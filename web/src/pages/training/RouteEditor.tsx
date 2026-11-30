// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

import { Download, Flag, MapPin, Repeat2, Trash2, Undo2 } from 'lucide-react'
import { useEffect, useMemo, useState } from 'react'
import { useNavigate, useParams } from 'react-router-dom'
import { errorText } from '../../api/client'
import { useMe } from '../../api/hooks/auth'
import { useDevices } from '../../api/hooks/data'
import { useDeleteRoute, useRoute, useRouteOnWatch, useSaveRoute } from '../../api/hooks/routes'
import type { PlannedRoute, RouteMark, RoutePoint, RouteSport } from '../../api/types'
import { HeaderActions, useSectionTitle } from '../../app/section/HeaderSlot'
import { deviceName, isWatch } from '../../lib/devices'
import { distance, elevation } from '../../lib/format'
import { maxHandles, RouteEditorMap } from '../../map/RouteEditorMap'
import { Notice, Skeleton } from '../../ui/kit'
import { Confirm } from '../../ui/Sheet'
import { useToast } from '../../ui/Toast'
import { fieldClass, Labelled } from './editor/fields'
import { LeaveGuard } from './editor/LeaveGuard'
import { routeSportWords, watchStateWords } from './Routes'

/** The mark types offered, with their words (the watch's own names for them). */
export const markTypes: [string, string][] = [
  ['generic', 'Point'], ['summit', 'Summit'], ['valley', 'Valley'], ['water', 'Water'], ['food', 'Food'], ['danger', 'Danger'],
  ['first_aid', 'First aid'], ['campsite', 'Campsite'], ['shelter', 'Shelter'], ['toilet', 'Toilet'], ['viewpoint', 'Viewpoint'],
  ['transport', 'Transport'], ['left', 'Turn left'], ['right', 'Turn right'], ['straight', 'Straight on'],
]

/** metres between two points (haversine), as the server measures a route. */
export function metres(a: RoutePoint, b: RoutePoint): number {
  const r = Math.PI / 180
  const dLat = (b.lat - a.lat) * r
  const dLon = (b.lon - a.lon) * r
  const h = Math.sin(dLat / 2) ** 2 + Math.cos(a.lat * r) * Math.cos(b.lat * r) * Math.sin(dLon / 2) ** 2
  return 2 * 6371008.8 * Math.asin(Math.min(1, Math.sqrt(h)))
}

interface Draft {
  name: string
  sport: RouteSport
  points: RoutePoint[]
  marks: RouteMark[]
}

const empty: Draft = { name: '', sport: 'hiking', points: [], marks: [] }

function draftOf(r: PlannedRoute): Draft {
  return { name: r.name, sport: r.sport, points: r.points ?? [], marks: r.marks ?? [] }
}

/** RouteEditor draws or changes a planned route and sends it to a watch. */
export default function RouteEditor() {
  const param = useParams().id
  const id = param && param !== 'new' ? Number(param) : 0
  const q = useRoute(id)
  if (id && q.isLoading) return <Skeleton className="h-[560px]" />
  if (id && !q.data) return <Notice>This route is not there (any more).</Notice>
  return <Editor key={id} route={q.data ?? null} />
}

function Editor({ route }: { route: PlannedRoute | null }) {
  const nav = useNavigate()
  const toast = useToast()
  const units = useMe().data?.units ?? 'metric'
  const watches = (useDevices().data ?? []).filter((d) => isWatch(d) && d.current)
  const save = useSaveRoute()
  const del = useDeleteRoute()
  const onWatch = useRouteOnWatch(route?.id ?? 0)
  const [d, setD] = useState<Draft>(route ? draftOf(route) : empty)
  const [past, setPast] = useState<Draft[]>([])
  const [mode, setMode] = useState<'draw' | 'mark'>('draw')
  const [asking, setAsking] = useState(false)
  // Where to go once a save or delete is through: set first, so the leave guard is off when the
  // navigation runs (as the workout editor does).
  const [leaveTo, setLeaveTo] = useState<{ path: string; replace: boolean } | null>(null)
  useSectionTitle(route ? route.name : 'New route')
  useEffect(() => {
    if (leaveTo) nav(leaveTo.path, { replace: leaveTo.replace })
  }, [leaveTo, nav])

  const saved = route ? draftOf(route) : empty
  const dirty = JSON.stringify(d) !== JSON.stringify(saved)
  useEffect(() => {
    if (route) setD(draftOf(route))
  }, [route])

  const change = (next: Draft) => {
    setPast((p) => [...p.slice(-99), d])
    setD(next)
  }
  const undo = () => {
    const prev = past[past.length - 1]
    if (!prev) return
    setPast((p) => p.slice(0, -1))
    setD(prev)
  }

  const stats = useMemo(() => {
    let dist = 0
    let up = 0
    for (let i = 1; i < d.points.length; i++) {
      dist += metres(d.points[i - 1], d.points[i])
      const a = d.points[i - 1].alt
      const b = d.points[i].alt
      if (a != null && b != null && b > a) up += b - a
    }
    return { dist, up }
  }, [d.points])

  const onSave = () =>
    save.mutate({ id: route?.id, route: { name: d.name.trim(), sport: d.sport, points: d.points, marks: d.marks } }, {
      onSuccess: (r) => {
        toast({ text: 'Route saved' })
        setPast([])
        if (!route) setLeaveTo({ path: `/training/routes/${r.id}`, replace: true })
      },
      onError: (e) => toast({ tone: 'error', text: errorText(e) }),
    })

  const setWatch = (device: number, on: boolean, name: string) =>
    onWatch.mutate({ device, on }, {
      onSuccess: () => toast({ text: on ? `The route goes to ${name} at its next sync` : `The route is no longer sent to ${name}` }),
      onError: (e) => toast({ tone: 'error', text: errorText(e) }),
    })

  const canSave = !!d.name.trim() && d.points.length >= 2 && dirty && !save.isPending
  return (
    <div className="grid gap-5">
      <HeaderActions>
        <button type="button" onClick={undo} disabled={!past.length} aria-label="Undo" title="Undo"
          className="grid h-9 w-9 place-items-center rounded-full text-muted hover:text-text disabled:opacity-40"><Undo2 size={16} /></button>
        <button type="button" onClick={onSave} disabled={!canSave}
          className="rounded-full bg-lime px-4 py-2 text-[14px] font-medium text-bg disabled:opacity-40">{route ? 'Save' : 'Save route'}</button>
      </HeaderActions>
      <LeaveGuard when={dirty && !leaveTo} text="Your changes to this route are not saved." />

      <div className="grid gap-5 lg:grid-cols-[minmax(0,1fr)_320px]">
        <section className="card overflow-hidden p-0">
          <div role="radiogroup" aria-label="What a click on the map does" className="flex flex-wrap items-center gap-2 border-b border-border p-3">
            <button type="button" role="radio" aria-checked={mode === 'draw'} onClick={() => setMode('draw')}
              className={`flex items-center gap-2 rounded-full border px-3 py-1.5 text-[13px] ${mode === 'draw' ? 'border-lime-dim bg-lime-fill text-lime' : 'border-border text-muted'}`}>
              <Flag size={14} aria-hidden /> Add points
            </button>
            <button type="button" role="radio" aria-checked={mode === 'mark'} onClick={() => setMode('mark')}
              className={`flex items-center gap-2 rounded-full border px-3 py-1.5 text-[13px] ${mode === 'mark' ? 'border-lime-dim bg-lime-fill text-lime' : 'border-border text-muted'}`}>
              <MapPin size={14} aria-hidden /> Add marks
            </button>
            <span className="mx-1 h-5 w-px bg-border" aria-hidden />
            <button type="button" onClick={() => change({ ...d, points: [...d.points].reverse() })} disabled={d.points.length < 2}
              className="flex items-center gap-2 rounded-full border border-border px-3 py-1.5 text-[13px] text-muted hover:text-text disabled:opacity-40">
              <Repeat2 size={14} aria-hidden /> Reverse
            </button>
            <button type="button" onClick={() => change({ ...d, points: [], marks: [] })} disabled={!d.points.length && !d.marks.length}
              className="flex items-center gap-2 rounded-full border border-border px-3 py-1.5 text-[13px] text-muted hover:text-text disabled:opacity-40">
              <Trash2 size={14} aria-hidden /> Clear
            </button>
          </div>
          <RouteEditorMap
            label={`Map of the route${d.name ? ` ${d.name}` : ''}`}
            points={d.points}
            marks={d.marks}
            mode={mode}
            onAddPoint={(p) => change({ ...d, points: [...d.points, p] })}
            onMovePoint={(i, p) => change({ ...d, points: d.points.map((x, k) => (k === i ? p : x)) })}
            onRemovePoint={(i) => change({ ...d, points: d.points.filter((_, k) => k !== i) })}
            onAddMark={(lat, lon) => change({ ...d, marks: [...d.marks, { type: 'generic', name: '', lat, lon }] })}
            onMoveMark={(i, lat, lon) => change({ ...d, marks: d.marks.map((m, k) => (k === i ? { ...m, lat, lon } : m)) })}
          />
          <p className="m-0 border-t border-border px-4 py-2 text-[12px] text-faint">
            {d.points.length > maxHandles
              ? 'A long route is drawn as a line: change its name, sport and marks here; its points come from the file or activity.'
              : 'Click along the way to add points; the watch follows straight lines between them. Drag a point to move it, double-click it to remove it. Ctrl and the wheel zoom.'}
          </p>
        </section>

        <aside className="grid content-start gap-5">
          <section className="card grid gap-4 p-5">
            <Labelled label="Name">
              {(fid) => <input id={fid} className={fieldClass} value={d.name} maxLength={40} placeholder="Where it goes"
                onChange={(e) => setD({ ...d, name: e.target.value })} />}
            </Labelled>
            <Labelled label="Sport">
              {(fid) => (
                <select id={fid} className={fieldClass} value={d.sport} onChange={(e) => change({ ...d, sport: e.target.value as RouteSport })}>
                  {(Object.keys(routeSportWords) as RouteSport[]).map((s) => <option key={s} value={s}>{routeSportWords[s]}</option>)}
                </select>
              )}
            </Labelled>
            <dl className="m-0 grid grid-cols-3 gap-2" aria-label="The route so far">
              <div><dt className="caps !text-[10px] !text-faint">Distance</dt><dd className="num m-0 mt-1 text-[18px]">{distance(stats.dist, units)}</dd></div>
              <div><dt className="caps !text-[10px] !text-faint">Climb</dt><dd className="num m-0 mt-1 text-[18px]">{d.points.some((p) => p.alt != null) ? `+${elevation(stats.up, units)}` : '–'}</dd></div>
              <div><dt className="caps !text-[10px] !text-faint">Points</dt><dd className="num m-0 mt-1 text-[18px]">{d.points.length}</dd></div>
            </dl>
          </section>

          {d.marks.length > 0 && (
            <section className="card grid gap-3 p-5" aria-label="Marks">
              <h2 className="caps m-0">Marks</h2>
              {d.marks.map((m, i) => (
                <div key={i} className="grid grid-cols-[20px_minmax(0,1fr)_auto] items-center gap-2">
                  <span className="num text-[12px] text-cyan">{i + 1}</span>
                  <div className="grid gap-1">
                    <select aria-label={`Mark ${i + 1}: type`} className={fieldClass} value={m.type}
                      onChange={(e) => change({ ...d, marks: d.marks.map((x, k) => (k === i ? { ...x, type: e.target.value } : x)) })}>
                      {markTypes.map(([v, w]) => <option key={v} value={v}>{w}</option>)}
                    </select>
                    <input aria-label={`Mark ${i + 1}: name`} className={fieldClass} value={m.name ?? ''} maxLength={30} placeholder="Name (optional)"
                      onChange={(e) => setD({ ...d, marks: d.marks.map((x, k) => (k === i ? { ...x, name: e.target.value } : x)) })} />
                  </div>
                  <button type="button" aria-label={`Remove mark ${i + 1}`} onClick={() => change({ ...d, marks: d.marks.filter((_, k) => k !== i) })}
                    className="grid h-8 w-8 place-items-center rounded-full text-muted hover:text-text"><Trash2 size={14} /></button>
                </div>
              ))}
            </section>
          )}

          {route && (
            <section className="card grid gap-3 p-5" aria-label="Send to a watch">
              <h2 className="caps m-0">On the watch</h2>
              {watches.length === 0 && <p className="m-0 text-[13px] text-muted">No watch of yours syncs with goarmin yet.</p>}
              {watches.map((w) => {
                const st = route.watches.find((x) => x.device_id === w.id)
                const on = !!st?.want
                const name = deviceName(w)
                return (
                  <div key={w.id} className="flex items-center gap-3">
                    <div className="min-w-0 flex-1">
                      <p className="m-0 truncate text-[14px] text-text">{name}</p>
                      <p className="m-0 text-[12px] text-muted">{st ? watchStateWords(st) : 'not sent'}</p>
                    </div>
                    <button type="button" role="switch" aria-checked={on} aria-label={`Send to ${name}`} disabled={dirty || onWatch.isPending}
                      title={dirty ? 'Save the route first' : undefined} onClick={() => setWatch(w.id, !on, name)}
                      className={`relative h-6 w-11 shrink-0 rounded-full transition-colors disabled:opacity-40 ${on ? 'bg-lime' : 'bg-track'}`}>
                      <span className={`absolute top-0.5 h-5 w-5 rounded-full transition-[left] ${on ? 'left-[22px] bg-bg' : 'left-0.5 bg-text'}`} />
                    </button>
                  </div>
                )
              })}
              <p className="m-0 text-[12px] text-faint">
                The watch lists it under Navigation › Courses. A changed route goes as a new course; the watch keeps the old one until you
                delete it there.
              </p>
            </section>
          )}

          {route && (
            <section className="card flex flex-wrap gap-2 p-5">
              <a href={`/api/routes/${route.id}/gpx`} download className="flex items-center gap-2 rounded-full border border-border px-4 py-2 text-[13px] hover:border-lime hover:text-lime">
                <Download size={14} aria-hidden /> GPX
              </a>
              <button type="button" onClick={() => setAsking(true)}
                className="flex items-center gap-2 rounded-full border border-border px-4 py-2 text-[13px] text-muted hover:border-red hover:text-red">
                <Trash2 size={14} aria-hidden /> Delete
              </button>
            </section>
          )}
        </aside>
      </div>

      {asking && route && (
        <Confirm title="Delete this route?" confirm="Delete the route" danger onClose={() => setAsking(false)}
          onConfirm={() => del.mutate(route.id, {
            onSuccess: () => {
              toast({ text: 'Route deleted' })
              setLeaveTo({ path: '/training/routes', replace: false })
            },
            onError: (e) => toast({ tone: 'error', text: errorText(e) }),
          })}>
          goarmin forgets the route. A course already on a watch stays there until you delete it on the watch.
        </Confirm>
      )}
    </div>
  )
}
