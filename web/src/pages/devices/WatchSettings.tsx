// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

import { ChevronRight, RefreshCw } from 'lucide-react'
import { useState, type FormEvent } from 'react'
import { errorText } from '../../api/client'
import { useChangeWatchSetting, useWatchSettings } from '../../api/hooks/devices'
import type { Device, WatchSettingChange, WatchSettingsRow } from '../../api/types'
import { Notice, Spinner, Switch } from '../../ui/kit'
import { useToast } from '../../ui/Toast'

type Screen = number | 'home'

interface Crumb {
  screen: Screen
  title: string
}

/** WatchSettings browses the watch's own settings menus, as the watch describes them, and changes
 * what goarmin may change: toggles, selections, times and numbers. Actions and menu items stay on
 * the watch. */
export function WatchSettings({ d }: { d: Device }) {
  const [path, setPath] = useState<Crumb[]>([{ screen: 'home', title: 'Settings' }])
  const here = path[path.length - 1]
  const open = (screen: number, title: string) => setPath((p) => [...p, { screen, title }])
  const back = (i: number) => setPath((p) => p.slice(0, i + 1))
  return (
    <div className="grid gap-5">
      <nav aria-label="Settings path" className="flex flex-wrap items-center gap-1 text-[13px]">
        {path.map((c, i) => (
          <span key={`${c.screen}-${i}`} className="inline-flex items-center gap-1">
            {i > 0 && <ChevronRight size={13} className="text-faint" aria-hidden />}
            {i < path.length - 1
              ? <button type="button" onClick={() => back(i)} className="text-muted hover:text-text">{c.title}</button>
              : <span aria-current="page" className="text-text">{c.title}</span>}
          </span>
        ))}
      </nav>
      <ScreenView key={String(here.screen)} d={d} screen={here.screen} onOpen={open}
        onExit={() => setPath((p) => (p.length > 1 ? p.slice(0, -1) : p))} />
    </div>
  )
}

function ScreenView({ d, screen, onOpen, onExit }: { d: Device; screen: Screen; onOpen: (s: number, title: string) => void; onExit: () => void }) {
  const q = useWatchSettings(d.id, screen)
  const change = useChangeWatchSetting(d.id, screen)
  const toast = useToast()
  const [answer, setAnswer] = useState<string | null>(null)
  const set = (r: WatchSettingsRow, c: WatchSettingChange) => {
    setAnswer(null)
    change.mutate({ row: r.id, change: c }, {
      onSuccess: (sc) => {
        const a = sc.change
        if (a && a.status !== 'ok') {
          setAnswer([a.title, a.message].filter(Boolean).join(': ') ||
            (a.status === 'unavailable' ? 'The watch cannot change that right now.' : 'The watch did not change it.'))
        } else {
          toast({ text: `${r.title}: changed on the watch` })
        }
        if (a?.exit) onExit()
      },
      onError: (e) => setAnswer(errorText(e)),
    })
  }
  if (q.isPending) {
    return (
      <section className="card flex items-center gap-3 p-5 text-[14px] text-muted">
        <Spinner label="Reading the watch" /> Reading the watch's settings over Bluetooth (the first read opens the link, about 10 s).
      </section>
    )
  }
  if (q.isError) {
    return (
      <div className="grid gap-3">
        <Notice tone="error">{errorText(q.error)}</Notice>
        <button type="button" onClick={() => void q.refetch()}
          className="inline-flex w-fit items-center gap-2 rounded-full border border-border px-4 py-2 text-[13px] hover:border-lime hover:text-lime">
          <RefreshCw size={14} /> Try again
        </button>
      </div>
    )
  }
  const sc = q.data
  const busy = change.isPending || q.isFetching
  return (
    <div className="grid gap-4">
      {answer && <Notice tone="error">{answer}</Notice>}
      {sc.partial && <Notice>The watch sent only part of this screen.</Notice>}
      <section className="card divide-y divide-border p-0" aria-label={sc.title} aria-busy={busy}>
        {sc.rows.length === 0 && <p className="m-0 p-5 text-[14px] text-muted">Nothing to show on this screen.</p>}
        {sc.rows.map((r) => <Row key={r.id} r={r} busy={busy} onSet={(c) => set(r, c)} onOpen={onOpen} />)}
      </section>
      <div className="flex flex-wrap items-center gap-3 text-[13px] text-muted">
        <button type="button" disabled={busy} onClick={() => void q.refetch()}
          className="inline-flex items-center gap-2 rounded-full border border-border px-3.5 py-1.5 hover:border-lime hover:text-lime disabled:opacity-40">
          <RefreshCw size={13} className={q.isFetching ? 'animate-spin' : ''} /> Read again
        </button>
        {sc.menu.length > 0 && <span>On the watch only: {sc.menu.map((m) => m.title).join(', ')}.</span>}
      </div>
    </div>
  )
}

