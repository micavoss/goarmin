// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

import L from 'leaflet'
import 'leaflet/dist/leaflet.css'
import { useEffect, useRef } from 'react'
import { useMe } from '../api/hooks/auth'
import type { RouteMark, RoutePoint } from '../api/types'
import { osmAttribution } from './ActivityMap'

/** Points are draggable up to this many; a longer route (an import, an activity) is drawn as a line. */
export const maxHandles = 400

/** The view a map without a route opens on: central Europe. */
const fallbackView: { center: L.LatLngTuple; zoom: number } = { center: [50, 10], zoom: 5 }

/**
 * RouteEditorMap is the map a route is drawn on: in draw mode a click adds a point at the end, in
 * mark mode a mark. Points (up to maxHandles) and marks can be dragged; a double click removes a
 * point. The view fits the route when it first has one, and stays put while it is edited.
 */
export function RouteEditorMap({ points, marks, mode, onAddPoint, onMovePoint, onRemovePoint, onAddMark, onMoveMark, height = 560, label }: {
  points: RoutePoint[]
  marks: RouteMark[]
  mode: 'draw' | 'mark'
  onAddPoint: (p: RoutePoint) => void
  onMovePoint: (i: number, p: RoutePoint) => void
  onRemovePoint: (i: number) => void
  onAddMark: (lat: number, lon: number) => void
  onMoveMark: (i: number, lat: number, lon: number) => void
  height?: number
  label: string
}) {
  const server = useMe().data?.server.map
  const credit = server?.attribution || osmAttribution
  const dark = !!server?.dark
  const box = useRef<HTMLDivElement>(null)
  const map = useRef<L.Map | null>(null)
  const layer = useRef<L.LayerGroup | null>(null)
  const fitted = useRef(false)
  // The handlers change with every render; the map's listeners read them through a ref.
  const cb = useRef({ mode, onAddPoint, onMovePoint, onRemovePoint, onAddMark, onMoveMark })
  cb.current = { mode, onAddPoint, onMovePoint, onRemovePoint, onAddMark, onMoveMark }

  useEffect(() => {
    if (!box.current) return
    const m = L.map(box.current, { zoomControl: true, attributionControl: true, doubleClickZoom: false, scrollWheelZoom: false })
    m.attributionControl.setPrefix(false)
    L.tileLayer('/tiles/{s}/{z}/{x}/{y}.png', { subdomains: 'abc', maxZoom: 19, attribution: credit }).addTo(m)
    m.setView(fallbackView.center, fallbackView.zoom)
    layer.current = L.layerGroup().addTo(m)
    m.on('click', (e: L.LeafletMouseEvent) => {
      const { lat, lng } = e.latlng.wrap()
      if (cb.current.mode === 'mark') cb.current.onAddMark(lat, lng)
      else cb.current.onAddPoint({ lat, lon: lng })
    })
    const wheel = (e: WheelEvent) => {
      if (!(e.ctrlKey || e.metaKey)) return
      e.preventDefault()
      m.setZoom(m.getZoom() + (e.deltaY < 0 ? 1 : -1))
    }
    const el = box.current
    el.addEventListener('wheel', wheel, { passive: false })
    map.current = m
    return () => {
      el.removeEventListener('wheel', wheel)
      m.remove()
      map.current = null
    }
  }, [credit])

  useEffect(() => {
    const m = map.current
    const g = layer.current
    if (!m || !g) return
    g.clearLayers()
    const ll = points.map((p) => [p.lat, p.lon] as L.LatLngTuple)
    if (ll.length > 1) L.polyline(ll, { className: 'goarmin-route-line', weight: 4, opacity: 0.95, interactive: false }).addTo(g)
    const handles = points.length <= maxHandles
    points.forEach((p, i) => {
      const end = i === 0 ? ' goarmin-handle-start' : i === points.length - 1 ? ' goarmin-handle-end' : ''
      if (!handles && !end) return
      const h = L.marker([p.lat, p.lon], {
        draggable: handles, keyboard: false, title: i === 0 ? 'Start' : i === points.length - 1 ? 'Finish' : `Point ${i + 1}`,
        icon: L.divIcon({ className: `goarmin-handle${end}`, iconSize: [12, 12] }),
      })
      h.on('dragend', () => {
        const { lat, lng } = h.getLatLng().wrap()
        cb.current.onMovePoint(i, { ...p, lat, lon: lng })
      })
      h.on('dblclick', (e) => {
        L.DomEvent.stop(e)
        cb.current.onRemovePoint(i)
      })
      h.on('click', (e) => L.DomEvent.stop(e))
      h.addTo(g)
    })
    marks.forEach((mk, i) => {
      const h = L.marker([mk.lat, mk.lon], {
        draggable: true, keyboard: false, title: mk.name || mk.type,
        icon: L.divIcon({ className: 'goarmin-route-mark', html: `<span>${i + 1}</span>`, iconSize: [20, 20] }),
      })
      h.on('dragend', () => {
        const { lat, lng } = h.getLatLng().wrap()
        cb.current.onMoveMark(i, lat, lng)
      })
      h.on('click', (e) => L.DomEvent.stop(e))
      h.addTo(g)
    })
    if (!fitted.current && ll.length > 1) {
      m.fitBounds(L.latLngBounds(ll), { padding: [32, 32] })
      fitted.current = true
    }
  }, [points, marks])

  return (
    <div ref={box} role="application" aria-label={label}
      className={`goarmin-map w-full${dark ? ' goarmin-map-dark' : ''}${mode === 'mark' ? ' goarmin-map-mark' : ' goarmin-map-draw'}`} style={{ height }} />
  )
}
