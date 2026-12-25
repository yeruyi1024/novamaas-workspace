import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { AxiosError } from 'axios'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { PricingCurrencyProvider } from '../pricing-currency-view'
import { RatioSettingsCard } from '../ratio-settings-card'

const original = api.defaults.adapter
afterEach(() => {
  api.defaults.adapter = original
})

it.each([1, 2])(
  'retains the currency draft when option write %i fails, retrying only unconfirmed changes',
  async (failedWrite) => {
    const writes: string[] = []
    api.defaults.adapter = async (config) => {
      if (config.method === 'put') {
        writes.push(JSON.parse(config.data).key)
        if (writes.length === failedWrite) {
          throw new AxiosError('service unavailable')
        }
      }
      return {
        config,
        status: 200,
        statusText: 'OK',
        headers: {},
        data: { success: true },
      }
    }
    const client = new QueryClient({
      defaultOptions: { queries: { gcTime: 0 } },
    })
    const invalidate = vi.spyOn(client, 'invalidateQueries')
    render(
      <QueryClientProvider client={client}>
        <PricingCurrencyProvider platform='CNY' rate={7}>
          <RatioSettingsCard
            visibleTabs={['models']}
            toolPricesDefault='{}'
            groupDefaults={{
              GroupRatio: '{}',
              TopupGroupRatio: '{}',
              UserUsableGroups: '{}',
              GroupGroupRatio: '{}',
              AutoGroups: '[]',
              MaxTokenAutoGroups: 5,
              DefaultUseAutoGroup: false,
              GroupSpecialUsableGroup: '{}',
            }}
            modelDefaults={{
              ModelPrice: '{"demo":0.1}',
              ModelCNYPrice: '{}',
              ModelRatio: '{}',
              CacheRatio: '{}',
              CreateCacheRatio: '{}',
              CompletionRatio: '{}',
              ImageRatio: '{}',
              AudioRatio: '{}',
              AudioCompletionRatio: '{}',
              ExposeRatioEnabled: false,
              BillingMode: '{}',
              BillingExpr: '{}',
              VideoPricing: '{}',
              TimePricing: '{}',
            }}
          />
        </PricingCurrencyProvider>
      </QueryClientProvider>
    )
    const user = userEvent.setup()
    await user.click(await screen.findByText('demo'))
    const price = screen.getByPlaceholderText('0.01')
    expect(price).toHaveValue('0.7')
    fireEvent.change(price, { target: { value: '0.123456789012345' } })
    const save = () => screen.getByRole('button', { name: 'Save model prices' })
    await user.click(save())
    await waitFor(() =>
      expect(invalidate).toHaveBeenCalledWith({
        queryKey: ['system-options'],
        refetchType: 'none',
      })
    )
    expect(price).toHaveValue('0.123456789012345')
    await user.click(save())
    await waitFor(() =>
      expect(invalidate).toHaveBeenCalledWith({
        queryKey: ['system-options'],
        refetchType: 'active',
      })
    )
    expect(writes).toEqual(
      failedWrite === 1
        ? ['ModelCNYPrice', 'ModelCNYPrice', 'ModelPrice']
        : ['ModelCNYPrice', 'ModelPrice', 'ModelPrice']
    )
  }
)
