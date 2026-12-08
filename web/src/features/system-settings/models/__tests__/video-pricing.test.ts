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
import { describe, expect, it } from 'vitest'

import {
  getPrimaryVideoPricingRow,
  getVideoPricingRows,
  inferVideoResolutionTierFromModelName,
} from '@/features/pricing/lib/video-price'

import {
  buildPreviewRows,
  createInitialVideoPricingDraft,
  EMPTY_LANE_ENABLED,
  EMPTY_LANE_PRICES,
  videoPricingDraftToConfig,
} from '../model-pricing-core'
import {
  buildModelSnapshots,
  getPriceSummary,
} from '../model-pricing-snapshots'

const rate480 = {
  output_price_per_second: 0.05,
  input_video_price_per_second: 0,
}
const rate720 = {
  output_price_per_second: 0.1,
  input_video_price_per_second: 0.04,
}
const rates = { resolutions: { '480P': rate480, '720P': rate720 } }
const alias = 'wan3.0-video-480p'
const translate = (key: string) => key

describe('video per-second pricing', () => {
  it('rejects empty configuration and preserves an explicitly free input rate', () => {
    expect(
      videoPricingDraftToConfig(createInitialVideoPricingDraft(null)).errorKey
    ).toBeTruthy()
    expect(
      videoPricingDraftToConfig(createInitialVideoPricingDraft(rates)).config
    ).toEqual(rates)
  })

  it('uses the alias tier for a legacy flat rate and keeps existing hidden rates', () => {
    const draft = createInitialVideoPricingDraft(
      { ...rate480, resolutions: { '720P': rate720 } },
      alias
    )
    expect(draft.resolutions['480P'].outputPrice).toBe('0.05')
    draft.resolutions['480P'].outputPrice = '0.06'
    expect(videoPricingDraftToConfig(draft, alias).config).toEqual({
      resolutions: {
        '480P': { ...rate480, output_price_per_second: 0.06 },
        '720P': rate720,
      },
    })
    expect(getPrimaryVideoPricingRow(rate480, alias)?.resolution).toBe('480P')
    const preview = buildPreviewRows(
      { name: alias },
      'video_per_second',
      '',
      '',
      '',
      EMPTY_LANE_PRICES,
      EMPTY_LANE_ENABLED,
      translate,
      draft
    )
    expect(preview.map((row) => row.key)).toEqual([
      'mode',
      'video-480P',
      'video-720P',
    ])
  })

  it.each([
    ['wan3.0-video-480p', '480P'],
    ['wan3.0-video_720p', '720P'],
    ['HappyWan-1080P', '1080P'],
    ['happywan', null],
    ['-480p', null],
  ] as const)('maps suffix for %s to %s', (name, tier) => {
    expect(inferVideoResolutionTierFromModelName(name)).toBe(tier)
  })

  it('shows video tier prices and preserves per-request pricing', () => {
    const snapshot = buildModelSnapshots({
      modelPrice: '{"legacy":0.8}',
      modelRatio: '{}',
      completionRatio: '{}',
      cacheRatio: '{}',
      createCacheRatio: '{}',
      imageRatio: '{}',
      audioRatio: '{}',
      audioCompletionRatio: '{}',
      billingExpr: '{}',
      billingMode: '{"happywan":"video_per_second"}',
      videoPricing: JSON.stringify({ happywan: rates }),
    })
    const video = snapshot.find(({ name }) => name === 'happywan')
    if (!video) throw new Error('Missing HappyWan pricing snapshot')
    expect(getPriceSummary(video, translate)).toBe(
      '720P: $0.1/s · Input video $0.04/s'
    )
    expect(snapshot.find(({ name }) => name === 'legacy')?.billingMode).toBe(
      'per-request'
    )
    expect(
      getVideoPricingRows({ ...rate720, ...rates }).map(
        ({ resolution }) => resolution
      )
    ).toEqual(['480P', '720P', 'Default'])
  })
})
