// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { request } from '../client'
import { keys } from '../keys'
import type { PlannedRoute, RouteMark, RoutePoint, RouteSport } from '../types'
import { nullOn404 } from './training'

/** useRoutes lists the planned routes, newest change first, without their points. */
export function useRoutes() {
  return useQuery({ queryKey: keys.routes, queryFn: () => request<PlannedRoute[]>('GET', '/routes') })
}

/** useRoute is one planned route with its points (null when it is not there). */
export function useRoute(id: number) {
  return useQuery({ queryKey: keys.route(id), queryFn: () => nullOn404(request<PlannedRoute>('GET', `/routes/${id}`)), enabled: id > 0 })
}

export interface RouteInput {
  name: string
  sport: RouteSport
  points: RoutePoint[]
  marks: RouteMark[]
}

function useRouteMutation<V>(fn: (v: V) => Promise<PlannedRoute>) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: fn,
    onSuccess: (r) => {
      qc.setQueryData(keys.route(r.id), r)
      void qc.invalidateQueries({ queryKey: keys.routes, exact: true })
    },
  })
}

/** useSaveRoute creates a route (no id) or replaces one. */
export function useSaveRoute() {
  return useRouteMutation((v: { id?: number; route: RouteInput }) =>
    v.id ? request<PlannedRoute>('PATCH', `/routes/${v.id}`, v.route) : request<PlannedRoute>('POST', '/routes', v.route))
}

/** useRouteOnWatch sends a route to a watch at its next sync (which starts now), or stops. */
export function useRouteOnWatch(id: number) {
  return useRouteMutation((v: { device: number; on: boolean }) => request<PlannedRoute>('PUT', `/routes/${id}/watches/${v.device}`, { on: v.on }))
}

/** useImportRoute makes a route of a GPX file's text. */
export function useImportRoute() {
  return useRouteMutation((v: { gpx: string; sport: RouteSport }) =>
    request<PlannedRoute>('POST', `/routes/import?sport=${encodeURIComponent(v.sport)}`, undefined, { raw: v.gpx }))
}

/** useRouteFromActivity makes a route of an activity's track. */
export function useRouteFromActivity() {
  return useRouteMutation((activity: number) => request<PlannedRoute>('POST', `/activities/${activity}/route`))
}

/** useDeleteRoute deletes a route; what a watch has keeps it. */
export function useDeleteRoute() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (id: number) => request<void>('DELETE', `/routes/${id}`),
    onSuccess: (_, id) => {
      qc.removeQueries({ queryKey: keys.route(id) })
      void qc.invalidateQueries({ queryKey: keys.routes, exact: true })
    },
  })
}
