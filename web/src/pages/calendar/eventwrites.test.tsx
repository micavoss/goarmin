// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { useState, type ReactNode } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { CalendarAccount, CalendarDay } from '../../api/types'
import { HeaderSlotContext } from '../../app/section/HeaderSlot'
import { FutureContext, PeriodsContext } from '../../app/section/usePeriod'
import { addDays, today } from '../../lib/period'
import { json, renderWith, stubApi } from '../../test/fixtures'
import { ToastProvider } from '../../ui/Toast'
import CalendarPage from './Calendar'

const day = today('UTC')
const ahead = addDays(day, 2)
const at = (d: string, hhmm: string) => Date.parse(`${d}T${hhmm}:00Z`) / 1000

function Page({ children }: { children: ReactNode }) {
  const [slot, setSlot] = useState<HTMLDivElement | null>(null)
  return (
    <ToastProvider>
      <PeriodsContext.Provider value={['month', 'week']}>
        <FutureContext.Provider value>
          <div ref={setSlot} data-testid="header" />
          <HeaderSlotContext.Provider value={slot}>{children}</HeaderSlotContext.Provider>
        </FutureContext.Provider>
      </PeriodsContext.Provider>
    </ToastProvider>
  )
}

const accounts: CalendarAccount[] = [{
  id: 1, url: 'dav.example.invalid', username: 'anna', created_at: 0, synced_at: null, ok_at: null, error: '',
  calendars: [{ id: 11, name: 'Home', color: '#3366ff', enabled: true, read_only: false, events: 2 },
    { id: 12, name: 'Birthdays', color: '', enabled: true, read_only: true, events: 1 }],
}]

const days: CalendarDay[] = [{
  day: ahead, summary: null, kinds: { event: 2 }, activities: [], coach: [], plans: [],
  events: [
    { title: 'Dentist', all_day: false, start: at(ahead, '09:00'), end: at(ahead, '09:45'), location: 'Main Street 1', description: 'bring the card',
      calendar: 'Home', color: '#3366ff', ref: '11.ZGVudGlzdA', editable: true },
    { title: 'Choir', all_day: false, start: at(ahead, '19:00'), end: at(ahead, '20:00'), location: '', description: '', calendar: 'Home', color: '#3366ff',
      ref: '11.Y2hvaXI', editable: false, why_not: 'a repeating event: change it in your calendar app' },
  ],
}]

function api(conflict = false) {
  const writes: { method: string; path: string; body: unknown }[] = []
  const fn = stubApi({
    '/api/calendar': (u) => json({ from: u.searchParams.get('from'), to: u.searchParams.get('to'), today: day, days })(),
    '/api/calendar/accounts': json(accounts),
  })
  const base = fn.getMockImplementation() as (url: string, init?: RequestInit) => Promise<Response>
  fn.mockImplementation(async (url: string, init?: RequestInit) => {
    if (init?.method && init.method !== 'GET') {
      const path = new URL(url, 'http://localhost').pathname
      const body = init.body ? JSON.parse(String(init.body)) : undefined
      writes.push({ method: init.method, path, body })
      if (conflict && init.method === 'PATCH') return json({ error: 'changed', event: days[0].events![0] }, 409)()
      if (init.method === 'DELETE') return new Response(null, { status: 204 })
      return json({ ...days[0].events![0], ...(body as object) }, init.method === 'POST' ? 201 : 200)()
    }
    return base(url, init)
  })
  return writes
}

beforeEach(() => {
  vi.stubGlobal('matchMedia', (q: string) => ({ matches: q.includes('min-width'), media: q, addEventListener() {}, removeEventListener() {} }))
})
afterEach(() => vi.unstubAllGlobals())

const panel = async () => screen.findByRole('region', { name: /^Day: / })

describe('Calendar: writing events', () => {
  it('adds an all-day event, changes only what was edited, and deletes after a confirm', async () => {
    const writes = api()
    renderWith(<Page><CalendarPage /></Page>, { path: `/calendar?d=${ahead}` })
    const p = await panel()
    await within(p).findByText('Dentist')
    // A repeating event has no controls, only the reason.
    expect(within(p).queryByRole('button', { name: 'Change Choir' })).toBeNull()
    expect(within(p).getByText(/repeating event/)).toBeTruthy()

    fireEvent.click(await within(p).findByRole('button', { name: 'Add event' }))
    const sheet = await screen.findByRole('dialog', { name: 'Add event' })
    // Only writable calendars to pick from.
    expect(within(sheet).getAllByRole('option').map((o) => o.textContent)).toEqual(['Home'])
    fireEvent.change(within(sheet).getByLabelText('Title'), { target: { value: 'Trip' } })
    fireEvent.click(within(sheet).getByRole('switch', { name: 'All day' }))
    fireEvent.change(within(sheet).getByLabelText('Last day'), { target: { value: addDays(ahead, 1) } })
    fireEvent.click(within(sheet).getByRole('button', { name: 'Add' }))
    await waitFor(() => expect(writes[0]).toEqual({ method: 'POST', path: '/api/calendar/sources/11/events',
      body: { title: 'Trip', location: '', description: '', all_day: true, first_day: ahead, end_day: addDays(ahead, 2) } }))
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Add event' })).toBeNull())

    fireEvent.click(within(p).getByRole('button', { name: 'Change Dentist' }))
    const edit = await screen.findByRole('dialog', { name: 'Change event' })
    fireEvent.change(within(edit).getByLabelText('Place'), { target: { value: 'Main Street 2' } })
    fireEvent.click(within(edit).getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(writes[1]).toEqual({ method: 'PATCH', path: '/api/calendar/events/11.ZGVudGlzdA', body: { location: 'Main Street 2' } }))

    fireEvent.click(within(p).getByRole('button', { name: 'Delete Dentist' }))
    fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Delete' }))
    await waitFor(() => expect(writes[2]).toEqual({ method: 'DELETE', path: '/api/calendar/events/11.ZGVudGlzdA', body: undefined }))
  })

  it('says when the event was changed in the calendar app meanwhile', async () => {
    api(true)
    renderWith(<Page><CalendarPage /></Page>, { path: `/calendar?d=${ahead}` })
    const p = await panel()
    fireEvent.click(await within(p).findByRole('button', { name: 'Change Dentist' }))
    const edit = await screen.findByRole('dialog', { name: 'Change event' })
    fireEvent.change(within(edit).getByLabelText('Title'), { target: { value: 'Dentist!' } })
    fireEvent.click(within(edit).getByRole('button', { name: 'Save' }))
    expect((await within(edit).findByRole('alert')).textContent).toMatch(/changed in your calendar app meanwhile/)
  })
})
