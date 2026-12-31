import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it } from 'vitest'

import { MediaRates } from '@/features/pricing/components/media-rates'
import type { MediaPricing } from '@/features/pricing/types'
import { api } from '@/lib/api'

import { SettingsPageProvider } from '../../components/settings-page-context'
import type { UpdateOptionRequest } from '../../types'
import { mediaKey, timeKey } from '../media-pricing'
import { PricingCurrencyProvider } from '../pricing-currency-view'
import { RatioSettingsCard } from '../ratio-settings-card'

const original = api.defaults.adapter
afterEach(() => {
  api.defaults.adapter = original
})

const other = {
  enabled: true,
  timezone: 'Asia/Shanghai',
  rules: [{ start: '12:00', end: '14:00', weekdays: [1], multiplier: 0.75 }],
}

function openEditor(
  prices: Record<string, MediaPricing> = {},
  failFirst = false
) {
  const writes: UpdateOptionRequest[] = []
  const options = [
    { key: mediaKey, value: JSON.stringify(prices) },
    { key: timeKey, value: JSON.stringify({ other }) },
  ]
  api.defaults.adapter = async (config) => {
    const models = config.url === '/api/channel/models_enabled'
    let success = true
    if (config.method === 'put') {
      const body: UpdateOptionRequest = JSON.parse(config.data)
      writes.push(body)
      success = !failFirst || writes.length !== 1
      if (success) {
        if (body.key === mediaKey) options[0].value = String(body.value)
        if (body.time_pricing) options[1].value = body.time_pricing
      }
    }
    return {
      config,
      status: 200,
      statusText: 'OK',
      headers: {},
      data: {
        success,
        message: success ? '' : 'Write rejected',
        data: models ? ['wan-prime', 'seedream'] : structuredClone(options),
      },
    }
  }
  const client = new QueryClient({ defaultOptions: { queries: { gcTime: 0 } } })
  render(
    <QueryClientProvider client={client}>
      <SettingsPageProvider
        titleStatusContainer={document.body}
        actionsContainer={null}
      >
        <PricingCurrencyProvider platform='CNY' rate={7}>
          <RatioSettingsCard
            visibleTabs={['models', 'unset-models']}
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
              ModelPrice: '{"base-only":0.1}',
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
      </SettingsPageProvider>
    </QueryClientProvider>
  )
  const user = userEvent.setup()
  async function saveMediaPrice() {
    await user.click(screen.getByRole('button', { name: 'Save changes' }))
    await user.click(await screen.findByRole('button', { name: 'Save' }))
  }
  return { writes, user, client, options, saveMediaPrice }
}

it('rounds CNY catalog prices without changing the saved rate or the editing preview', () => {
  const value: MediaPricing = {
    currency: 'CNY',
    mode: 'image',
    rates: [{ price: '0.079996' }],
  }
  const view = render(<MediaRates pricing={value} />)
  expect(screen.getByText('0.08')).toBeVisible()
  view.rerender(<MediaRates pricing={value} exact />)
  expect(screen.getByText('0.079996')).toBeVisible()
  view.rerender(<MediaRates pricing={{ ...value, currency: 'USD' }} />)
  expect(screen.getByText('0.079996')).toBeVisible()
})

