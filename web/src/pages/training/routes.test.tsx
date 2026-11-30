// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { useState, type ReactNode } from 'react'
import { createMemoryRouter, Route, RouterProvider, Routes as RouterRoutes } from 'react-router-dom'
import { keys } from '../../api/keys'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { Device, PlannedRoute, RoutePoint } from '../../api/types'
import { HeaderSlotContext } from '../../app/section/HeaderSlot'
import { fixtureMe, json, renderWith, stubApi, where } from '../../test/fixtures'
import { ToastProvider } from '../../ui/Toast'
import RouteEditor from './RouteEditor'
import Routes from './Routes'

// The map is Leaflet; here it is a few buttons that stand for clicks on it.
vi.mock('../../map/RouteEditorMap', () => ({
  maxHandles: 400,
  RouteEditorMap: (p: { points: RoutePoint[]; onAddPoint: (q: RoutePoint) => void; onAddMark: (lat: number, lon: number) => void; onRemovePoint: (i: number) => void }) => (
    <div>
      <button type="button" onClick={() => p.onAddPoint({ lat: 47 + p.points.length * 0.01, lon: 11 })}>map: add point</button>
      <button type="button" onClick={() => p.onAddMark(47.005, 11)}>map: add mark</button>
      <button type="button" onClick={() => p.onRemovePoint(0)}>map: remove the first point</button>
      <span data-testid="map-points">{p.points.map((q) => q.lat.toFixed(2)).join(' ')}</span>
    </div>
  ),
}))

afterEach(() => vi.unstubAllGlobals())

const now = Math.floor(Date.now() / 1000)
const me = fixtureMe({ server: { version: 'dev', sync: true, tiles: true } })

function Page({ children }: { children: ReactNode }) {
  const [slot, setSlot] = useState<HTMLDivElement | null>(null)
  return (
    <ToastProvider>
      <div ref={setSlot} data-testid="header" />
      <HeaderSlotContext.Provider value={slot}>{children}</HeaderSlotContext.Provider>
    </ToastProvider>
  )
}

const watch = { id: 1, unit_id: 3912345678, product: 4536, kind: 'watch', model: 'Fenix 8', name: 'fenix 8 - 47mm', nickname: '', firmware: '',
  address: 'C0:FF:EE:12:34:56', after_fetch: 'keep', paused: false, usb_auto: false, delete_support: '', battery: null, current: true,
  owned_from: 0, owned_to: null } as unknown as Device

function route(over: Partial<PlannedRoute> = {}): PlannedRoute {
  return {
    id: 1, name: 'Ridge', sport: 'hiking', distance_m: 2224, ascent_m: 200, descent_m: 100, bounds: null, polyline: '', marks: [],
    created_at: now - 3600, updated_at: now - 3600, watches: [],
    points: [{ lat: 47, lon: 11, alt: 900 }, { lat: 47.01, lon: 11, alt: 1100 }, { lat: 47.02, lon: 11 }], ...over,
  }
}

/** api answers the route routes from rs; writes are recorded and answered with answer(). */
function api(rs: PlannedRoute[], answer: () => PlannedRoute = () => rs[0] ?? route()) {
  const writes: { method: string; path: string; body: unknown }[] = []
  const fn = stubApi({
    '/api/routes': json(rs.map((r) => ({ ...r, points: undefined }))),
    '/api/routes/1': json(rs[0] ?? null),
    '/api/devices': json([watch]),
  })
  const base = fn.getMockImplementation() as (url: string, init?: RequestInit) => Promise<Response>
  fn.mockImplementation(async (url: string, init?: RequestInit) => {
    if (init?.method && init.method !== 'GET') {
      writes.push({ method: init.method, path: new URL(url, 'http://localhost').pathname, body: init.body ? JSON.parse(String(init.body)) : undefined })
      return init.method === 'DELETE' ? new Response(null, { status: 204 }) : json(answer())()
    }
    return base(url, init)
  })
  return writes
}

const at = (path: string) =>
  renderWith(
    <Page>
      <RouterRoutes>
        <Route path="/training/routes" element={<Routes />} />
        <Route path="/training/routes/new" element={<RouteEditor />} />
        <Route path="/training/routes/:id" element={<RouteEditor />} />
      </RouterRoutes>
    </Page>,
    { path, me },
  )

describe('Routes', () => {
  it('lists the planned routes with where each stands on the watch', async () => {
    api([route({ watches: [{ device_id: 1, want: true, state: 'on_watch', at: now - 600 }] }), route({ id: 2, name: 'Lake', sport: 'trail_running', watches: [] })])
    at('/training/routes')
    const list = await screen.findByRole('list', { name: 'Planned routes' })
    expect(within(list).getByText('Ridge')).toBeTruthy()
    expect(within(list).getByText(/fenix 8.*: on the watch \(10 min ago\)/i)).toBeTruthy()
    expect(within(list).getByText(/^Trail running · /)).toBeTruthy()
    expect(within(list).getByText('not sent to a watch yet')).toBeTruthy()
  })

  it('says how to start without routes', async () => {
    api([])
    at('/training/routes')
    expect(await screen.findByText('No planned routes')).toBeTruthy()
  })
})

