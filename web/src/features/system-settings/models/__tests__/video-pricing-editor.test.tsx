/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { act, fireEvent, render, screen } from '@testing-library/react'
import { createRef, useState } from 'react'
import { describe, expect, it } from 'vitest'

import type { VideoPricingConfig } from '@/features/pricing/types'

import {
  createInitialVideoPricingDraft,
  videoPricingDraftToConfig,
} from '../model-pricing-core'
import {
  ModelPricingEditorPanel,
  type ModelPricingEditorPanelHandle,
} from '../model-pricing-sheet'
import {
  PricingCurrencyProvider,
  PricingCurrencySwitch,
} from '../pricing-currency-view'
import { VideoPricingEditor } from '../video-pricing-editor'

function StatefulVideoPricingEditor(props: {
  modelName: string
  initialConfig?: VideoPricingConfig | null
  onLatestConfig?: (config: VideoPricingConfig | undefined) => void
}) {
  const [draft, setDraft] = useState(() =>
    createInitialVideoPricingDraft(props.initialConfig, props.modelName)
  )

  return (
    <VideoPricingEditor
      modelName={props.modelName}
      draft={draft}
      onChange={(next) => {
        setDraft(next)
        props.onLatestConfig?.(
          videoPricingDraftToConfig(next, props.modelName).config
        )
      }}
    />
  )
}

describe('VideoPricingEditor single-tier alias behavior', () => {
  it('offers separate SDR and HDR prices for a 4K alias', () => {
    render(
      <StatefulVideoPricingEditor
        modelName='happywan-prime-4k'
        initialConfig={{
          resolutions: {
            '4K': {
              output_price_per_second: 0.3,
              input_video_price_per_second: 0.1,
            },
          },
        }}
      />
    )
    expect(screen.getByText('4K')).toBeInTheDocument()
    expect(screen.getByText('4K HDR')).toBeInTheDocument()
    expect(screen.queryByText('1080P')).not.toBeInTheDocument()
  })

  it('shows only the inferred resolution tier without other tiers or default rate for -480p/-720p/-1080p aliases', () => {
    render(
      <StatefulVideoPricingEditor
        modelName='wan3.0-video-720p'
        initialConfig={{
          resolutions: {
            '720P': {
              output_price_per_second: 0.12,
              input_video_price_per_second: 0.05,
            },
          },
        }}
      />
    )

    expect(screen.getByText('720P')).toBeInTheDocument()
    expect(screen.queryByText('480P')).not.toBeInTheDocument()
    expect(screen.queryByText('1080P')).not.toBeInTheDocument()
    expect(screen.queryByText('Default rate')).not.toBeInTheDocument()
    expect(screen.getByDisplayValue('0.12')).toBeInTheDocument()
    expect(screen.getByDisplayValue('0.05')).toBeInTheDocument()
  })

  it('keeps multi-tier options and default rate for base models without a resolution alias suffix', () => {
    render(
      <StatefulVideoPricingEditor modelName='happywan' initialConfig={null} />
    )

    expect(screen.getByText('480P')).toBeInTheDocument()
    expect(screen.getByText('720P')).toBeInTheDocument()
    expect(screen.getByText('1080P')).toBeInTheDocument()
    expect(screen.getByText('Default rate')).toBeInTheDocument()
  })

  it('displays legacy default-only alias config in its alias tier and preserves hidden legacy other-tier rates on edit', () => {
    let latest: VideoPricingConfig | undefined
    render(
      <StatefulVideoPricingEditor
        modelName='wan3.0-video_480p'
        initialConfig={{
          output_price_per_second: 0.05,
          input_video_price_per_second: 0.02,
          resolutions: {
            '720P': {
              output_price_per_second: 0.12,
              input_video_price_per_second: 0.05,
            },
          },
        }}
        onLatestConfig={(cfg) => {
          latest = cfg
        }}
      />
    )

    expect(screen.getByText('480P')).toBeInTheDocument()
    expect(screen.queryByText('Default rate')).not.toBeInTheDocument()
    const outputInput = screen.getByDisplayValue('0.05')
    expect(screen.getByDisplayValue('0.02')).toBeInTheDocument()

    fireEvent.change(outputInput, { target: { value: '0.06' } })

    expect(latest).toEqual({
      resolutions: {
        '480P': {
          output_price_per_second: 0.06,
          input_video_price_per_second: 0.02,
        },
        '720P': {
          output_price_per_second: 0.12,
          input_video_price_per_second: 0.05,
        },
      },
    })
  })
})

it('converts video and reference prices together, keeping hidden alias rates and unchanged originals', async () => {
  const ref = createRef<ModelPricingEditorPanelHandle>()
  const videoPricing = {
    resolutions: {
      '720P': {
        output_price_per_second: 0.1,
        input_video_price_per_second: 0.2,
      },
      '1080P': {
        output_price_per_second: 0.3,
        input_video_price_per_second: 0.05,
      },
    },
  }
  render(
    <PricingCurrencyProvider platform='CNY' rate={7}>
      <PricingCurrencySwitch />
      <ModelPricingEditorPanel
        ref={ref}
        editData={{
          name: 'happywan-720p',
          billingMode: 'video_per_second',
          videoPricing,
        }}
      />
    </PricingCurrencyProvider>
  )
  expect(screen.getByDisplayValue('0.7')).toBeVisible()
  expect(screen.getByDisplayValue('1.4')).toBeVisible()
  await act(async () => {
    expect((await ref.current?.commitDraft())?.videoPricing).toEqual(
      videoPricing
    )
  })
  fireEvent.change(screen.getByDisplayValue('0.7'), {
    target: { value: '0.61' },
  })
  fireEvent.click(screen.getByRole('button', { name: 'USD' }))
  fireEvent.click(screen.getByRole('button', { name: 'CNY' }))
  expect(screen.getByDisplayValue('0.61')).toBeVisible()
  await act(async () => {
    expect((await ref.current?.commitDraft())?.videoPricing).toEqual({
      currency: 'CNY',
      resolutions: {
        '720P': {
          output_price_per_second: 0.61,
          input_video_price_per_second: 1.4,
        },
        '1080P': {
          output_price_per_second: 2.1,
          input_video_price_per_second: 0.35,
        },
      },
    })
  })
})
