// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

import { CalendarDays, RefreshCw, Trash2 } from 'lucide-react'
import { useState, type FormEvent } from 'react'
import { errorText } from '../../api/client'
import { useMe } from '../../api/hooks/auth'
import { useCalendarAccountActions, useCalendarAccounts, useWatchCalendar } from '../../api/hooks/calendar'
import type { CalendarAccount } from '../../api/types'
import { ago, timeOfDay } from '../../lib/format'
import { Notice, Skeleton, Switch } from '../../ui/kit'
import { Confirm } from '../../ui/Sheet'
import { useToast } from '../../ui/Toast'

const field = 'field font-sans text-[15px] normal-case tracking-normal text-text'
const dayFmt = (tz: string) => new Intl.DateTimeFormat(undefined, { weekday: 'short', day: 'numeric', month: 'short', timeZone: tz || undefined })

/**
 * Calendars connects the user's own calendars over CalDAV: goarmin fetches them every 15
 * minutes, shows their events on the Calendar page and answers the watch's calendar with them.
 * The app password is checked before it is kept and never shown again.
 */
export default function Calendars() {
  const q = useCalendarAccounts()
  return (
    <div className="grid gap-5">
      <section className="card p-5">
        <h2 className="caps m-0 flex items-center gap-2"><CalendarDays size={15} aria-hidden /> Your calendars</h2>
        <p className="m-0 mt-1 text-[13px] text-muted">
          goarmin reads your own calendars over CalDAV (Nextcloud, Radicale, Baïkal, iCloud, Fastmail and others) every 15 minutes. Their
          events appear on the Calendar page, and your watch gets the next 7 days when it asks.
        </p>
      </section>
      {q.isPending && <Skeleton className="h-[120px] rounded-[18px]" />}
      {q.isError && <Notice tone="error">{errorText(q.error)}</Notice>}
      {q.data?.map((a) => <Account key={a.id} a={a} />)}
      {q.data && q.data.length < 10 && <AddAccount first={q.data.length === 0} />}
      {q.data && q.data.length > 0 && <WatchPreview />}
    </div>
  )
}

function AddAccount({ first }: { first: boolean }) {
  const act = useCalendarAccountActions()
  const toast = useToast()
  const [open, setOpen] = useState(first)
  const [url, setUrl] = useState('')
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [err, setErr] = useState<string | null>(null)
  if (!open) {
    return (
      <button type="button" onClick={() => setOpen(true)}
        className="justify-self-start rounded-full border border-border px-4 py-2 text-[14px] hover:border-lime hover:text-lime">Add another account</button>
    )
  }
  const submit = (e: FormEvent) => {
    e.preventDefault()
    setErr(null)
    act.add.mutate({ url, username, password }, {
      onSuccess: (a) => {
        toast({ text: `Connected: ${a.calendars.length} calendar${a.calendars.length === 1 ? '' : 's'}` })
        setUrl(''); setUsername(''); setPassword(''); setOpen(false)
      },
      onError: (x) => setErr(errorText(x)),
    })
  }
  return (
    <section className="card p-5">
      <h2 className="caps m-0">Connect a CalDAV account</h2>
      <form className="mt-3 grid gap-3" onSubmit={submit}>
        <label className="field-label">
          CalDAV address
          <input className={field} value={url} onChange={(e) => setUrl(e.target.value)} required inputMode="url" autoComplete="off"
            placeholder="cloud.example.org/remote.php/dav" />
          <span className="font-sans text-[13px] normal-case tracking-normal text-faint">Nextcloud: your host, then /remote.php/dav (https unless you type http)</span>
        </label>
        <label className="field-label">
          User name
          <input className={field} value={username} onChange={(e) => setUsername(e.target.value)} required autoComplete="off" />
        </label>
        <label className="field-label">
          App password
          <input className={field} type="password" value={password} onChange={(e) => setPassword(e.target.value)} required autoComplete="new-password" />
          <span className="font-sans text-[13px] normal-case tracking-normal text-faint">
            Make an app password just for goarmin, so you can revoke it on its own: in Nextcloud an app password opens the whole account, not
            only the calendars. goarmin keeps it encrypted and never shows it again.
          </span>
        </label>
        {err && <Notice tone="error">{err}</Notice>}
        <div className="flex gap-2">
          <button type="submit" disabled={act.add.isPending}
            className="rounded-full border-2 border-lime bg-lime px-4 py-2 text-[14px] font-bold text-bg disabled:opacity-50">
            {act.add.isPending ? 'Connecting…' : 'Connect'}
          </button>
          {!first && <button type="button" onClick={() => setOpen(false)} className="rounded-full border border-border px-4 py-2 text-[14px]">Cancel</button>}
        </div>
      </form>
    </section>
  )
}