describe('RouteEditor', () => {
  it('draws a new route, saves it and opens it', async () => {
    const writes = api([], () => route({ id: 7, name: 'Morning loop', points: [] }))
    at('/training/routes/new')
    fireEvent.change(await screen.findByRole('textbox', { name: 'Name' }), { target: { value: 'Morning loop' } })
    const header = screen.getByTestId('header')
    const save = within(header).getByRole('button', { name: 'Save route' }) as HTMLButtonElement
    expect(save.disabled).toBe(true)
    fireEvent.click(screen.getByRole('button', { name: 'map: add point' }))
    fireEvent.click(screen.getByRole('button', { name: 'map: add point' }))
    fireEvent.click(screen.getByRole('button', { name: 'map: add point' }))
    expect(screen.getByTestId('map-points').textContent).toBe('47.00 47.01 47.02')
    fireEvent.click(within(header).getByRole('button', { name: 'Undo' }))
    expect(screen.getByTestId('map-points').textContent).toBe('47.00 47.01')
    expect(within(screen.getByLabelText('The route so far')).getByText('2')).toBeTruthy()
    fireEvent.click(screen.getByRole('radio', { name: /Add marks/ }))
    fireEvent.click(screen.getByRole('button', { name: 'map: add mark' }))
    fireEvent.change(screen.getByRole('combobox', { name: 'Mark 1: type' }), { target: { value: 'summit' } })
    fireEvent.click(save)
    await waitFor(() => expect(writes[0]).toEqual({ method: 'POST', path: '/api/routes', body: {
      name: 'Morning loop', sport: 'hiking', points: [{ lat: 47, lon: 11 }, { lat: 47.01, lon: 11 }],
      marks: [{ type: 'summit', name: '', lat: 47.005, lon: 11 }],
    } }))
    await waitFor(() => expect(where.path).toBe('/training/routes/7'))
  })

  it('opens a new route once saved, without the leave guard stopping it (data router)', async () => {
    api([], () => route({ id: 7, name: 'Guarded', points: [] }))
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    qc.setQueryData(keys.me, me)
    const router = createMemoryRouter([
      { path: '/training/routes/new', element: <Page><RouteEditor /></Page> },
      { path: '/training/routes/:id', element: <Page><RouteEditor /></Page> },
    ], { initialEntries: ['/training/routes/new'] })
    render(<QueryClientProvider client={qc}><RouterProvider router={router} /></QueryClientProvider>)
    fireEvent.change(await screen.findByRole('textbox', { name: 'Name' }), { target: { value: 'Guarded' } })
    fireEvent.click(screen.getByRole('button', { name: 'map: add point' }))
    fireEvent.click(screen.getByRole('button', { name: 'map: add point' }))
    fireEvent.click(within(screen.getByTestId('header')).getByRole('button', { name: 'Save route' }))
    await waitFor(() => expect(router.state.location.pathname).toBe('/training/routes/7'))
    expect(screen.queryByText('Leave without saving?')).toBeNull()
  })

  it('changes a saved route, sends it to the watch and deletes it after asking', async () => {
    const r = route()
    const writes = api([r], () => ({ ...r, watches: [{ device_id: 1, want: true, state: 'waiting' }] }))
    at('/training/routes/1')
    const send = await screen.findByRole('switch', { name: /Send to fenix 8/i })
    fireEvent.click(send)
    await waitFor(() => expect(writes[0]).toEqual({ method: 'PUT', path: '/api/routes/1/watches/1', body: { on: true } }))
    expect(await screen.findByText('goes to the watch at the next sync')).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: /Reverse/ }))
    expect(screen.getByTestId('map-points').textContent).toBe('47.02 47.01 47.00')
    expect((screen.getByRole('switch', { name: /Send to fenix 8/i }) as HTMLButtonElement).disabled).toBe(true) // save first
    fireEvent.click(within(screen.getByTestId('header')).getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(writes[1]?.method).toBe('PATCH'))
    expect((writes[1].body as { points: RoutePoint[] }).points[0].lat).toBe(47.02)

    fireEvent.click(screen.getByRole('button', { name: /Delete/ }))
    const dialog = await screen.findByRole('alertdialog')
    expect(writes).toHaveLength(2)
    fireEvent.click(within(dialog).getByRole('button', { name: 'Delete the route' }))
    await waitFor(() => expect(writes[2]).toEqual({ method: 'DELETE', path: '/api/routes/1', body: undefined }))
    await waitFor(() => expect(where.path).toBe('/training/routes'))
  })
})
