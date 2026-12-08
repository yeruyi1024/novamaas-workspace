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
  isVideoPerSecondModel,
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
  getModeLabel,
  getPriceDetail,
  getPriceSummary,
  getSnapshotSignature,
  isBasePricingUnset,
} from '../model-pricing-snapshots'

const identityT = (key: string) => key

describe('video per-second pricing helpers', () => {
  it('starts blank with no preset selling prices and rejects empty save', () => {
    const draft = createInitialVideoPricingDraft(null)
    expect(draft.useDefaultRate).toBe(false)
    expect(draft.resolutions['480P'].enabled).toBe(false)
    expect(draft.resolutions['720P'].enabled).toBe(false)
    expect(draft.resolutions['1080P'].enabled).toBe(false)

    const result = videoPricingDraftToConfig(draft)
    expect(result.config).toBeUndefined()
    expect(result.errorKey).toBe(
      'Enable at least one resolution tier or default video rate.'
    )
  })

  it('serializes resolution tiers, fractional prices, and explicit zero input video rate', () => {
    const draft = createInitialVideoPricingDraft(null)
    draft.resolutions['720P'] = {
      enabled: true,
      outputPrice: '0.125',
      inputVideoPrice: '0.045',
    }
    draft.resolutions['1080P'] = {
      enabled: true,
      outputPrice: '0.25',
      inputVideoPrice: '0',
    }

    const parsed = videoPricingDraftToConfig(draft)
    expect(parsed.errorKey).toBeUndefined()
    expect(parsed.config).toEqual({
      resolutions: {
        '720P': {
          output_price_per_second: 0.125,
          input_video_price_per_second: 0.045,
        },
        '1080P': {
          output_price_per_second: 0.25,
          input_video_price_per_second: 0,
        },
      },
    })

    const roundTrip = createInitialVideoPricingDraft(parsed.config)
    expect(roundTrip.resolutions['720P'].enabled).toBe(true)
    expect(roundTrip.resolutions['720P'].outputPrice).toBe('0.125')
    expect(roundTrip.resolutions['720P'].inputVideoPrice).toBe('0.045')
    expect(roundTrip.resolutions['1080P'].inputVideoPrice).toBe('0')
  })

  it('builds snapshots, summaries, and preview rows for video_per_second without altering other modes', () => {
    const snapshots = buildModelSnapshots({
      modelPrice: JSON.stringify({ 'wan3.0-video-legacy': 0.8 }),
      modelRatio: '{}',
      cacheRatio: '{}',
      createCacheRatio: '{}',
      completionRatio: '{}',
      imageRatio: '{}',
      audioRatio: '{}',
      audioCompletionRatio: '{}',
      billingMode: JSON.stringify({ happywan: 'video_per_second' }),
      billingExpr: '{}',
      videoPricing: JSON.stringify({
        happywan: {
          resolutions: {
            '480P': {
              output_price_per_second: 0.05,
              input_video_price_per_second: 0.02,
            },
            '720P': {
              output_price_per_second: 0.1,
              input_video_price_per_second: 0.04,
            },
          },
        },
      }),
    })

    const happywan = snapshots.find((item) => item.name === 'happywan')
    const legacy = snapshots.find((item) => item.name === 'wan3.0-video-legacy')

    expect(happywan).toBeDefined()
    if (!happywan) throw new Error('expected happywan snapshot')
    expect(happywan.billingMode).toBe('video_per_second')
    expect(isBasePricingUnset(happywan)).toBe(false)
    expect(getModeLabel(happywan.billingMode)).toBe('Video per-second')
    expect(getPriceSummary(happywan, identityT)).toBe(
      '720P: $0.1/s · Input video $0.04/s'
    )
    expect(getPriceDetail(happywan, identityT)).toBe(
      '480P $0.05/$0.02 · 720P $0.1/$0.04'
    )
    expect(getSnapshotSignature(happywan)).toContain('video_per_second')

    expect(legacy?.billingMode).toBe('per-request')
    expect(legacy?.price).toBe('0.8')

    const preview = buildPreviewRows(
      { name: 'happywan' },
      'video_per_second',
      '',
      '',
      '',
      EMPTY_LANE_PRICES,
      EMPTY_LANE_ENABLED,
      identityT,
      createInitialVideoPricingDraft(happywan?.videoPricing)
    )
    expect(preview.map((row) => row.key)).toEqual([
      'mode',
      'video-480P',
      'video-720P',
    ])
  })

  it('orders public video pricing rows 480P -> 720P -> 1080P -> Default and selects 720P primary', () => {
    const config = {
      output_price_per_second: 0.12,
      input_video_price_per_second: 0.05,
      resolutions: {
        '1080P': {
          output_price_per_second: 0.2,
          input_video_price_per_second: 0.08,
        },
        '480P': {
          output_price_per_second: 0.05,
          input_video_price_per_second: 0.02,
        },
        '720P': {
          output_price_per_second: 0.1,
          input_video_price_per_second: 0.04,
        },
      },
    }
    expect(
      isVideoPerSecondModel({
        billing_mode: 'video_per_second',
        video_pricing: config,
      })
    ).toBe(true)

    const rows = getVideoPricingRows(config)
    expect(rows.map((r) => r.resolution)).toEqual([
      '480P',
      '720P',
      '1080P',
      'Default',
    ])
    expect(getPrimaryVideoPricingRow(config)?.resolution).toBe('720P')
  })

  it('infers resolution alias suffixes matching backend rules and handles legacy alias configs without losing hidden tiers', () => {
    expect(inferVideoResolutionTierFromModelName('wan3.0-video-480p')).toBe(
      '480P'
    )
    expect(inferVideoResolutionTierFromModelName('wan3.0-video_720p')).toBe(
      '720P'
    )
    expect(inferVideoResolutionTierFromModelName('HappyWan-1080P')).toBe(
      '1080P'
    )
    expect(inferVideoResolutionTierFromModelName('happywan')).toBeNull()
    expect(inferVideoResolutionTierFromModelName('-480p')).toBeNull()

    // Legacy alias configured with only a default/flat rate maps cleanly to its alias tier.
    const legacyFlatOnly = {
      output_price_per_second: 0.05,
      input_video_price_per_second: 0.02,
    }
    const aliasRows = getVideoPricingRows(legacyFlatOnly, 'wan3.0-video-480p')
    expect(aliasRows).toEqual([
      {
        key: '480P',
        resolution: '480P',
        isDefault: false,
        outputPricePerSecond: 0.05,
        inputVideoPricePerSecond: 0.02,
      },
    ])
    expect(
      getPrimaryVideoPricingRow(legacyFlatOnly, 'wan3.0-video-480p')?.resolution
    ).toBe('480P')

    const legacyDraft = createInitialVideoPricingDraft(
      legacyFlatOnly,
      'wan3.0-video-480p'
    )
    expect(legacyDraft.useDefaultRate).toBe(false)
    expect(legacyDraft.resolutions['480P']).toEqual({
      enabled: true,
      outputPrice: '0.05',
      inputVideoPrice: '0.02',
    })
    expect(
      videoPricingDraftToConfig(legacyDraft, 'wan3.0-video-480p').config
    ).toEqual({
      resolutions: {
        '480P': {
          output_price_per_second: 0.05,
          input_video_price_per_second: 0.02,
        },
      },
    })

    // Legacy alias with hidden other-tier rate keeps hidden tier intact on edit and preview.
    const legacyMulti = {
      resolutions: {
        '480P': {
          output_price_per_second: 0.05,
          input_video_price_per_second: 0.02,
        },
        '720P': {
          output_price_per_second: 0.12,
          input_video_price_per_second: 0.05,
        },
      },
    }
    const multiDraft = createInitialVideoPricingDraft(
      legacyMulti,
      'wan3.0-video-480p'
    )
    multiDraft.resolutions['480P'].outputPrice = '0.06'
    expect(
      videoPricingDraftToConfig(multiDraft, 'wan3.0-video-480p').config
    ).toEqual({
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

    const aliasPreview = buildPreviewRows(
      { name: 'wan3.0-video-480p' },
      'video_per_second',
      '',
      '',
      '',
      EMPTY_LANE_PRICES,
      EMPTY_LANE_ENABLED,
      identityT,
      multiDraft
    )
    expect(aliasPreview.map((row) => row.key)).toEqual([
      'mode',
      'video-480P',
      'video-720P',
    ])

    // Blank new alias rejects save cleanly.
    const blankAlias = createInitialVideoPricingDraft(null, 'wan3.0-video-720p')
    expect(
      videoPricingDraftToConfig(blankAlias, 'wan3.0-video-720p').errorKey
    ).toBe(
      'Enter a valid non-negative output video price for each enabled resolution.'
    )
  })
})
