// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { request } from '../client'
import { keys } from '../keys'
import type { Calendar, CalendarAccount, CalendarEventBody, CalendarEventItem, Plan, WatchCalendarPreview } from '../types'

/** useCalendar is the days from..to that hold anything (at most 93 days). */
export function useCalendar(from: string, to: string) {
  return useQuery({
    queryKey: keys.calendar(from, to),
    queryFn: () => request<Calendar>('GET', `/calendar?from=${from}&to=${to}`),
    placeholderData: keepPreviousData,
  })
}

/** usePlanActions puts library workouts on days, moves and removes them; the calendar (and the
 * glance's workout for today) refetch afterwards. */
export function usePlanActions() {
  const qc = useQueryClient()
  const refresh = () => qc.invalidateQueries({ queryKey: keys.calendarAll })
  return {
    add: useMutation({
      mutationFn: (v: { day: string; workout_id: number; note?: string }) => request<Plan>('POST', '/plans', v),
      onSettled: refresh,
    }),
    move: useMutation({
      mutationFn: (v: { id: number; day: string }) => request<Plan>('PATCH', `/plans/${v.id}`, { day: v.day }),
      onSettled: refresh,
    }),
    note: useMutation({
      mutationFn: (v: { id: number; note: string }) => request<Plan>('PATCH', `/plans/${v.id}`, { note: v.note }),
      onSettled: refresh,
    }),
    remove: useMutation({
      mutationFn: (id: number) => request<void>('DELETE', `/plans/${id}`),
      onSettled: refresh,
    }),
  }
}

/** useCalendarAccounts lists the user's CalDAV accounts with their calendars. */
export function useCalendarAccounts() {
  return useQuery({ queryKey: keys.calendarAccounts, queryFn: () => request<CalendarAccount[]>('GET', '/calendar/accounts') })
}

/** useWatchCalendar is what the watches get when they ask for their calendar now. */
export function useWatchCalendar() {
  return useQuery({ queryKey: keys.watchCalendar, queryFn: () => request<WatchCalendarPreview>('GET', '/calendar/watch-preview') })
}

/** useCalendarAccountActions adds, changes, fetches and removes accounts and switches calendars;
 * the accounts, the preview and the Calendar page refetch afterwards. */
export function useCalendarAccountActions() {
  const qc = useQueryClient()
  const refresh = () => {
    void qc.invalidateQueries({ queryKey: keys.calendarAccounts })
    void qc.invalidateQueries({ queryKey: keys.calendarAll })
  }
  return {
    add: useMutation({
      mutationFn: (v: { url: string; username: string; password: string }) => request<CalendarAccount>('POST', '/calendar/accounts', v),
      onSuccess: refresh,
    }),
    change: useMutation({
      mutationFn: (v: { id: number; url?: string; username?: string; password?: string }) =>
        request<CalendarAccount>('PATCH', `/calendar/accounts/${v.id}`, { url: v.url, username: v.username, password: v.password }),
      onSuccess: refresh,
    }),
    fetch: useMutation({
      mutationFn: (id: number) => request<CalendarAccount>('POST', `/calendar/accounts/${id}/refresh`),
      onSettled: refresh,
    }),
    remove: useMutation({
      mutationFn: (id: number) => request<void>('DELETE', `/calendar/accounts/${id}`),
      onSettled: refresh,
    }),
    toggle: useMutation({
      mutationFn: (v: { id: number; enabled: boolean }) => request<CalendarAccount>('PATCH', `/calendar/sources/${v.id}`, { enabled: v.enabled }),
      onSettled: refresh,
    }),
  }
}

/** useCalendarEventActions adds, changes and deletes events in the user's own calendars (written
 * to the CalDAV server); the Calendar page, the accounts and the watch preview refetch. */
export function useCalendarEventActions() {
  const qc = useQueryClient()
  const refresh = () => {
    void qc.invalidateQueries({ queryKey: keys.calendarAll })
    void qc.invalidateQueries({ queryKey: keys.calendarAccounts })
  }
  return {
    create: useMutation({
      mutationFn: (v: { source: number; body: CalendarEventBody }) => request<CalendarEventItem>('POST', `/calendar/sources/${v.source}/events`, v.body),
      onSettled: refresh,
    }),
    update: useMutation({
      mutationFn: (v: { ref: string; body: CalendarEventBody }) => request<CalendarEventItem>('PATCH', `/calendar/events/${v.ref}`, v.body),
      onSettled: refresh,
    }),
    remove: useMutation({
      mutationFn: (ref: string) => request<void>('DELETE', `/calendar/events/${ref}`),
      onSettled: refresh,
    }),
  }
}
