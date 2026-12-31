import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { I18nextProvider, initReactI18next } from 'react-i18next'
import { test, expect } from 'vitest'

import { quotaUnitsToDollars } from '@/lib/format'
import {
  useSystemConfigStore,
  DEFAULT_CURRENCY_CONFIG,
} from '@/stores/system-config-store'

import { money, rankModels, type Usage } from '../../agent-console'
import { DailyChart, ModelRanking } from '../agent-usage'

const i18n = createInstance()
await i18n
  .use(initReactI18next)
  .init({ lng: 'en', resources: { en: { translation: {} } } })
const sample = { quota: 1, tokens: 12, calls: 1 }
const usage: Usage = {
  start: 1,
  end: 5,
  updated_at: 5,
  timezone: 'Asia/Shanghai',
  total: sample,
  days: [
    { ...sample, date: '2026-01-01', available: false },
    { ...sample, date: '2026-01-02', available: true },
  ],
  models: { 'model & a': sample, b: { ...sample, quota: -2 } },
}

test('CNY usage rounds charges and refunds to fen without rounding the underlying amount', (ctx) => {
  const store = useSystemConfigStore.getState()
  ctx.onTestFinished(() => store.setConfig(store.config))
  store.setConfig({
    currency: {
      ...DEFAULT_CURRENCY_CONFIG,
      quotaDisplayType: 'CNY',
      quotaPerUnit: 500000,
      usdExchangeRate: 7,
    },
  })
  expect(quotaUnitsToDollars(1)).toBe(0.000014)
  expect(quotaUnitsToDollars(-1)).toBe(-0.000014)
  expect(money(1)).toBe('¥0.00')
  expect(money(-1)).toBe('¥0.00')
  expect(money(5714)).toBe('¥0.08')
  expect(money(-5714)).toBe('-¥0.08')
  expect(money(71429)).toBe('¥1')
})
test('keyboard focus shows data gaps and the daily and ranking selectors work independently', async () => {
  const user = userEvent.setup()
  render(
    <I18nextProvider i18n={i18n}>
      <DailyChart usage={usage} />
      <ModelRanking usage={usage} />
    </I18nextProvider>
  )
  await user.selectOptions(screen.getByLabelText('Daily usage'), 'tokens')
  expect(screen.getByLabelText('Model usage')).toHaveValue('quota')
  await user.tab()
  expect(
    screen.getByRole('button', { name: /2026-01-01.*Data unavailable/ })
  ).toHaveFocus()
  expect(screen.getByText(/2026-01-01.*Data unavailable/)).toBeVisible()
  expect(screen.getByText('Today')).toHaveClass('whitespace-nowrap')
})
test('a refund hides percentages and model names do not open filtered logs', () => {
  const full = { ...usage, days: usage.days.slice(1) }
  render(
    <I18nextProvider i18n={i18n}>
      <ModelRanking usage={full} />
    </I18nextProvider>
  )
  expect(screen.queryByText(/%/)).toBeNull()
  expect(screen.getByText('model & a')).toBeVisible()
  expect(screen.queryByRole('link')).toBeNull()
  expect(
    rankModels({ zero: { quota: 0, calls: 1, tokens: 2 } }, 'quota').percent
  ).toBe(false)
})

test('the longest bar shows its share of all spend and the Other disclosure preserves every model', async () => {
  const user = userEvent.setup()
  const models = Object.fromEntries(
    [4, 2, 2, 1, 1, 1, 1].map((quota, i) => [
      `model-${i}`,
      { ...sample, quota },
    ])
  )
  render(
    <I18nextProvider i18n={i18n}>
      <ModelRanking usage={{ ...usage, days: usage.days.slice(1), models }} />
    </I18nextProvider>
  )
  expect(screen.getByText('33.3%')).toBeVisible()
  expect(screen.getByRole('meter', { name: 'model-0' })).toHaveAttribute(
    'aria-valuenow',
    '33.3'
  )
  expect(screen.getByText('model-6')).not.toBeVisible()
  await user.click(screen.getByText('Other'))
  expect(screen.getByText('model-6')).toBeVisible()
})
