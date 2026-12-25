import { act, fireEvent, render, screen } from '@testing-library/react'
import { createRef } from 'react'
import { assert, expect, it } from 'vitest'

import {
  ModelPricingEditorPanel,
  type ModelPricingEditorPanelHandle,
} from '../model-pricing-sheet'
import {
  buildModelSnapshots,
  getPriceDetail,
  getPriceSummary,
} from '../model-pricing-snapshots'
import {
  PricingCurrencyProvider,
  PricingCurrencySwitch,
} from '../pricing-currency-view'

it('converts USD amounts for display and saves edited yuan input, completion and cache prices', async () => {
  const ref = createRef<ModelPricingEditorPanelHandle>()
  render(
    <PricingCurrencyProvider platform='USD' rate={7}>
      <PricingCurrencySwitch />
      <ModelPricingEditorPanel
        ref={ref}
        editData={{
          name: 'kimi',
          ratio: '5',
          completionRatio: '4',
          cacheRatio: '0.02',
        }}
      />
    </PricingCurrencyProvider>
  )
  fireEvent.click(screen.getByRole('button', { name: 'CNY' }))
  expect(screen.getByDisplayValue('70')).toBeVisible()
  expect(screen.getByDisplayValue('280')).toBeVisible()
  expect(screen.getByDisplayValue('1.4')).toBeVisible()
  await act(async () => {
    expect(await ref.current?.commitDraft()).toMatchObject({
      ratio: '5',
      currency: 'USD',
      completionRatio: '4',
    })
  })
  fireEvent.change(screen.getByPlaceholderText('3'), { target: { value: '2' } })
  fireEvent.change(screen.getByPlaceholderText('15'), {
    target: { value: '8' },
  })
  fireEvent.change(screen.getByPlaceholderText('0.3'), {
    target: { value: '0.04' },
  })
  expect(screen.getByText('¥8')).toBeVisible()
  await act(async () => {
    expect(await ref.current?.commitDraft()).toMatchObject({
      currency: 'CNY',
      ratio: '1',
      completionRatio: '4',
      cacheRatio: '0.02',
    })
  })
})
it('preserves an explicit zero fixed price in yuan when reopening a model', async () => {
  const ref = createRef<ModelPricingEditorPanelHandle>()
  render(
    <ModelPricingEditorPanel
      ref={ref}
      editData={{
        name: 'image',
        price: '0',
        currency: 'CNY',
        billingMode: 'per-request',
      }}
    />
  )
  expect(screen.getByDisplayValue('0')).toBeVisible()
  expect(screen.getByText('¥0')).toBeVisible()
  await act(async () => {
    expect(await ref.current?.commitDraft()).toMatchObject({
      price: '0',
      currency: 'CNY',
      billingMode: 'per-request',
    })
  })
})
it('shows entered yuan rates independently of legacy USD prices and preserves other USD models', () => {
  const rows = buildModelSnapshots({
    modelPrice: '{"usd":0.5}',
    modelRatio: '{}',
    modelCNYPrice:
      '{"kimi":{"input_per_million":2},"image":{"per_request":0.3}}',
    completionRatio: '{"kimi":4}',
    cacheRatio: '{}',
    createCacheRatio: '{}',
    imageRatio: '{}',
    audioRatio: '{}',
    audioCompletionRatio: '{}',
    billingMode: '{}',
    billingExpr: '{}',
    videoPricing: '{}',
  })
  const summaries = Object.fromEntries(
    rows.map((r) => [r.name, getPriceSummary(r, (k) => k)])
  )
  expect(summaries.kimi).toContain('¥2')
  expect(summaries.image).toContain('¥0.3')
  expect(summaries.usd).toContain('$0.5')
  const kimi = rows.find((r) => r.name === 'kimi')
  assert.isDefined(kimi)
  expect(getPriceDetail(kimi, (k) => k)).toContain('¥8')
})

it('follows platform currency and switches without rounding or changing the saved denomination', async () => {
  const ref = createRef<ModelPricingEditorPanelHandle>()
  render(
    <PricingCurrencyProvider platform='CNY' rate={7}>
      <PricingCurrencySwitch />
      <ModelPricingEditorPanel
        ref={ref}
        editData={{
          name: 'image',
          price: '0.085714',
          currency: 'USD',
          billingMode: 'per-request',
        }}
      />
    </PricingCurrencyProvider>
  )
  const switchTo = (unit: string) =>
    fireEvent.click(screen.getByRole('button', { name: unit }))
  const fixed = screen.getByPlaceholderText('0.01')
  expect(fixed).toHaveValue('0.599998')
  switchTo('USD')
  expect(fixed).toHaveValue('0.085714')
  switchTo('CNY')
  expect(ref.current?.hasPriceEdits()).toBe(false)
  fireEvent.change(fixed, { target: { value: '0.123456789012345' } })
  switchTo('USD')
  expect(fixed).toHaveValue('0.017636684144620714')
  switchTo('CNY')
  expect(fixed).toHaveValue('0.123456789012345')
  switchTo('USD')
  await act(async () => {
    expect(await ref.current?.commitDraft()).toMatchObject({
      price: '0.123456789012345',
      currency: 'CNY',
    })
  })
})

it('keeps mixed-currency summaries, tiny token prices and zero rates in the selected unit', () => {
  const view = { currency: 'CNY', rate: 7 } as const
  const t = (k: string) => k
  const row = {
    name: 'small',
    hasConflict: false,
    ratio: '6.5e-14',
    completionRatio: '4',
  }
  expect(getPriceSummary(row, t, view)).toContain('¥0.00000000000091')
  expect(getPriceDetail(row, t, view)).toContain('¥0.00000000000364')
  expect(
    getPriceSummary({ ...row, billingMode: 'per-request', price: '0' }, t, view)
  ).toContain('¥0 /')
  expect(
    getPriceSummary(
      { ...row, currency: 'CNY', billingMode: 'per-request', price: '46' },
      t,
      view
    )
  ).toContain('¥46 /')
  expect(
    getPriceSummary(
      {
        ...row,
        billingMode: 'video_per_second',
        videoPricing: {
          output_price_per_second: 0.085714,
          input_video_price_per_second: 0.03,
        },
      },
      t,
      view
    )
  ).toContain('¥0.599998/s')
})

it('keeps prices in their original currency when the exchange rate is invalid', () => {
  render(
    <PricingCurrencyProvider platform='CNY' rate={0}>
      <PricingCurrencySwitch />
      <ModelPricingEditorPanel
        editData={{ name: 'test', price: '0.01', billingMode: 'per-request' }}
      />
    </PricingCurrencyProvider>
  )
  expect(screen.getByRole('alert')).toHaveTextContent('Invalid exchange rate')
  expect(screen.queryByRole('button', { name: 'CNY' })).toBeNull()
  expect(screen.getByText('$0.01')).toBeVisible()
})
