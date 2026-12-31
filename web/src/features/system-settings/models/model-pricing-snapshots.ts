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

import Decimal from 'decimal.js'

import { splitBillingExprAndRequestRules } from '@/features/pricing/lib/billing-expr'
import { getMediaUnits } from '@/features/pricing/lib/use-media-units'
import {
  getPrimaryVideoPricingRow,
  getVideoPricingRows,
  hasValidVideoPricingConfig,
} from '@/features/pricing/lib/video-price'
import type { MediaPricing, VideoPricingConfig } from '@/features/pricing/types'
import { formatCnyPrice } from '@/lib/currency'
import type { WeeklySchedule } from '@/lib/weekly-schedule'

import { safeJsonParse } from '../utils/json-parser'
import {
  displayPrice,
  type PriceView,
  type CNYPriceMap,
  type PriceCurrency,
} from './model-currency'
import { formatPricingNumber, multiplyPrice } from './pricing-format'

export type ModelPricingSnapshotInput = {
  modelPrice: string
  modelCNYPrice?: string
  modelRatio: string
  cacheRatio: string
  createCacheRatio: string
  completionRatio: string
  imageRatio: string
  audioRatio: string
  audioCompletionRatio: string
  billingMode: string
  billingExpr: string
  timePricing?: string
  videoPricing: string
}

export type ModelPricingSnapshot = {
  mediaPricing?: MediaPricing
  name: string
  currency?: PriceCurrency
  price?: string
  ratio?: string
  cacheRatio?: string
  createCacheRatio?: string
  completionRatio?: string
  imageRatio?: string
  audioRatio?: string
  audioCompletionRatio?: string
  billingMode?: string
  billingExpr?: string
  requestRuleExpr?: string
  timePricing?: WeeklySchedule
  videoPricing?: VideoPricingConfig
  hasConflict: boolean
}

export type ModelRow = ModelPricingSnapshot & {
  saved?: ModelPricingSnapshot
  draft?: ModelPricingSnapshot
  isDraftChanged: boolean
  isDraftDeleted: boolean
  isDraftNew: boolean
}

export const hasPricingValue = (value?: string) =>
  value !== undefined && value !== ''

export const isBasePricingUnset = (snapshot?: ModelPricingSnapshot) => {
  if (!snapshot) return true
  if (snapshot.mediaPricing) return false
  if (snapshot.billingMode === 'tiered_expr') return false
  if (snapshot.billingMode === 'video_per_second') {
    return !hasValidVideoPricingConfig(snapshot.videoPricing)
  }
  return !hasPricingValue(snapshot.price) && !hasPricingValue(snapshot.ratio)
}

const toNumberOrNull = (value?: string) => {
  if (!hasPricingValue(value)) return null
  const num = Number(value)
  return Number.isFinite(num) ? num : null
}

const ratioToPrice = (ratio?: string, denominator?: string) => {
  const ratioNumber = toNumberOrNull(ratio)
  const denominatorNumber = denominator ? toNumberOrNull(denominator) : 2
  if (ratioNumber === null || denominatorNumber === null) return ''
  return multiplyPrice(ratioNumber, denominatorNumber)
}

export const getModeLabel = (mode?: string) => {
  if (mode === 'image') return 'Per image'
  if (mode === 'video_tokens') return 'Video tokens'
  if (mode === 'unset') return 'Not configured'
  if (mode === 'per-request') return 'Per-request'
  if (mode === 'tiered_expr') return 'Expression'
  if (mode === 'video_per_second') return 'Video per-second'
  return 'Per-token'
}

export const getModeVariant = (
  mode?: string
): 'warning' | 'info' | 'success' | 'purple' => {
  if (mode === 'per-request' || mode === 'unset') return 'warning'
  if (mode === 'tiered_expr') return 'info'
  if (
    mode === 'video_per_second' ||
    mode === 'image' ||
    mode === 'video_tokens'
  ) {
    return 'purple'
  }
  return 'success'
}

