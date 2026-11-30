// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { Route, Routes } from 'react-router-dom'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { Device, WatchSettingsScreen } from '../../api/types'
import { fixtureMe, json, renderWith, stubApi } from '../../test/fixtures'
import { ToastProvider } from '../../ui/Toast'
import Watch from './Watch'

afterEach(() => vi.unstubAllGlobals())

const now = Math.floor(Date.now() / 1000)
const me = fixtureMe({ server: { version: 'dev', sync: true, tiles: false } })

const watch: Device = {
  id: 1, unit_id: 3912345678, product: 4536, kind: 'watch', model: 'Fenix 8', name: 'fenix 8 - 47mm', nickname: '', firmware: '23.40',
  address: 'C0:FF:EE:12:34:56', after_fetch: 'keep', paused: false, usb_auto: true, stay_connected: false, delete_support: '', battery: 76, battery_at: now - 600,
  current: true, owned_from: 0, owned_to: null,
  sync: { address: 'C0:FF:EE:12:34:56', running: false, live: false, last_ok: true, pulled: 0, imported: 0, failures: 0,
    away: false, next_sync: now + 120, last_good: now - 600, listed: 0, done: 0, total: 0 },
}

const home = (keyTones: boolean): WatchSettingsScreen => ({
  id: 36352, title: 'Settings', partial: false, menu: [{ title: 'Remove Device', destructive: true }],
  rows: [
    { id: 1, kind: 'header', title: 'Sound', disabled: false, editable: false },
    { id: 2, kind: 'toggle', title: 'Key Tones', subtext: keyTones ? 'On' : 'Off', toggle: keyTones, disabled: false, editable: true },
    { id: 3, kind: 'selection', title: 'Vibration', subtext: 'High', selected: 1, disabled: false, editable: true,
      choices: [{ index: 0, title: 'Off' }, { index: 1, title: 'High' }] },
    { id: 4, kind: 'screen', title: 'Connectivity', screen: 131575, disabled: false, editable: false },
    { id: 5, kind: 'action', title: 'Reset', disabled: false, editable: false, why_not: 'an action; run it on the watch' },
    { id: 6, kind: 'integer', title: 'Lap count', number: 5, min: 1, max: 99, disabled: false, editable: true },
  ],
})

const connectivity: WatchSettingsScreen = {
  id: 131575, title: 'Connectivity', partial: false, menu: [],
  rows: [{ id: 1, kind: 'toggle', title: 'Wi-Fi', toggle: true, disabled: true, editable: false, why_not: 'the watch has it switched off here' }],
}

function api(extra: Record<string, (u: URL) => Response> = {}) {
  const writes: { path: string; body: unknown }[] = []
  let on = false
  const fn = stubApi({
    '/api/devices': json([watch]),
    '/api/sync-runs': json({ items: [] }),
    '/api/devices/1/settings/home': () => json(home(on))(),
    '/api/devices/1/settings/131575': json(connectivity),
    ...extra,
  })
  const base = fn.getMockImplementation() as (url: string, init?: RequestInit) => Promise<Response>
  fn.mockImplementation(async (url: string, init?: RequestInit) => {
    if (init?.method === 'POST') {
      const body = JSON.parse(String(init.body))
      writes.push({ path: new URL(url, 'http://localhost').pathname, body })
      if (body.toggle !== undefined) on = body.toggle
      return json({ ...home(on), change: { status: 'ok', exit: false } })()
    }
    return base(url, init)
  })
  return writes
}

const at = (path: string) =>
  renderWith(<ToastProvider><Routes><Route path="/devices/watches/:id" element={<Watch />} /></Routes></ToastProvider>, { path, me })

describe('On the watch', () => {
  it('reads the watch settings, changes a toggle, a choice and a number, opens a sub-screen', async () => {
    const writes = api()
    at('/devices/watches/1?tab=watch')
    const sw = await screen.findByRole('switch', { name: 'Key Tones' })
    expect(sw.getAttribute('aria-checked')).toBe('false')
    // An action is shown with the reason, never as a control; the menu is named, never run.
    expect(screen.getByText('an action; run it on the watch')).toBeTruthy()
    expect(screen.queryByRole('button', { name: /Reset/ })).toBeNull()
    expect(screen.getByText(/On the watch only: Remove Device/)).toBeTruthy()

    fireEvent.click(sw)
    await waitFor(() => expect(writes[0]).toEqual({ path: '/api/devices/1/settings/home/rows/2', body: { toggle: true } }))
    await waitFor(() => expect(screen.getByRole('switch', { name: 'Key Tones' }).getAttribute('aria-checked')).toBe('true'))

    fireEvent.change(screen.getByRole('combobox', { name: 'Vibration' }), { target: { value: '0' } })
    await waitFor(() => expect(writes[1]).toEqual({ path: '/api/devices/1/settings/home/rows/3', body: { selection: 0 } }))

    const lap = screen.getByRole('spinbutton', { name: 'Lap count' })
    fireEvent.change(lap, { target: { value: '7' } })
    fireEvent.click(within(lap.closest('form')!).getByRole('button', { name: 'Set' }))
    await waitFor(() => expect(writes[2]).toEqual({ path: '/api/devices/1/settings/home/rows/6', body: { integer: 7 } }))

    fireEvent.click(screen.getByRole('button', { name: /Connectivity/ }))
    expect(await screen.findByText('the watch has it switched off here')).toBeTruthy()
    expect((screen.getByRole('switch', { name: 'Wi-Fi' }) as HTMLButtonElement).disabled).toBe(true)
    const path = screen.getByRole('navigation', { name: 'Settings path' })
    expect(within(path).getByText('Connectivity').getAttribute('aria-current')).toBe('page')
    fireEvent.click(within(path).getByRole('button', { name: 'Settings' }))
    expect(await screen.findByRole('switch', { name: 'Key Tones' })).toBeTruthy()
  })

  it('says when the watch is busy and reads again on request', async () => {
    let busy = true
    api({
      '/api/devices/1/settings/home': () => busy
        ? new Response(JSON.stringify({ error: 'The watch is syncing; try again in a minute.' }), { status: 409, headers: { 'Content-Type': 'application/json' } })
        : json(home(false))(),
    })
    at('/devices/watches/1?tab=watch')
    expect((await screen.findByRole('alert')).textContent).toMatch(/syncing/)
    busy = false
    fireEvent.click(screen.getByRole('button', { name: /Try again/ }))
    expect(await screen.findByRole('switch', { name: 'Key Tones' })).toBeTruthy()
  })
})
