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
import {
  formatBillingCurrencyFromUSD,
  getCurrencyDisplay,
} from '@/lib/currency'

import type {
  PricingModel,
  VideoPerSecondRate,
  VideoPricingConfig,
} from '../types'
import { getDisplayGroupRatio } from './model-helpers'

export const VIDEO_RESOLUTION_TIERS = [
  '480P',
  '720P',
  '1080P',
  '4K',
  '4K HDR',
] as const
export type VideoResolutionTier = (typeof VIDEO_RESOLUTION_TIERS)[number]

const MODEL_NAME_RESOLUTION_SUFFIXES: ReadonlyArray<{
  suffix: string
  tier: VideoResolutionTier
}> = [
  { suffix: '-480p', tier: '480P' },
  { suffix: '_480p', tier: '480P' },
  { suffix: '-720p', tier: '720P' },
  { suffix: '_720p', tier: '720P' },
  { suffix: '-1080p', tier: '1080P' },
  { suffix: '_1080p', tier: '1080P' },
  { suffix: '-4k', tier: '4K' },
  { suffix: '_4k', tier: '4K' },
]

// Matches backend billing_setting.InferResolutionFromModelName (-480p/_480p/-720p/_720p/-1080p/_1080p).
export function inferVideoResolutionTierFromModelName(
  modelName?: string | null
): VideoResolutionTier | null {
  const trimmed = (modelName ?? '').trim()
  if (!trimmed) return null
  const lower = trimmed.toLowerCase()
  for (const item of MODEL_NAME_RESOLUTION_SUFFIXES) {
    if (lower.endsWith(item.suffix) && trimmed.length > item.suffix.length) {
      return item.tier
    }
  }
  return null
}

export type VideoPricingRow = {
  key: string
  resolution: string
  isDefault: boolean
  outputPricePerSecond: number
  inputVideoPricePerSecond: number
}

export function isVideoPerSecondModel(
  model: Pick<PricingModel, 'billing_mode' | 'video_pricing'>
): boolean {
  return (
    model.billing_mode === 'video_per_second' && Boolean(model.video_pricing)
  )
}

export function hasValidVideoPricingConfig(
  config?: VideoPricingConfig | null
): boolean {
  if (!config) return false
  if (
    typeof config.output_price_per_second === 'number' &&
    Number.isFinite(config.output_price_per_second) &&
    config.output_price_per_second >= 0
  ) {
    return true
  }
  if (!config.resolutions) return false
  return Object.values(config.resolutions).some(
    (rate) =>
      rate &&
      typeof rate.output_price_per_second === 'number' &&
      Number.isFinite(rate.output_price_per_second) &&
      rate.output_price_per_second >= 0
  )
}

export function getVideoPricingRows(
  config?: VideoPricingConfig | null,
  modelName?: string | null
): VideoPricingRow[] {
  if (!config) return []

  const aliasTier = inferVideoResolutionTierFromModelName(modelName)
  const hasFlatRate =
    typeof config.output_price_per_second === 'number' &&
    Number.isFinite(config.output_price_per_second)
  const flatInputRate =
    typeof config.input_video_price_per_second === 'number' &&
    Number.isFinite(config.input_video_price_per_second)
      ? config.input_video_price_per_second
      : 0

  const rows: VideoPricingRow[] = []
  const resolutions = config.resolutions ?? {}
  const visited = new Set<string>()

  const pushResolution = (resKey: string, rate: VideoPerSecondRate) => {
    if (
      !rate ||
      !Number.isFinite(rate.output_price_per_second) ||
      !Number.isFinite(rate.input_video_price_per_second)
    ) {
      return
    }
    rows.push({
      key: resKey,
      resolution: resKey,
      isDefault: false,
      outputPricePerSecond: rate.output_price_per_second,
      inputVideoPricePerSecond: rate.input_video_price_per_second,
    })
  }

  for (const tier of VIDEO_RESOLUTION_TIERS) {
    if (resolutions[tier]) {
      pushResolution(tier, resolutions[tier])
      visited.add(tier)
    } else if (aliasTier === tier && hasFlatRate) {
      // Legacy alias configs with only a flat/default rate apply strictly to their alias tier.
      pushResolution(tier, {
        output_price_per_second: config.output_price_per_second as number,
        input_video_price_per_second: flatInputRate,
      })
      visited.add(tier)
    }
  }

  for (const [resKey, rate] of Object.entries(resolutions)) {
    if (!visited.has(resKey)) {
      pushResolution(resKey, rate)
    }
  }

  if (!aliasTier && hasFlatRate) {
    rows.push({
      key: 'default',
      resolution: 'Default',
      isDefault: true,
      outputPricePerSecond: config.output_price_per_second as number,
      inputVideoPricePerSecond: flatInputRate,
    })
  }

  return rows
}

export function formatVideoRatePerSecond(
  usdPerSecond: number,
  options: {
    showRechargePrice?: boolean
    priceRate?: number
    usdExchangeRate?: number
    groupRatio?: number
  } = {}
): string {
  const groupRatio = options.groupRatio ?? 1
  const priceRate = options.priceRate ?? 1
  const usdExchangeRate = options.usdExchangeRate ?? 1
  let amount = usdPerSecond * groupRatio
  if (!Number.isFinite(amount)) return '-'
  if (options.showRechargePrice && usdExchangeRate > 0) {
    amount = (amount * priceRate) / usdExchangeRate
  }
  const { meta } = getCurrencyDisplay()
  const exchangeRate = meta.kind === 'tokens' ? 1 : meta.exchangeRate
  // Keep extra precision for rates below one cent in the displayed currency.
  const digitsSmall = Math.abs(amount * exchangeRate) < 0.01 ? 6 : 4
  return formatBillingCurrencyFromUSD(amount, {
    digitsLarge: 4,
    digitsSmall,
    abbreviate: false,
  })
}

export function getVideoDisplayGroupRatio(
  model: PricingModel,
  selectedGroup?: string
): number {
  return getDisplayGroupRatio(model, selectedGroup)
}

export function getPrimaryVideoPricingRow(
  config?: VideoPricingConfig | null,
  modelName?: string | null
): VideoPricingRow | null {
  const rows = getVideoPricingRows(config, modelName)
  if (rows.length === 0) return null
  const aliasTier = inferVideoResolutionTierFromModelName(modelName)
  if (aliasTier) {
    const aliasRow = rows.find((row) => row.resolution === aliasTier)
    if (aliasRow) return aliasRow
  }
  const tier720 = rows.find((row) => row.resolution === '720P')
  if (tier720) return tier720
  return rows[0] ?? null
}
