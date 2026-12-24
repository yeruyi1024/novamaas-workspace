import { expect, it } from 'vitest'

import { currentWindow, scheduleError, weekdayLabel } from '../weekly-schedule'

const windowRule = {
  start: '22:00',
  end: '06:00',
  weekdays: [6],
  multiplier: 0.4,
}
const schedule = {
  enabled: true,
  timezone: 'Asia/Shanghai',
  rules: [windowRule],
}
it('uses the start weekday for a Saturday window ending on Sunday and excludes its end', () => {
  expect(currentWindow(schedule, new Date('2026-12-26T14:00Z'))).toEqual(
    windowRule
  )
  expect(currentWindow(schedule, new Date('2026-12-26T21:59Z'))).toEqual(
    windowRule
  )
  expect(currentWindow(schedule, new Date('2026-12-26T22:00Z'))).toBeUndefined()
  expect(
    scheduleError(
      {
        ...schedule,
        rules: [
          windowRule,
          { ...windowRule, weekdays: [0], start: '05:59', end: '08:00' },
        ],
      },
      true
    )
  ).toBe('Time windows overlap')
})
it('rejects invalid zones and prices without treating zero as a free period', () => {
  expect(scheduleError({ ...schedule, timezone: 'invalid' }, true)).toBe(
    'Invalid time zone'
  )
  expect(
    scheduleError(
      { ...schedule, rules: [{ ...windowRule, multiplier: 0 }] },
      true
    )
  ).toMatch(/Multiplier/)
  expect(scheduleError(schedule, true)).toBeUndefined()
})
it('formats Monday using the Chinese language identifier used by the dashboard', () => {
  expect(weekdayLabel(1, 'zhCN')).toBe('周一')
})