function Account({ a }: { a: CalendarAccount }) {
  const act = useCalendarAccountActions()
  const toast = useToast()
  const [ask, setAsk] = useState(false)
  const [pw, setPw] = useState<string | null>(null)
  const fail = (x: unknown) => toast({ tone: 'error', text: errorText(x) })
  return (
    <section className="card p-5" aria-label={`Calendar account ${a.username}`}>
      <div className="flex flex-wrap items-start gap-3">
        <div className="min-w-0 flex-1">
          <p className="m-0 break-all text-[14px] text-text">{a.username} <span className="text-muted">· {a.url}</span></p>
          <p className={`m-0 mt-1 text-[13px] ${a.error ? 'text-err' : 'text-muted'}`} role={a.error ? 'alert' : undefined}>
            {a.error ? `Last fetch failed: ${a.error}` : a.ok_at ? `Fetched ${ago(a.ok_at)}` : 'Not fetched yet'}
          </p>
        </div>
        <button type="button" disabled={act.fetch.isPending} onClick={() => act.fetch.mutate(a.id, { onError: fail })}
          className="inline-flex items-center gap-1.5 rounded-full border border-border px-3 py-1.5 text-[13px] hover:border-lime hover:text-lime disabled:opacity-40">
          <RefreshCw size={13} className={act.fetch.isPending ? 'animate-spin' : ''} aria-hidden /> Fetch now
        </button>
        <button type="button" onClick={() => setAsk(true)}
          className="inline-flex items-center gap-1.5 rounded-full border border-border px-3 py-1.5 text-[13px] text-muted hover:border-red hover:text-err">
          <Trash2 size={13} aria-hidden /> Remove
        </button>
      </div>
      <ul className="m-0 mt-4 grid list-none gap-2 p-0" aria-label="Calendars">
        {a.calendars.map((c) => (
          <li key={c.id} className="flex items-center gap-3 rounded-lg bg-bg2 px-3 py-2">
            <span aria-hidden className="h-3 w-3 shrink-0 rounded-full" style={{ background: c.color || 'var(--grey)' }} />
            <span className="min-w-0 flex-1 text-[14px] text-text">{c.name}
              <span className="text-[12px] text-muted"> · {c.enabled ? `${c.events} event${c.events === 1 ? '' : 's'}` : 'hidden'}{c.read_only ? ' · read-only' : ''}</span></span>
            <Switch on={c.enabled} label={`Show ${c.name}`} disabled={act.toggle.isPending}
              onChange={(v) => act.toggle.mutate({ id: c.id, enabled: v }, { onError: fail })} />
          </li>
        ))}
      </ul>
      {pw == null
        ? <button type="button" onClick={() => setPw('')} className="mt-3 text-[13px] text-muted hover:text-text">Change the app password</button>
        : (
          <form className="mt-3 flex flex-wrap items-end gap-2" onSubmit={(e) => {
            e.preventDefault()
            act.change.mutate({ id: a.id, password: pw }, { onSuccess: () => { setPw(null); toast({ text: 'App password changed' }) }, onError: fail })
          }}>
            <label className="field-label min-w-[220px] flex-1">
              New app password
              <input className={field} type="password" value={pw} onChange={(e) => setPw(e.target.value)} required autoComplete="new-password" />
            </label>
            <button type="submit" disabled={act.change.isPending} className="rounded-full border border-border px-4 py-2.5 text-[14px] hover:border-lime hover:text-lime">Save</button>
            <button type="button" onClick={() => setPw(null)} className="rounded-full px-3 py-2.5 text-[14px] text-muted">Cancel</button>
          </form>
        )}
      {ask && (
        <Confirm title="Remove this calendar account?" confirm="Remove" danger onClose={() => setAsk(false)}
          onConfirm={() => { setAsk(false); act.remove.mutate(a.id, { onError: fail }) }}>
          goarmin forgets the account, its app password and the events it fetched. Your calendars stay as they are on the server; the
          watch keeps what it shows until it asks again.
        </Confirm>
      )}
    </section>
  )
}

/** WatchPreview is what the watch gets when it asks now, as the fenix 8 asks: the next 7 days,
 * at most 16 events, texts cut to its length. */
function WatchPreview() {
  const tz = useMe().data?.timezone ?? ''
  const q = useWatchCalendar()
  const events = q.data?.events ?? []
  return (
    <section className="card p-5" aria-label="What the watch gets">
      <h2 className="caps m-0">What the watch gets</h2>
      <p className="m-0 mt-1 text-[13px] text-muted">The next 7 days as your watch shows them when it asks, at most 16 events, at each sync and while it is connected.</p>
      {q.isPending && <Skeleton className="mt-3 h-[80px] rounded-xl" />}
      {q.data && events.length === 0 && <p className="m-0 mt-3 text-[13px] text-faint">Nothing in the next 7 days.</p>}
      <ul className="m-0 mt-3 grid list-none gap-1.5 p-0">
        {events.map((e, i) => (
          <li key={i} className="flex gap-3 text-[14px]">
            <span className="num w-[150px] shrink-0 text-[12px] text-muted">
              {dayFmt(tz).format(e.start * 1000)}{e.all_day ? ' · all day' : ` · ${timeOfDay(e.start, tz)}`}
            </span>
            <span className="min-w-0 flex-1 text-text">{e.title}{e.location ? <span className="text-[12px] text-muted"> · {e.location}</span> : null}</span>
          </li>
        ))}
      </ul>
    </section>
  )
}
