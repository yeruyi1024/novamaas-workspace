import { act, fireEvent, render, screen } from '@testing-library/react'
import { createRef } from 'react'
import { expect, it } from 'vitest'

import {
  ModelPricingEditorPanel,
  type ModelPricingEditorPanelHandle,
} from '../model-pricing-sheet'
import { PricingCurrencyProvider } from '../pricing-currency-view'

it('edits a time multiplier without changing the fixed request price or billing mode', async () => {
  const ref = createRef<ModelPricingEditorPanelHandle>()
  render(
    <PricingCurrencyProvider platform='CNY' rate={7}>
      <ModelPricingEditorPanel
        ref={ref}
        editData={{ name: 'kimi', price: '2', billingMode: 'per-request' }}
      />
    </PricingCurrencyProvider>
  )
  expect(screen.queryByRole('tab', { name: 'Expression' })).toBeNull()
  expect(screen.queryByRole('tab', { name: 'Time-based pricing' })).toBeNull()
  fireEvent.click(
    await screen.findByRole('switch', { name: 'Time-based pricing' })
  )
  fireEvent.change(screen.getByLabelText('Multiplier'), {
    target: { value: '0.5' },
  })
  expect(ref.current?.hasPriceEdits()).toBe(false)
  await act(async () => {
    expect(await ref.current?.commitDraft()).toMatchObject({
      currency: 'USD',
      billingMode: 'per-request',
      price: '2',
      timePricing: { enabled: true, rules: [{ multiplier: 0.5 }] },
    })
  })
})
