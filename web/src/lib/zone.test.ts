// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

import { describe, expect, it } from 'vitest'
import { zonedParts, zonedUnix } from './zone'

describe('zoned times', () => {
  it('round-trips wall times in a zone, through the year', () => {
    const year = new Date().getUTCFullYear()
    for (let m = 1; m <= 12; m++) {
      const day = `${year}-${String(m).padStart(2, '0')}-15`
      for (const tz of ['Europe/Berlin', 'America/New_York', 'UTC', 'Asia/Kolkata']) {
        const t = zonedUnix(day, '09:30', tz)
        expect(zonedParts(t, tz)).toEqual({ day, time: '09:30' })
      }
    }
  })

  it('knows the offset of each zone', () => {
    const day = `${new Date().getUTCFullYear()}-01-15`
    expect(zonedUnix(day, '12:00', 'UTC') - zonedUnix(day, '12:00', 'Europe/Berlin')).toBe(3600)
    expect(zonedUnix(day, '12:00', 'Asia/Kolkata') - zonedUnix(day, '12:00', 'UTC')).toBe(-19800)
  })
})
