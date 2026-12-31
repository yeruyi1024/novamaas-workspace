import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import {
  formatBillingCurrencyFromUSD,
  formatLocalCurrencyAmount,
  formatQuotaWithCurrency,
} from '../currency'
import { formatLogQuota, formatQuota } from '../format'

const original = useSystemConfigStore.getState()
const currency = {
  ...DEFAULT_CURRENCY_CONFIG,
  usdExchangeRate: 7,
  quotaPerUnit: 500000,
}
function setDisplay(quotaDisplayType: typeof currency.quotaDisplayType) {
  vi.spyOn(useSystemConfigStore, 'getState').mockReturnValue({
    ...original,
    config: { ...original.config, currency: { ...currency, quotaDisplayType } },
  })
}
beforeEach(() => setDisplay('CNY'))
afterEach(() => vi.restoreAllMocks())

test('wallet, log, and price views round a CNY amount to fen without applying a minimum charge', () => {
  expect(formatLogQuota(5714)).toBe('¥0.08')
  expect(formatQuota(5714)).toBe('¥0.08')
  expect(formatLogQuota(-22858)).toBe('-¥0.32')
  expect(formatBillingCurrencyFromUSD(0.085714, { digitsSmall: 6 })).toBe(
    '¥0.6'
  )
  expect(formatLocalCurrencyAmount(1.005)).toBe('¥1.01')
  expect(formatLocalCurrencyAmount(-1.005)).toBe('-¥1.01')
  expect(formatLocalCurrencyAmount(0.00499)).toBe('¥0.00')
  expect(formatLocalCurrencyAmount(-0.00499)).toBe('¥0.00')
  expect(formatLocalCurrencyAmount(0.005)).toBe('¥0.01')
  expect(formatQuotaWithCurrency(5714, { showSymbol: false })).toBe('0.08')
})

test('USD logs and integer quotas retain their respective precision', () => {
  setDisplay('USD')
  expect(formatLogQuota(5714)).toBe('$0.011428')
  setDisplay('TOKENS')
  expect(formatLogQuota(5714)).toBe('5714')
})
