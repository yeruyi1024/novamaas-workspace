import { t } from 'i18next'
import { z } from 'zod'

import { toIntlLocale } from '@/i18n/languages'

export const weeklySchema = z.object({
  enabled: z.boolean(),
  timezone: z.string(),
  rules: z.array(
    z.object({
      start: z.string(),
      end: z.string(),
      weekdays: z.array(z.number().int().min(0).max(6)),
      name: z.string().optional(),
      multiplier: z.number().optional(),
    })
  ),
})

export type WeeklySchedule = z.infer<typeof weeklySchema>
export type WindowRule = WeeklySchedule['rules'][number]

export const emptySchedule: WeeklySchedule = {
  enabled: false,
  timezone: 'Asia/Shanghai',
  rules: [],
}

function minutes(clock: string) {
  const [hour, minute] = clock.split(':').map(Number)
  return hour * 60 + minute
}

export function scheduleError(schedule: WeeklySchedule, pricing: boolean) {
  if (!schedule.enabled && !schedule.rules.length) return
  if (!schedule.timezone || /^[+-]/.test(schedule.timezone)) {
    return t('Invalid time zone')
  }
  try {
    new Intl.DateTimeFormat('en', { timeZone: schedule.timezone })
  } catch {
    return t('Invalid time zone')
  }
  if (!schedule.rules.length) return t('Add a time window')
  const clock = /^(?:[01]\d|2[0-3]):[0-5]\d$/
  const occupied = new Set<number>()
  for (const rule of schedule.rules) {
    if (
      !rule.weekdays.length ||
      !clock.test(rule.start) ||
      !(clock.test(rule.end) || rule.end === '24:00') ||
      rule.start === rule.end
    ) {
      return t('Check weekdays and times')
    }
    if (
      pricing &&
      !(
        rule.multiplier &&
        rule.multiplier >= 0.000001 &&
        rule.multiplier <= 100
      )
    ) {
      return t('Multiplier must be between 0.000001 and 100')
    }
    const start = minutes(rule.start)
    const end = minutes(rule.end) + (rule.end < rule.start ? 1440 : 0)
    for (const day of rule.weekdays) {
      for (let m = start; m < end; m++) {
        const key = (day * 1440 + m) % 10080
        if (occupied.has(key)) return t('Time windows overlap')
        occupied.add(key)
      }
    }
  }
}

const clocks = new Map<string, Intl.DateTimeFormat>()

export function currentWindow(schedule: WeeklySchedule | undefined, now: Date) {
  if (!schedule?.enabled) return
  let clock = clocks.get(schedule.timezone)
  if (!clock) {
    try {
      clock = new Intl.DateTimeFormat('en-US', {
        timeZone: schedule.timezone,
        weekday: 'short',
        hour: '2-digit',
        minute: '2-digit',
        hourCycle: 'h23',
      })
      clocks.set(schedule.timezone, clock)
    } catch {
      return
    }
  }
  const parts = Object.fromEntries(
    clock.formatToParts(now).map((p) => [p.type, p.value])
  )
  const day = ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat'].indexOf(
    parts.weekday
  )
  const time = `${parts.hour}:${parts.minute}`
  return schedule.rules.find((rule) => {
    if (rule.start < rule.end) {
      return (
        rule.weekdays.includes(day) && rule.start <= time && time < rule.end
      )
    }
    return (
      (time >= rule.start && rule.weekdays.includes(day)) ||
      (time < rule.end && rule.weekdays.includes((day + 6) % 7))
    )
  })
}

export function weekdayLabel(day: number, locale: string) {
  return new Date(Date.UTC(2023, 0, 1 + day)).toLocaleDateString(
    toIntlLocale(locale),
    {
      weekday: 'short',
      timeZone: 'UTC',
    }
  )
}
