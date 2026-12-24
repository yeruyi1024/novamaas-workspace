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

it('clears stale USD prices and saves yuan input, completion and cache prices as one currency', async () => {
  const ref = createRef<ModelPricingEditorPanelHandle>()
  render(
    <ModelPricingEditorPanel
      ref={ref}
      editData={{
        name: 'kimi',
        ratio: '5',
        completionRatio: '4',
        cacheRatio: '0.02',
      }}
    />
  )
  fireEvent.change(screen.getByLabelText('Currency'), {
    target: { value: 'CNY' },
  })
  expect(screen.queryByDisplayValue('10')).toBeNull()
  expect(screen.queryByDisplayValue('40')).toBeNull()
  await act(async () => {
    expect(await ref.current?.commitDraft()).toBeNull()
  })
  expect(screen.getByRole('alert')).toHaveTextContent('Enter valid prices')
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
  expect(screen.getByLabelText('Currency')).toHaveValue('CNY')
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
