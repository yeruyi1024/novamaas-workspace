import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { useState } from 'react'
import { I18nextProvider, initReactI18next } from 'react-i18next'
import { expect, test } from 'vitest'

import type { Period, Usage } from '../../agent-console'
import { AgentSummary } from '../agent-summary'

const i18n = createInstance()
await i18n
  .use(initReactI18next)
  .init({ lng: 'en', resources: { en: { translation: {} } } })
const total = { quota: 500000, calls: 42, tokens: 7023 }
const data: Usage = {
  start: 1,
  end: 2,
  updated_at: 2,
  timezone: 'Asia/Shanghai',
  days: [{ ...total, date: '2026-02-01', available: true }],
  total,
  models: {},
}

function Sample({ usage }: { usage?: Usage }) {
  const [period, setPeriod] = useState<Period>('7d')
  return (
    <I18nextProvider i18n={i18n}>
      <AgentSummary
        period={period}
        onChange={setPeriod}
        usage={usage}
        canLogs={!!usage}
        canWallet={false}
        wallet={{
          settings: null,
          models: [],
          has_usage: false,
          initialized: false,
          preference: 'subscription_first',
          wallet: 2000000,
          plans: [
            {
              id: 1,
              title: 'Plan A',
              remaining: 800000,
              unlimited: false,
              expires: 2000000000,
            },
          ],
        }}
      />
    </I18nextProvider>
  )
}

test('period selection highlights one range, with the four figures on two rows on narrow screens', async () => {
  const user = userEvent.setup()
  const { container } = render(<Sample usage={data} />)
  expect(container.querySelector('dl')).toHaveClass(
    'grid-cols-2',
    'sm:grid-cols-4'
  )
  expect(screen.getByText('42')).toBeVisible()
  expect(screen.getByText((7023).toLocaleString())).toBeVisible()
  expect(screen.getByRole('link', { name: 'Usage details' })).toHaveAttribute(
    'href',
    expect.stringContaining('source=agent')
  )
  await user.click(screen.getByRole('button', { name: 'Last 30 days' }))
  expect(screen.getByRole('button', { pressed: true })).toHaveTextContent(
    'Last 30 days'
  )
  expect(screen.getByRole('button', { name: 'Last 7 days' })).toHaveAttribute(
    'aria-pressed',
    'false'
  )
})

test('a missing period does not invent zero totals and the plans remain accessible', async () => {
  const user = userEvent.setup()
  render(<Sample />)
  expect(screen.getAllByText('—')).toHaveLength(3)
  expect(screen.queryByRole('link')).toBeNull()
  await user.click(screen.getByRole('button', { name: /Subscriptions/ }))
  expect(await screen.findByText('Plan A')).toBeVisible()
  await user.keyboard('{Escape}')
  expect(screen.getByRole('button', { name: /Subscriptions/ })).toHaveAttribute(
    'aria-expanded',
    'false'
  )
})
