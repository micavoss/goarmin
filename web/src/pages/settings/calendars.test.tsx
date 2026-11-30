// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { CalendarAccount } from '../../api/types'
import { json, renderWith, stubApi } from '../../test/fixtures'
import { ToastProvider } from '../../ui/Toast'
import Calendars from './Calendars'

afterEach(() => vi.unstubAllGlobals())

const now = Math.floor(Date.now() / 1000)

const account = (o: Partial<CalendarAccount> = {}): CalendarAccount => ({
  id: 1, url: 'cloud.example.invalid/remote.php/dav', username: 'anna', created_at: now - 600, synced_at: now - 60, ok_at: now - 60, error: '',
  calendars: [{ id: 11, name: 'Work', color: '#3366ff', enabled: true, read_only: false, events: 4 }, { id: 12, name: 'Home', color: '', enabled: true, read_only: false, events: 1 }],
  ...o,
})

/** api serves the calendar routes: accounts (none at first), the preview, and the writes. */
function api(start: CalendarAccount[] = []) {
  let accounts = start
  const writes: { method: string; path: string; body: unknown }[] = []
  const fn = stubApi({
    '/api/calendar/accounts': () => json(accounts)(),
    '/api/calendar/watch-preview': json({ known: true, events: [{ title: 'Standup', location: 'Room 2', description: '', start: now + 3600, end: now + 5400, all_day: false }] }),
  })
  const base = fn.getMockImplementation() as (url: string, init?: RequestInit) => Promise<Response>
  fn.mockImplementation(async (url: string, init?: RequestInit) => {
    if (init?.method && init.method !== 'GET') {
      const path = new URL(url, 'http://localhost').pathname
      const body = init.body ? JSON.parse(String(init.body)) : undefined
      writes.push({ method: init.method, path, body })
      if (path === '/api/calendar/accounts') {
        if (body.password !== 'right') return json({ error: 'the CalDAV server did not accept the user name and app password (401)' }, 400)()
        accounts = [account()]
        return json(accounts[0], 201)()
      }
      if (init.method === 'DELETE') {
        accounts = []
        return new Response(null, { status: 204 })
      }
      if (path === '/api/calendar/sources/12') {
        accounts = [account({ calendars: [accounts[0].calendars[0], { ...accounts[0].calendars[1], enabled: false }] })]
      }
      return json(accounts[0])()
    }
    return base(url, init)
  })
  return writes
}

describe('Settings › Calendar', () => {
  it('connects an account, shows its calendars and what the watch gets, switches one off and removes it', async () => {
    const writes = api()
    renderWith(<ToastProvider><Calendars /></ToastProvider>)
    const url = await screen.findByLabelText(/CalDAV address/)
    fireEvent.change(url, { target: { value: 'cloud.example.invalid/remote.php/dav' } })
    fireEvent.change(screen.getByLabelText(/^User name/), { target: { value: 'anna' } })
    fireEvent.change(screen.getByLabelText(/^App password/), { target: { value: 'wrong' } })
    fireEvent.click(screen.getByRole('button', { name: 'Connect' }))
    expect((await screen.findByRole('alert')).textContent).toMatch(/did not accept/)

    fireEvent.change(screen.getByLabelText(/^App password/), { target: { value: 'right' } })
    fireEvent.click(screen.getByRole('button', { name: 'Connect' }))
    const acct = await screen.findByRole('region', { name: 'Calendar account anna' })
    expect(writes[1]).toEqual({ method: 'POST', path: '/api/calendar/accounts',
      body: { url: 'cloud.example.invalid/remote.php/dav', username: 'anna', password: 'right' } })
    expect(within(acct).getByText(/Fetched/)).toBeTruthy()
    expect(within(acct).getByText(/4 events/)).toBeTruthy()
    // The password is never shown again.
    expect(document.body.textContent).not.toContain('right')

    const preview = await screen.findByRole('region', { name: 'What the watch gets' })
    expect(await within(preview).findByText('Standup')).toBeTruthy()

    fireEvent.click(within(acct).getByRole('switch', { name: 'Show Home' }))
    await waitFor(() => expect(writes).toContainEqual({ method: 'PATCH', path: '/api/calendar/sources/12', body: { enabled: false } }))
    await waitFor(() => expect(within(screen.getByRole('region', { name: 'Calendar account anna' })).getByText(/hidden/)).toBeTruthy())

    fireEvent.click(within(screen.getByRole('region', { name: 'Calendar account anna' })).getByRole('button', { name: /Remove/ }))
    fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Remove' }))
    await waitFor(() => expect(writes).toContainEqual({ method: 'DELETE', path: '/api/calendar/accounts/1', body: undefined }))
    await waitFor(() => expect(screen.queryByRole('region', { name: 'Calendar account anna' })).toBeNull())
  })

  it('shows a failed fetch', async () => {
    api([account({ error: 'the CalDAV server did not accept the user name and app password (401)', ok_at: now - 86400 })])
    renderWith(<ToastProvider><Calendars /></ToastProvider>)
    expect((await screen.findByRole('alert')).textContent).toMatch(/Last fetch failed: .*401/)
  })
})
