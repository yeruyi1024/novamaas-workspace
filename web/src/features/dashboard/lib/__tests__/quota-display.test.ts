import { expect, test, vi } from 'vitest'

import { useSystemConfigStore } from '@/stores/system-config-store'

import { processChartData } from '../charts'

test('CNY dashboard totals round once after summing integer quota across models', () => {
  const original = useSystemConfigStore.getState()
  vi.spyOn(useSystemConfigStore, 'getState').mockReturnValue({
    ...original,
    config: {
      ...original.config,
      currency: {
        ...original.config.currency,
        quotaDisplayType: 'CNY',
        quotaPerUnit: 500000,
        usdExchangeRate: 7,
      },
    },
  })
  const chart = processChartData([
    { created_at: 172800, model_name: 'a', quota: 1000, count: 1 },
    { created_at: 172800, model_name: 'b', quota: 1000, count: 1 },
  ])
  expect(chart.totalQuotaDisplay).toBe('¥0.03')
  expect(chart.totalCountDisplay).toBe('2')
})