const getExpressionSummary = (
  row: ModelPricingSnapshot,
  t: (key: string) => string
) => {
  const tierCount = (row.billingExpr?.match(/tier\(/g) || []).length
  if (tierCount > 0) {
    return `${t('Tiered pricing')} · ${tierCount} ${t('tiers')}`
  }
  return t('Expression pricing')
}

function priceDisplay(row: ModelPricingSnapshot, view?: PriceView) {
  const source =
    row.mediaPricing?.currency ??
    (row.billingMode === 'video_per_second'
      ? row.videoPricing?.currency
      : row.currency) ??
    'USD'
  const cny = (view?.currency ?? source) === 'CNY'
  return {
    unit: cny ? '¥' : '$',
    amount: (value: number | string) => {
      const display = displayPrice(formatPricingNumber(value), source, view)
      if (row.mediaPricing && !cny && source === 'CNY' && display) {
        return new Decimal(display).toSignificantDigits(6).toFixed()
      }
      // Keep sub-fen unit prices inspectable in the operator's rate table.
      if (!cny || !display || Number(display) < 0.005) return display
      return formatCnyPrice(display)
    },
  }
}

export const getPriceSummary = (
  row: ModelPricingSnapshot,
  t: (key: string) => string,
  view?: PriceView
) => {
  const { unit, amount } = priceDisplay(row, view)
  if (row.mediaPricing) {
    const { mode, input, rates = [] } = row.mediaPricing
    const first = rates[0]
    const inputPrice = first?.input ?? input
    const fields: string[] = []
    if (inputPrice != null) {
      fields.push(`${t('Input')} ${unit}${amount(inputPrice)}`)
    }
    if (first) {
      const output = `${unit}${amount(first.price)}`
      fields.push(inputPrice == null ? output : `${t('Output')} ${output}`)
    }
    fields.push(getMediaUnits(t)[mode])
    if (first?.resolution) fields.push(first.resolution)
    if (rates.length > 1) fields.push(`+${rates.length - 1}`)
    return fields.join(' · ')
  }
  if (row.billingMode === 'unset') return '—'
  if (row.billingMode === 'video_per_second') {
    const primary = getPrimaryVideoPricingRow(row.videoPricing, row.name)
    if (!primary) return t('Unset price')
    const outPrice = amount(primary.outputPricePerSecond)
    const inPrice = amount(primary.inputVideoPricePerSecond)
    return `${primary.isDefault ? t('Default') : primary.resolution}: ${unit}${outPrice}/s · ${t('Input video')} ${unit}${inPrice}/s`
  }
  if (row.billingMode === 'tiered_expr') {
    return getExpressionSummary(row, t)
  }
  if (row.billingMode === 'per-request') {
    return row.price
      ? `${unit}${amount(row.price)} / ${t('request')}`
      : t('Unset price')
  }

  const inputPrice = ratioToPrice(row.ratio)
  if (!inputPrice) return t('Unset price')

  const extraCount = [
    row.completionRatio,
    row.cacheRatio,
    row.createCacheRatio,
    row.imageRatio,
    row.audioRatio,
    row.audioCompletionRatio,
  ].filter(hasPricingValue).length

  return extraCount > 0
    ? `${t('Input')} ${unit}${amount(inputPrice)} · ${extraCount} ${t('extras')}`
    : `${t('Input')} ${unit}${amount(inputPrice)}`
}

export const getPriceDetail = (
  row: ModelPricingSnapshot,
  t: (key: string) => string,
  view?: PriceView
) => {
  if (row.mediaPricing || row.billingMode === 'unset') {
    return row.timePricing?.enabled ? t('Time-based pricing') : ''
  }
  const { unit, amount } = priceDisplay(row, view)
  if (row.billingMode === 'video_per_second') {
    const videoRows = getVideoPricingRows(row.videoPricing, row.name)
    if (videoRows.length === 0) {
      return t('No video per-second rates configured')
    }
    return videoRows
      .map(
        (item) =>
          `${item.isDefault ? t('Default') : item.resolution} ${unit}${amount(item.outputPricePerSecond)}/${unit}${amount(item.inputVideoPricePerSecond)}`
      )
      .join(' · ')
  }
  if (row.billingMode === 'tiered_expr') {
    return row.requestRuleExpr
      ? t('Includes request rules')
      : t('Expression based')
  }
  if (row.billingMode === 'per-request') {
    return t('Fixed request price')
  }

  const inputPrice = ratioToPrice(row.ratio)
  if (!inputPrice) return t('No base input price')

  const details = [
    row.completionRatio &&
      `${t('Output')} ${unit}${amount(ratioToPrice(row.completionRatio, inputPrice))}`,
    row.cacheRatio &&
      `${t('Cache')} ${unit}${amount(ratioToPrice(row.cacheRatio, inputPrice))}`,
    row.createCacheRatio &&
      `${t('Cache write')} ${unit}${amount(ratioToPrice(row.createCacheRatio, inputPrice))}`,
  ]
    .filter(Boolean)
    .slice(0, 2)

  return details.length > 0 ? details.join(' · ') : t('Base input price only')
}

export const buildModelSnapshots = ({
  modelPrice,
  modelCNYPrice = '{}',
  modelRatio,
  cacheRatio,
  createCacheRatio,
  completionRatio,
  imageRatio,
  audioRatio,
  audioCompletionRatio,
  billingMode,
  billingExpr,
  timePricing = '{}',
  videoPricing,
}: ModelPricingSnapshotInput): ModelPricingSnapshot[] => {
  const cnyMap = safeJsonParse<CNYPriceMap>(modelCNYPrice, {
    fallback: {},
    context: 'CNY pricing',
  })
  const priceMap = safeJsonParse<Record<string, number>>(modelPrice, {
    fallback: {},
    context: 'model prices',
  })
  const ratioMap = safeJsonParse<Record<string, number>>(modelRatio, {
    fallback: {},
    context: 'model ratios',
  })
  const cacheMap = safeJsonParse<Record<string, number>>(cacheRatio, {
    fallback: {},
    context: 'cache ratios',
  })
  const createCacheMap = safeJsonParse<Record<string, number>>(
    createCacheRatio,
    { fallback: {}, context: 'create cache ratios' }
  )
  const completionMap = safeJsonParse<Record<string, number>>(completionRatio, {
    fallback: {},
    context: 'completion ratios',
  })
  const imageMap = safeJsonParse<Record<string, number>>(imageRatio, {
    fallback: {},
    context: 'image ratios',
  })
  const audioMap = safeJsonParse<Record<string, number>>(audioRatio, {
    fallback: {},
    context: 'audio ratios',
  })
  const audioCompletionMap = safeJsonParse<Record<string, number>>(
    audioCompletionRatio,
    { fallback: {}, context: 'audio completion ratios' }
  )
  const billingModeMap = safeJsonParse<Record<string, string>>(billingMode, {
    fallback: {},
    context: 'billing mode',
  })
  const billingExprMap = safeJsonParse<Record<string, string>>(billingExpr, {
    fallback: {},
    context: 'billing expression',
  })
  const timePricingMap = safeJsonParse<Record<string, WeeklySchedule>>(
    timePricing,
    { fallback: {}, context: 'time pricing' }
  )
  const videoPricingMap = safeJsonParse<Record<string, VideoPricingConfig>>(
    videoPricing,
    {
      fallback: {},
      context: 'video pricing',
    }
  )

  const modelNames = new Set([
    ...Object.keys(priceMap),
    ...Object.keys(cnyMap),
    ...Object.keys(ratioMap),
    ...Object.keys(cacheMap),
    ...Object.keys(createCacheMap),
    ...Object.keys(completionMap),
    ...Object.keys(imageMap),
    ...Object.keys(audioMap),
    ...Object.keys(audioCompletionMap),
    ...Object.keys(billingModeMap),
    ...Object.keys(billingExprMap),
    ...Object.keys(videoPricingMap),
    ...Object.keys(timePricingMap),
  ])

  return [...modelNames].map((name) => {
    const cny = cnyMap[name]
    let price = formatPricingNumber(priceMap[name])
    let ratio = ratioMap[name]?.toString() ?? ''
    if (cny) {
      price = formatPricingNumber(cny.per_request)
      ratio =
        cny.input_per_million === undefined
          ? ''
          : String(cny.input_per_million / 2)
    }
    const cache = cacheMap[name]?.toString() || ''
    const createCache = createCacheMap[name]?.toString() || ''
    const completion = completionMap[name]?.toString() || ''
    const image = imageMap[name]?.toString() || ''
    const audio = audioMap[name]?.toString() || ''
    const audioCompletion = audioCompletionMap[name]?.toString() || ''

    const modeForModel = billingModeMap[name]
    if (modeForModel === 'video_per_second') {
      return {
        name,
        timePricing: timePricingMap[name],
        billingMode: 'video_per_second',
        videoPricing: videoPricingMap[name],
        price,
        ratio,
        cacheRatio: cache,
        createCacheRatio: createCache,
        completionRatio: completion,
        imageRatio: image,
        audioRatio: audio,
        audioCompletionRatio: audioCompletion,
        hasConflict: false,
      }
    }
    if (modeForModel === 'tiered_expr') {
      const fullExpr = billingExprMap[name] || ''
      const { billingExpr: pureExpr, requestRuleExpr } =
        splitBillingExprAndRequestRules(fullExpr)
      return {
        name,
        timePricing: timePricingMap[name],
        billingMode: 'tiered_expr',
        billingExpr: pureExpr,
        requestRuleExpr,
        price,
        ratio,
        cacheRatio: cache,
        createCacheRatio: createCache,
        completionRatio: completion,
        imageRatio: image,
        audioRatio: audio,
        audioCompletionRatio: audioCompletion,
        hasConflict: false,
      }
    }

    return {
      name,
      currency: cny ? 'CNY' : 'USD',
      timePricing: timePricingMap[name],
      price,
      ratio,
      cacheRatio: cache,
      createCacheRatio: createCache,
      completionRatio: completion,
      imageRatio: image,
      audioRatio: audio,
      audioCompletionRatio: audioCompletion,
      billingMode: price !== '' ? 'per-request' : 'per-token',
      hasConflict:
        price !== '' &&
        (ratio !== '' ||
          completion !== '' ||
          cache !== '' ||
          createCache !== '' ||
          image !== '' ||
          audio !== '' ||
          audioCompletion !== ''),
    }
  })
}

export const getSnapshotSignature = (snapshot?: ModelPricingSnapshot) => {
  if (!snapshot) return ''
  return JSON.stringify({
    currency: snapshot.currency ?? 'USD',
    price: snapshot.price || '',
    ratio: snapshot.ratio || '',
    cacheRatio: snapshot.cacheRatio || '',
    createCacheRatio: snapshot.createCacheRatio || '',
    completionRatio: snapshot.completionRatio || '',
    imageRatio: snapshot.imageRatio || '',
    audioRatio: snapshot.audioRatio || '',
    audioCompletionRatio: snapshot.audioCompletionRatio || '',
    billingMode: snapshot.billingMode || 'per-token',
    billingExpr: snapshot.billingExpr || '',
    requestRuleExpr: snapshot.requestRuleExpr || '',
    timePricing: snapshot.timePricing ?? null,
    videoPricing: snapshot.videoPricing ?? null,
  })
}
