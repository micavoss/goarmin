// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

import { useState, type FormEvent } from 'react'
import { ApiError, errorText } from '../../api/client'
import { useCalendarEventActions } from '../../api/hooks/calendar'
import type { CalendarEventBody, CalendarEventItem, CalendarSource } from '../../api/types'
import { addDays } from '../../lib/period'
import { zonedParts, zonedUnix } from '../../lib/zone'
import { Notice, Switch } from '../../ui/kit'
import { Sheet } from '../../ui/Sheet'
import { useToast } from '../../ui/Toast'

const field = 'field font-sans text-[15px] normal-case tracking-normal text-text'

interface Form {
  source: number
  title: string
  allDay: boolean
  startDay: string
  startTime: string
  endDay: string
  endTime: string
  /** All-day: the last day, inclusive (the API's end_day is the day after). */
  lastDay: string
  location: string
  description: string
}

function initial(day: string, tz: string, calendars: CalendarSource[], ev?: CalendarEventItem): Form {
  const f: Form = { source: calendars[0]?.id ?? 0, title: '', allDay: false, startDay: day, startTime: '09:00', endDay: day, endTime: '10:00',
    lastDay: day, location: '', description: '' }
  if (!ev) return f
  Object.assign(f, { title: ev.title, location: ev.location, description: ev.description, allDay: ev.all_day })
  if (ev.all_day && ev.first_day && ev.end_day) {
    Object.assign(f, { startDay: ev.first_day, lastDay: addDays(ev.end_day, -1) })
  } else if (ev.start != null && ev.end != null) {
    const s = zonedParts(ev.start, tz)
    const e = zonedParts(ev.end, tz)
    Object.assign(f, { startDay: s.day, startTime: s.time, endDay: e.day, endTime: e.time, lastDay: s.day })
  }
  return f
}

function times(f: Form, tz: string): CalendarEventBody {
  return f.allDay
    ? { all_day: true, first_day: f.startDay, end_day: addDays(f.lastDay, 1) }
    : { all_day: false, start: zonedUnix(f.startDay, f.startTime, tz), end: zonedUnix(f.endDay, f.endTime, tz) }
}

/**
 * EventSheet adds an event to one of the user's own calendars, or changes one: it is written to
 * the CalDAV server, so it shows in the calendar app, here, and on the watch at its next sync.
 * An edit sends only what changed; a change made in the calendar app meanwhile is not
 * overwritten.
 */
export function EventSheet({ day, tz, calendars, event, onClose }: {
  day: string; tz: string
  /** The calendars a new event may go into (switched on, writable). */
  calendars: CalendarSource[]
  /** The event to change; none adds one. */
  event?: CalendarEventItem
  onClose: () => void
}) {
  const act = useCalendarEventActions()
  const toast = useToast()
  const start = initial(day, tz, calendars, event)
  const [f, setF] = useState<Form>(start)
  const [err, setErr] = useState<string | null>(null)
  const set = <K extends keyof Form>(k: K, v: Form[K]) => setF((x) => ({ ...x, [k]: v }))
  const busy = act.create.isPending || act.update.isPending
  const fail = (e: unknown) => setErr(e instanceof ApiError && e.status === 409
    ? 'It was changed in your calendar app meanwhile. Close this and look at it again before you change it.'
    : errorText(e))

  const submit = (e: FormEvent) => {
    e.preventDefault()
    setErr(null)
    if (!event) {
      act.create.mutate({ source: f.source, body: { title: f.title, location: f.location, description: f.description, ...times(f, tz) } }, {
        onSuccess: () => { toast({ text: `${f.title}: added to your calendar` }); onClose() },
        onError: fail,
      })
      return
    }
    const body: CalendarEventBody = {}
    if (f.title !== start.title) body.title = f.title
    if (f.location !== start.location) body.location = f.location
    if (f.description !== start.description) body.description = f.description
    const timesChanged = (['allDay', 'startDay', 'startTime', 'endDay', 'endTime', 'lastDay'] as const).some((k) => f[k] !== start[k])
    if (timesChanged) Object.assign(body, times(f, tz))
    if (Object.keys(body).length === 0) { onClose(); return }
    act.update.mutate({ ref: event.ref!, body }, {
      onSuccess: () => { toast({ text: `${f.title}: changed in your calendar` }); onClose() },
      onError: fail,
    })
  }

  return (
    <Sheet title={event ? 'Change event' : 'Add event'} onClose={onClose}>
      <form className="grid gap-3" onSubmit={submit}>
        {!event && (
          <label className="field-label">
            Calendar
            <select className={field} value={f.source} onChange={(e) => set('source', Number(e.target.value))}>
              {calendars.map((c) => <option key={c.id} value={c.id}>{c.name}</option>)}
            </select>
          </label>
        )}
        <label className="field-label">
          Title
          <input className={field} value={f.title} onChange={(e) => set('title', e.target.value)} required maxLength={500} autoFocus />
        </label>
        <div className="flex items-center justify-between gap-3">
          <span className="text-[14px] text-text">All day</span>
          <Switch on={f.allDay} label="All day" onChange={(v) => set('allDay', v)} />
        </div>
        {f.allDay ? (
          <div className="grid grid-cols-2 gap-3">
            <label className="field-label">First day<input className={field} type="date" value={f.startDay} required
              onChange={(e) => { set('startDay', e.target.value); if (f.lastDay < e.target.value) set('lastDay', e.target.value) }} /></label>
            <label className="field-label">Last day<input className={field} type="date" value={f.lastDay} min={f.startDay} required
              onChange={(e) => set('lastDay', e.target.value)} /></label>
          </div>
        ) : (
          <div className="grid grid-cols-2 gap-3">
            <label className="field-label">Starts<input className={field} type="date" value={f.startDay} required
              onChange={(e) => { set('startDay', e.target.value); if (f.endDay < e.target.value) set('endDay', e.target.value) }} /></label>
            <label className="field-label">at<input className={field} type="time" value={f.startTime} required onChange={(e) => set('startTime', e.target.value)} /></label>
            <label className="field-label">Ends<input className={field} type="date" value={f.endDay} min={f.startDay} required onChange={(e) => set('endDay', e.target.value)} /></label>
            <label className="field-label">at<input className={field} type="time" value={f.endTime} required onChange={(e) => set('endTime', e.target.value)} /></label>
          </div>
        )}
        <label className="field-label">
          Place
          <input className={field} value={f.location} onChange={(e) => set('location', e.target.value)} />
        </label>
        <label className="field-label">
          Notes
          <textarea className={`${field} min-h-[80px]`} value={f.description} onChange={(e) => set('description', e.target.value)} />
        </label>
        {err && <Notice tone="error">{err}</Notice>}
        <div className="flex gap-2">
          <button type="submit" disabled={busy || (!event && !f.source)}
            className="rounded-full border-2 border-lime bg-lime px-4 py-2 text-[14px] font-bold text-bg disabled:opacity-50">
            {busy ? 'Saving…' : event ? 'Save' : 'Add'}
          </button>
          <button type="button" onClick={onClose} className="rounded-full border border-border px-4 py-2 text-[14px]">Cancel</button>
        </div>
      </form>
    </Sheet>
  )
}