function Row({ r, busy, onSet, onOpen }: { r: WatchSettingsRow; busy: boolean; onSet: (c: WatchSettingChange) => void; onOpen: (s: number, title: string) => void }) {
  if (r.kind === 'header') {
    return <h3 className="caps m-0 px-5 pb-2 pt-4 !text-[11px] !text-faint">{r.title}</h3>
  }
  if (r.kind === 'screen' && r.screen) {
    return (
      <button type="button" disabled={r.disabled} onClick={() => onOpen(r.screen!, r.title)}
        className="flex w-full items-center gap-3 px-5 py-3.5 text-left hover:bg-panel2 disabled:opacity-50">
        <Label r={r} />
        <ChevronRight size={16} className="shrink-0 text-faint" aria-hidden />
      </button>
    )
  }
  const off = busy || !r.editable
  return (
    <div className={`flex flex-wrap items-center gap-3 px-5 py-3.5 ${r.disabled ? 'opacity-50' : ''}`}>
      <Label r={r} />
      {r.kind === 'toggle' && (r.editable || r.toggle != null) &&
        <Switch on={!!r.toggle} label={r.title} disabled={off} onChange={(v) => onSet({ toggle: v })} />}
      {r.kind === 'selection' && r.editable && r.choices && (
        <select aria-label={r.title} value={r.selected ?? ''} disabled={off}
          onChange={(e) => onSet({ selection: Number(e.target.value) })}
          className="field !w-auto !py-1.5 font-sans text-[14px] normal-case tracking-normal text-text">
          {r.selected == null && <option value="">–</option>}
          {r.choices.map((c) => <option key={c.index} value={c.index}>{c.title}</option>)}
        </select>
      )}
      {(r.kind === 'integer' || r.kind === 'float' || r.kind === 'time' || r.kind === 'time_of_day') && r.editable &&
        <ValueForm r={r} disabled={off} onSet={onSet} />}
      {!r.editable && r.why_not && <span className="text-[12px] text-faint">{r.why_not}</span>}
    </div>
  )
}

function Label({ r }: { r: WatchSettingsRow }) {
  const line = [r.value, r.subtext].filter((v, i, a) => v && a.indexOf(v) === i).join(' · ')
  return (
    <span className="min-w-0 flex-1">
      <span className="block text-[14px] text-text">{r.title}</span>
      {line && <span className="mt-0.5 block text-[13px] text-muted">{line}</span>}
    </span>
  )
}

const hhmm = (s: number) => `${String(Math.floor(s / 3600)).padStart(2, '0')}:${String(Math.floor((s % 3600) / 60)).padStart(2, '0')}`

/** ValueForm sets a number, a duration (seconds) or a time of day, within the watch's bounds. */
function ValueForm({ r, disabled, onSet }: { r: WatchSettingsRow; disabled: boolean; onSet: (c: WatchSettingChange) => void }) {
  const initial = r.kind === 'time_of_day' ? hhmm(r.seconds ?? 0) : String(r.kind === 'time' ? r.seconds ?? '' : r.number ?? '')
  const [v, setV] = useState(initial)
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (r.kind === 'time_of_day') {
      const [h, m] = v.split(':').map(Number)
      onSet({ time_of_day: h * 3600 + m * 60 })
    } else if (r.kind === 'time') {
      onSet({ time: Math.round(Number(v)) })
    } else if (r.kind === 'integer') {
      onSet({ integer: Math.round(Number(v)) })
    } else {
      onSet({ float: Number(v) })
    }
  }
  const num = r.kind !== 'time_of_day'
  return (
    <form onSubmit={submit} className="flex items-center gap-2">
      <input aria-label={r.title} type={num ? 'number' : 'time'} value={v} disabled={disabled} required
        min={num ? r.min : undefined} max={num ? r.max : undefined}
        step={num ? (r.kind === 'float' ? r.step ?? 'any' : r.step ?? 1) : undefined}
        onChange={(e) => setV(e.target.value)}
        className="field !w-[120px] !py-1.5 font-sans text-[14px] normal-case tracking-normal text-text" />
      {r.kind === 'time' && <span className="text-[12px] text-faint">s</span>}
      {r.unit && r.kind !== 'time' && <span className="text-[12px] text-faint">{r.unit}</span>}
      <button type="submit" disabled={disabled || v === initial}
        className="rounded-full border border-border px-3 py-1.5 text-[13px] hover:border-lime hover:text-lime disabled:opacity-40">Set</button>
    </form>
  )
}