it('reports missing prices and overlapping tiers, retaining exact input and output prices on retry', async () => {
  const { writes, user, saveMediaPrice } = openEditor(
    {
      demo: {
        currency: 'CNY',
        mode: 'image',
        input: '0.05',
        rates: [{ resolution: '2K', price: '0.160' }],
      },
    },
    true
  )
  await user.click(await screen.findByText('demo'))
  await user.click(await screen.findByRole('button', { name: 'Add rate' }))
  const review = screen.getByRole('button', { name: 'Save changes' })
  await user.click(review)
  expect(screen.getByRole('alert')).toHaveTextContent(
    'Check the price in row 2.'
  )
  await user.type(screen.getAllByLabelText('Output price')[1], '0')
  expect(screen.getByRole('alert')).toHaveTextContent('1 and 2 overlap')
  expect(writes).toHaveLength(0)
  await user.selectOptions(screen.getAllByLabelText('Resolution')[1], '4K')
  await user.click(review)
  const dialog = await screen.findByRole('alertdialog')
  expect(dialog).toHaveTextContent('0.160')
  await user.click(within(dialog).getByRole('button', { name: 'Save' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('Write rejected')
  expect(writes[0].time_pricing).toBeUndefined()
  expect(JSON.parse(String(writes[0].value)).demo).toMatchObject({
    input: '0.05',
    rates: [{ price: '0.160' }, { price: '0', resolution: '4K' }],
  })
  await saveMediaPrice()
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Save changes' })).toBeDisabled()
  )
  expect(writes[1]).toEqual(writes[0])
})

it('keeps per-mode drafts and guards model changes while searching', async () => {
  const { user, writes } = openEditor()
  await user.click(await screen.findByText('wan-prime'))
  await user.click(screen.getByText('Video per-second'))
  await user.selectOptions(
    screen.getByLabelText('Video per-second pricing'),
    'io_seconds'
  )
  await user.type(screen.getByLabelText('Input price'), '0.000001')
  await user.type(screen.getByLabelText('Output price'), '0.8')
  await user.click(screen.getByRole('button', { name: /Audio.*HDR/ }))
  await user.selectOptions(screen.getByLabelText('HDR'), 'extra')
  await user.type(
    screen.getByLabelText('HDR surcharge per output second'),
    '0.3'
  )
  await user.click(screen.getByText('Video tokens'))
  expect(screen.queryByLabelText('HDR')).toBeNull()
  expect(screen.getByLabelText('Reference video')).toBeEnabled()
  await user.click(screen.getByText('Video per-second'))
  expect(screen.getByLabelText('Input price')).toHaveValue('0.000001')
  expect(screen.getByLabelText('HDR surcharge per output second')).toHaveValue(
    '0.3'
  )
  await user.type(screen.getByPlaceholderText('Search models...'), 'seed')
  await waitFor(() =>
    expect(screen.queryByRole('row', { name: /wan-prime/ })).toBeNull()
  )
  expect(screen.getByLabelText('Output price')).toHaveValue('0.8')
  await user.click(screen.getByText('seedream'))
  const discard = await screen.findByRole('alertdialog', {
    name: 'Discard unsaved changes?',
  })
  expect(discard).toHaveTextContent('Saved prices will stay the same.')
  expect(discard).not.toHaveTextContent('seedream')
  await user.click(
    within(discard).getByRole('button', { name: 'Keep editing' })
  )
  expect(screen.getByLabelText('Output price')).toHaveValue('0.8')
  await user.click(screen.getByText('seedream'))
  await user.click(
    await screen.findByRole('button', { name: 'Discard changes' })
  )
  expect(await screen.findByRole('heading', { name: 'seedream' })).toBeVisible()
  await user.click(screen.getByRole('tab', { name: 'Per image' }))
  expect(await screen.findByLabelText('Output price')).toHaveValue('')
  expect(writes).toHaveLength(0)
})

it('saves only the selected mode with its schedule and preserves the schedule on restore', async () => {
  const existing: MediaPricing = {
    currency: 'USD',
    mode: 'image',
    rates: [{ price: '0.01' }],
  }
  const { user, writes } = openEditor({ existing })
  await user.click(await screen.findByRole('button', { name: 'Add model' }))
  const name = screen.getByPlaceholderText('gpt-4')
  await user.type(name, 'happywan-prime')
  const modes = within(screen.getByRole('tablist', { name: 'Billing mode' }))
  expect(modes.getAllByRole('tab')).toHaveLength(5)
  await user.click(modes.getByText('Per-request'))
  await user.type(screen.getByPlaceholderText('0.01'), '0.7')
  await user.click(screen.getByRole('switch', { name: 'Time-based pricing' }))
  await user.click(modes.getByText('Video per-second'))
  await user.type(screen.getByLabelText('Price'), '0.079996')
  await user.click(modes.getByText('Per-request'))
  expect(screen.getByPlaceholderText('0.01')).toHaveValue('0.7')
  await user.click(modes.getByText('Video per-second'))
  expect(name).toHaveValue('happywan-prime')
  await user.click(screen.getByText('Split by resolution'))
  await user.click(screen.getByText('Split by reference video'))
  fireEvent.change(screen.getByLabelText('Multiplier'), {
    target: { value: '0.5' },
  })
  await user.click(screen.getByRole('button', { name: 'Save changes' }))
  const dialog = await screen.findByRole('alertdialog')
  expect(dialog).toHaveTextContent('00:00–08:00 · 0.5×')
  expect(dialog).toHaveTextContent('0.079996')
  await user.click(within(dialog).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(writes).toHaveLength(1))
  const { value, time_pricing } = writes[0]
  expect(JSON.parse(String(value))).toEqual({
    existing,
    'happywan-prime': {
      mode: 'output_seconds',
      currency: 'CNY',
      rates: ['480P', '720P', '1080P'].flatMap((resolution) =>
        [false, true].map((reference) => ({
          price: '0.079996',
          resolution,
          reference,
        }))
      ),
    },
  })
  expect(JSON.parse(time_pricing ?? '{}')).toEqual({
    other,
    'happywan-prime': {
      enabled: true,
      timezone: 'Asia/Shanghai',
      rules: [expect.objectContaining({ multiplier: 0.5 })],
    },
  })
  await user.click(
    await screen.findByRole('button', { name: 'Restore base pricing' })
  )
  const restore = await screen.findByRole('alertdialog')
  await user.click(
    within(restore).getByRole('button', { name: 'Restore base pricing' })
  )
  await waitFor(() => expect(writes).toHaveLength(2))
  expect(writes[1].key).toBe(mediaKey)
  expect(writes[1].time_pricing).toBeUndefined()
  expect(JSON.parse(String(writes[1].value))).toEqual({ existing })
})

it('protects a more recent schedule from another pricing tab without dropping price edits', async () => {
  const { user, client, options, writes, saveMediaPrice } = openEditor({
    other: { mode: 'image', currency: 'CNY', rates: [{ price: '0.2' }] },
  })
  await user.click(await screen.findByText('other'))
  const price = await screen.findByLabelText('Output price')
  fireEvent.change(price, { target: { value: '0.18' } })
  fireEvent.change(screen.getByLabelText('Multiplier'), {
    target: { value: '0.4' },
  })
  options[1].value = JSON.stringify({
    other: { ...other, rules: [{ ...other.rules[0], multiplier: 0.8 }] },
  })
  await client.invalidateQueries({ queryKey: ['system-options'] })
  expect(await screen.findByRole('alert')).toHaveTextContent(
    'The saved schedule changed'
  )
  expect(screen.getByRole('button', { name: 'Save changes' })).toBeDisabled()
  await user.click(screen.getByText('Use saved schedule'))
  expect(screen.getByLabelText('Multiplier')).toHaveValue(0.8)
  expect(price).toHaveValue('0.18')
  await saveMediaPrice()
  await waitFor(() => expect(writes).toHaveLength(1))
  expect(writes[0].time_pricing).toBeUndefined()
})

it('opens media from the shared table and removes newly priced models from the unset list', async () => {
  const { user, writes, saveMediaPrice } = openEditor({
    'wan-prime': {
      mode: 'io_seconds',
      currency: 'CNY',
      rates: [{ price: '0.60', input: '0.12' }],
    },
  })
  const row = await screen.findByRole('row', { name: /wan-prime/ })
  expect(row).toHaveTextContent('Video per-second')
  expect(row).toHaveTextContent('Input ¥0.12 · Output ¥0.6')
  await user.click(screen.getByRole('button', { name: 'USD' }))
  expect(row).toHaveTextContent('Input $0.0171429 · Output $0.0857143')
  await user.click(screen.getByText('wan-prime'))
  expect(await screen.findByLabelText('Input price')).toHaveDisplayValue(
    /^0\.01714285/
  )
  expect(screen.queryByRole('group', { name: 'Pricing currency' })).toBeNull()
  await user.click(screen.getByRole('button', { name: 'CNY' }))
  expect(screen.getByLabelText('Input price')).toHaveValue('0.12')
  await user.click(screen.getByRole('tab', { name: 'Per image' }))
  expect(screen.getByRole('button', { name: 'Save changes' })).toBeDisabled()
  await user.click(screen.getByRole('tab', { name: 'Video per-second' }))
  expect(screen.getByLabelText('Output price')).toHaveValue('0.60')
  await user.click(screen.getByRole('button', { name: 'Close' }))
  expect(screen.queryByLabelText('Input price')).toBeNull()
  await user.click(screen.getByRole('tab', { name: 'Unset price models' }))
  await screen.findByText('seedream')
  expect(screen.queryByText('wan-prime')).not.toBeInTheDocument()
  await user.click(screen.getByText('seedream'))
  expect(screen.getByText('Choose a billing mode')).toBeVisible()
  expect(
    screen.queryByRole('tab', { selected: true, name: 'Per-token' })
  ).toBeNull()
  await user.click(screen.getByRole('tab', { name: 'Per image' }))
  await user.type(screen.getByLabelText('Output price'), '0.23')
  await saveMediaPrice()
  await waitFor(() =>
    expect(screen.queryByText('seedream')).not.toBeInTheDocument()
  )
  expect(writes).toHaveLength(1)
  await user.click(screen.getByRole('tab', { name: 'Model prices' }))
  await user.click(await screen.findByText('seedream'))
  expect(await screen.findByLabelText('Output price')).toHaveValue('0.23')
})

it('preserves original media rates for a schedule-only save and converts every amount on a price edit', async () => {
  const price: MediaPricing = {
    mode: 'io_seconds',
    currency: 'USD',
    rates: [
      { resolution: '720P', input: '0.10', price: '0.2000001' },
      { resolution: '1080P', input: '0.30', price: '0.40', hdr_extra: '0.05' },
    ],
  }
  const { user, writes, saveMediaPrice } = openEditor({ other: price })
  await user.click(await screen.findByText('other'))
  expect(screen.getAllByLabelText('Output price')[0]).toHaveValue('1.4000007')
  fireEvent.change(screen.getByLabelText('Multiplier'), {
    target: { value: '0.5' },
  })
  await user.click(screen.getByRole('button', { name: 'Save changes' }))
  const review = await screen.findByRole('alertdialog')
  expect(review).toHaveTextContent('USD')
  expect(review).toHaveTextContent('0.2000001')
  await user.click(within(review).getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Save changes' })).toBeDisabled()
  )
  expect(JSON.parse(String(writes[0].value)).other).toEqual(price)
  fireEvent.change(screen.getAllByLabelText('Output price')[0], {
    target: { value: '1.41' },
  })
  await user.click(screen.getByRole('button', { name: 'USD' }))
  await user.click(screen.getByRole('button', { name: 'CNY' }))
  expect(screen.getAllByLabelText('Output price')[0]).toHaveValue('1.41')
  await saveMediaPrice()
  await waitFor(() => expect(writes).toHaveLength(2))
  expect(JSON.parse(String(writes[1].value)).other).toEqual({
    mode: 'io_seconds',
    currency: 'CNY',
    rates: [
      { resolution: '720P', input: '0.7', price: '1.41' },
      { resolution: '1080P', input: '2.1', price: '2.8', hdr_extra: '0.35' },
    ],
  })
})

it('keeps the effective media rate until the confirmed base price succeeds', async () => {
  const price: MediaPricing = {
    mode: 'image',
    currency: 'CNY',
    rates: [{ price: '0.11' }],
  }
  const { user, writes, options } = openEditor(
    { demo: price, untouched: price },
    true
  )
  await user.click(await screen.findByText('demo'))
  await user.click(screen.getByRole('tab', { name: 'Per-request' }))
  await user.type(screen.getByPlaceholderText('0.01'), '0.17')
  const save = screen.getByRole('button', { name: 'Save model prices' })
  await user.click(save)
  expect(writes).toHaveLength(0)
  await user.click(await screen.findByRole('button', { name: 'Save' }))
  await waitFor(() => expect(writes).toHaveLength(1))
  expect(writes[0].key).toBe('ModelCNYPrice')
  expect(JSON.parse(options[0].value).demo).toEqual(price)
  await user.click(save)
  await user.click(await screen.findByRole('button', { name: 'Save' }))
  await waitFor(() => expect(writes.at(-1)?.key).toBe(mediaKey))
  expect(JSON.parse(String(writes[1].value)).demo).toEqual({
    per_request: 0.17,
  })
  expect(JSON.parse(options[0].value)).toEqual({ untouched: price })
  await waitFor(() => expect(screen.queryByPlaceholderText('0.01')).toBeNull())
  await user.click(screen.getByText('demo'))
  expect(screen.getByPlaceholderText('0.01')).toHaveValue('0.17')
})
