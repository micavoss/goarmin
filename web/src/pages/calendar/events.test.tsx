// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { useState, type ReactNode } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { CalendarDay } from '../../api/types'
import { HeaderSlotContext } from '../../app/section/HeaderSlot'
import { FutureContext, PeriodsContext } from '../../app/section/usePeriod'
import { addDays, today } from '../../lib/period'
import { json, renderWith, stubApi } from '../../test/fixtures'
import { ToastProvider } from '../../ui/Toast'
import CalendarPage from './Calendar'

const day = today('UTC') // the test account's zone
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

const days: CalendarDay[] = [{
  day: ahead, summary: null, kinds: { event: 2 }, activities: [], coach: [], plans: [],
  events: [
    { title: 'Holiday', all_day: true, first_day: ahead, end_day: addDays(ahead, 1), location: '', description: '', calendar: 'Home', color: '#ff8800' },
    { title: 'Dentist', all_day: false, start: at(ahead, '09:00'), end: at(ahead, '09:45'), location: 'Main Street 1', description: '', calendar: 'Work', color: '' },
  ],
}]

beforeEach(() => {
  vi.stubGlobal('matchMedia', (q: string) => ({ matches: q.includes('min-width'), media: q, addEventListener() {}, removeEventListener() {} }))
})
afterEach(() => vi.unstubAllGlobals())

describe('Calendar: your own calendars', () => {
  it('names the events in the day cell and lists them in the day panel; Show hides them', async () => {
    const writes: { path: string; body: unknown }[] = []
    const fn = stubApi({ '/api/calendar': (u) => json({ from: u.searchParams.get('from'), to: u.searchParams.get('to'), today: day, days })() })
    const base = fn.getMockImplementation() as (url: string, init?: RequestInit) => Promise<Response>
    fn.mockImplementation(async (url: string, init?: RequestInit) => {
      if (init?.method && init.method !== 'GET') {
        const body = init.body ? JSON.parse(String(init.body)) : undefined
        writes.push({ path: new URL(url, 'http://localhost').pathname, body })
        return json({ value: body, rev: 2 })()
      }
      return base(url, init)
    })
    renderWith(<Page><CalendarPage /></Page>, { path: `/calendar?d=${ahead}` })
    const panel = await screen.findByRole('region', { name: /^Day: / })
    expect(await within(panel).findByText('Dentist')).toBeTruthy()
    // Times are in the account's zone and the browser's clock format.
    expect(within(panel).getByText(/^\S.*–.* · Main Street 1 · Work$/)).toBeTruthy()
    expect(within(panel).getByText('All day · Home')).toBeTruthy()
    const cell = screen.getByRole('button', { name: /Holiday, \S.* Dentist/ })
    expect(cell.getAttribute('aria-current')).toBe('date')

    fireEvent.click(screen.getByRole('button', { name: 'Show' }))
    fireEvent.click(await screen.findByRole('menuitemcheckbox', { name: 'Your calendar' }))
    await waitFor(() => expect(writes[0]?.body).toMatchObject({ calendar_hidden: ['event'] }))
  })
})
