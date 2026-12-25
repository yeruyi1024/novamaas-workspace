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

import * as z from 'zod'

import { combineBillingExpr } from '@/features/pricing/lib/billing-expr'
import {
  inferVideoResolutionTierFromModelName,
  VIDEO_RESOLUTION_TIERS,
  type VideoResolutionTier,
} from '@/features/pricing/lib/video-price'
import type {
  VideoPerSecondRate,
  VideoPricingConfig,
} from '@/features/pricing/types'
import type { WeeklySchedule } from '@/lib/weekly-schedule'

import {
  displayPrice,
  type PriceView,
  type PriceCurrency,
} from './model-currency'
import { formatPricingNumber, multiplyPrice } from './pricing-format'

export const createModelPricingSchema = (t: (key: string) => string) =>
  z.object({
    name: z.string().min(1, t('Model name is required')),
    price: z.string().optional(),
    ratio: z.string().optional(),
    cacheRatio: z.string().optional(),
    createCacheRatio: z.string().optional(),
    completionRatio: z.string().optional(),
    imageRatio: z.string().optional(),
    audioRatio: z.string().optional(),
    audioCompletionRatio: z.string().optional(),
  })

export type ModelPricingFormValues = z.infer<
  ReturnType<typeof createModelPricingSchema>
>

export type PricingMode =
  | 'per-token'
  | 'per-request'
  | 'tiered_expr'
  | 'video_per_second'

export type VideoResolutionDraftItem = {
  enabled: boolean
  outputPrice: string
  inputVideoPrice: string
}

export type VideoPricingDraft = {
  currency?: 'USD' | 'CNY'
  useDefaultRate: boolean
  defaultOutputPrice: string
  defaultInputVideoPrice: string
  resolutions: Record<VideoResolutionTier, VideoResolutionDraftItem>
}

export type LaneKey =
  | 'completion'
  | 'cache'
  | 'createCache'
  | 'image'
  | 'audioInput'
  | 'audioOutput'

export type ModelRatioData = {
  currency?: PriceCurrency
  name: string
  price?: string
  ratio?: string
  cacheRatio?: string
  createCacheRatio?: string
  completionRatio?: string
  imageRatio?: string
  audioRatio?: string
  audioCompletionRatio?: string
  billingMode?: PricingMode
  billingExpr?: string
  requestRuleExpr?: string
  timePricing?: WeeklySchedule
  videoPricing?: VideoPricingConfig
}

export type PreviewRow = {
  key: string
  label: string
  value: string
  multiline?: boolean
}

export const numericDraftRegex = /^(\d+(\.\d*)?|\.\d*)?$/

export const EMPTY_LANE_PRICES: Record<LaneKey, string> = {
  completion: '',
  cache: '',
  createCache: '',
  image: '',
  audioInput: '',
  audioOutput: '',
}

export const EMPTY_LANE_ENABLED: Record<LaneKey, boolean> = {
  completion: false,
  cache: false,
  createCache: false,
  image: false,
  audioInput: false,
  audioOutput: false,
}

export const ratioFieldByLane: Record<LaneKey, keyof ModelPricingFormValues> = {
  completion: 'completionRatio',
  cache: 'cacheRatio',
  createCache: 'createCacheRatio',
  image: 'imageRatio',
  audioInput: 'audioRatio',
  audioOutput: 'audioCompletionRatio',
}

export const laneConfigs: Array<{
  key: LaneKey
  titleKey: string
  descriptionKey: string
  placeholder: string
}> = [
  {
    key: 'completion',
    titleKey: 'Completion price',
    descriptionKey: 'Output token price for generated tokens.',
    placeholder: '15',
  },
  {
    key: 'cache',
    titleKey: 'Cache read price',
    descriptionKey: 'Token price for cache reads.',
    placeholder: '0.3',
  },
  {
    key: 'createCache',
    titleKey: 'Cache write price',
    descriptionKey: 'Token price for creating cache entries.',
    placeholder: '3.75',
  },
  {
    key: 'image',
    titleKey: 'Image input price',
    descriptionKey: 'Token price for image input.',
    placeholder: '2.5',
  },
  {
    key: 'audioInput',
    titleKey: 'Audio input price',
    descriptionKey: 'Token price for audio input.',
    placeholder: '3.81',
  },
  {
    key: 'audioOutput',
    titleKey: 'Audio output price',
    descriptionKey: 'Token price for audio output.',
    placeholder: '15.11',
  },
]

export function hasValue(value: unknown): boolean {
  return (
    value !== '' && value !== null && value !== undefined && value !== false
  )
}

export function toNumberOrNull(value: unknown): number | null {
  if (!hasValue(value) && value !== 0) return null
  const num = Number(value)
  return Number.isFinite(num) ? num : null
}

function ratioToBasePrice(ratio: unknown): string {
  const num = toNumberOrNull(ratio)
  if (num === null) return ''
  return multiplyPrice(num, 2)
}

function deriveLanePrice(
  ratio: unknown,
  denominator: unknown,
  fallback = ''
): string {
  const ratioNumber = toNumberOrNull(ratio)
  const denominatorNumber = toNumberOrNull(denominator)
  if (ratioNumber === null || denominatorNumber === null) return fallback
  return multiplyPrice(ratioNumber, denominatorNumber)
}

export function createInitialLaneState(data?: ModelRatioData | null) {
  if (!data) {
    return {
      promptPrice: '',
      prices: { ...EMPTY_LANE_PRICES },
      enabled: { ...EMPTY_LANE_ENABLED },
    }
  }

  const promptPrice = ratioToBasePrice(data.ratio)
  const audioInputPrice = deriveLanePrice(data.audioRatio, promptPrice)
  const prices: Record<LaneKey, string> = {
    completion: deriveLanePrice(data.completionRatio, promptPrice),
    cache: deriveLanePrice(data.cacheRatio, promptPrice),
    createCache: deriveLanePrice(data.createCacheRatio, promptPrice),
    image: deriveLanePrice(data.imageRatio, promptPrice),
    audioInput: audioInputPrice,
    audioOutput: deriveLanePrice(data.audioCompletionRatio, audioInputPrice),
  }

  return {
    promptPrice,
    prices,
    enabled: {
      completion: hasValue(data.completionRatio),
      cache: hasValue(data.cacheRatio),
      createCache: hasValue(data.createCacheRatio),
      image: hasValue(data.imageRatio),
      audioInput: hasValue(data.audioRatio),
      audioOutput: hasValue(data.audioCompletionRatio),
    },
  }
}

export function createInitialVideoPricingDraft(
  config?: VideoPricingConfig | null,
  modelName?: string | null
): VideoPricingDraft {
  const resolutions = {} as Record<
    VideoResolutionTier,
    VideoResolutionDraftItem
  >
  for (const tier of VIDEO_RESOLUTION_TIERS) {
    const rate = config?.resolutions?.[tier]
    resolutions[tier] = rate
      ? {
          enabled: true,
          outputPrice: formatPricingNumber(rate.output_price_per_second),
          inputVideoPrice: formatPricingNumber(
            rate.input_video_price_per_second
          ),
        }
      : {
          enabled: false,
          outputPrice: '',
          inputVideoPrice: '',
        }
  }

  const defaultOut = config?.output_price_per_second
  const hasDefault =
    typeof defaultOut === 'number' && Number.isFinite(defaultOut)
  const defaultIn = config?.input_video_price_per_second
  const hasDefaultInput =
    hasDefault && typeof defaultIn === 'number' && Number.isFinite(defaultIn)

  const aliasTier = inferVideoResolutionTierFromModelName(modelName)
  if (aliasTier) {
    // Legacy alias configs that only set a flat/default rate apply strictly to their own tier.
    if (!resolutions[aliasTier].enabled && hasDefault) {
      resolutions[aliasTier] = {
        enabled: true,
        outputPrice: formatPricingNumber(defaultOut),
        inputVideoPrice: hasDefaultInput ? formatPricingNumber(defaultIn) : '',
      }
    }
    return {
      currency: config?.currency ?? 'USD',
      useDefaultRate: false,
      defaultOutputPrice: '',
      defaultInputVideoPrice: '',
      resolutions,
    }
  }

  return {
    currency: config?.currency ?? 'USD',
    useDefaultRate: hasDefault,
    defaultOutputPrice: hasDefault ? formatPricingNumber(defaultOut) : '',
    defaultInputVideoPrice: hasDefaultInput
      ? formatPricingNumber(defaultIn)
      : '',
    resolutions,
  }
}

export function displayVideoDraft(
  draft: VideoPricingDraft,
  view?: PriceView
): VideoPricingDraft {
  const source = draft.currency ?? 'USD'
  if (!view || view.currency === source) return draft
  const convert = (price: string) => displayPrice(price, source, view)
  const resolutions = { ...draft.resolutions }
  for (const tier of VIDEO_RESOLUTION_TIERS) {
    const rate = draft.resolutions[tier]
    resolutions[tier] = {
      ...rate,
      outputPrice: convert(rate.outputPrice),
      inputVideoPrice: convert(rate.inputVideoPrice),
    }
  }
  return {
    ...draft,
    currency: view.currency,
    resolutions,
    defaultOutputPrice: convert(draft.defaultOutputPrice),
    defaultInputVideoPrice: convert(draft.defaultInputVideoPrice),
  }
}

function parseVideoRateStrings(
  currency: VideoPricingDraft['currency'],
  outputRaw: string,
  inputRaw: string,
  outputErrorKey: string,
  inputErrorKey: string
): { rate?: VideoPerSecondRate; errorKey?: string } {
  const outputPrice = toNumberOrNull(outputRaw)
  if (outputPrice === null || outputPrice < 0) {
    return { errorKey: outputErrorKey }
  }
  const inputVideoPrice =
    inputRaw.trim() === '' && currency !== 'CNY' ? 0 : toNumberOrNull(inputRaw)
  if (inputVideoPrice === null || inputVideoPrice < 0) {
    return { errorKey: inputErrorKey }
  }
  return {
    rate: {
      output_price_per_second: outputPrice,
      input_video_price_per_second: inputVideoPrice,
    },
  }
}

export function getEffectiveAliasVideoRateDraft(
  draft: VideoPricingDraft,
  aliasTier: VideoResolutionTier
): { outputPrice: string; inputVideoPrice: string } {
  const item = draft.resolutions[aliasTier]
  if (
    item.enabled ||
    item.outputPrice.trim() !== '' ||
    item.inputVideoPrice.trim() !== ''
  ) {
    return {
      outputPrice: item.outputPrice,
      inputVideoPrice: item.inputVideoPrice,
    }
  }
  if (draft.useDefaultRate) {
    return {
      outputPrice: draft.defaultOutputPrice,
      inputVideoPrice: draft.defaultInputVideoPrice,
    }
  }
  return { outputPrice: '', inputVideoPrice: '' }
}

export function videoPricingDraftToConfig(
  draft: VideoPricingDraft,
  modelName?: string | null
): {
  config?: VideoPricingConfig
  errorKey?: string
} {
  const currency = draft.currency === 'CNY' ? { currency: 'CNY' as const } : {}
  const resolutions: Record<string, VideoPerSecondRate> = {}
  const aliasTier = inferVideoResolutionTierFromModelName(modelName)

  if (aliasTier) {
    const active = getEffectiveAliasVideoRateDraft(draft, aliasTier)
    const parsedActive = parseVideoRateStrings(
      draft.currency,
      active.outputPrice,
      active.inputVideoPrice,
      'Enter a valid non-negative output video price for each enabled resolution.',
      'Enter a valid non-negative input reference video price for each enabled resolution.'
    )
    if (!parsedActive.rate) {
      return { errorKey: parsedActive.errorKey }
    }
    resolutions[aliasTier] = parsedActive.rate

    // Preserve any hidden legacy rates on other resolutions so editing an alias never silently alters them.
    for (const tier of VIDEO_RESOLUTION_TIERS) {
      if (tier === aliasTier) continue
      const item = draft.resolutions[tier]
      if (!item.enabled) continue
      const parsedHidden = parseVideoRateStrings(
        draft.currency,
        item.outputPrice,
        item.inputVideoPrice,
        'Enter a valid non-negative output video price for each enabled resolution.',
        'Enter a valid non-negative input reference video price for each enabled resolution.'
      )
      if (!parsedHidden.rate) {
        return { errorKey: parsedHidden.errorKey }
      }
      resolutions[tier] = parsedHidden.rate
    }

    return { config: { ...currency, resolutions } }
  }

  for (const tier of VIDEO_RESOLUTION_TIERS) {
    const item = draft.resolutions[tier]
    if (!item.enabled) continue
    const parsed = parseVideoRateStrings(
      draft.currency,
      item.outputPrice,
      item.inputVideoPrice,
      'Enter a valid non-negative output video price for each enabled resolution.',
      'Enter a valid non-negative input reference video price for each enabled resolution.'
    )
    if (!parsed.rate) {
      return { errorKey: parsed.errorKey }
    }
    resolutions[tier] = parsed.rate
  }

  const config: VideoPricingConfig = { ...currency }
  if (Object.keys(resolutions).length > 0) {
    config.resolutions = resolutions
  }

  if (draft.useDefaultRate) {
    const parsedDefault = parseVideoRateStrings(
      draft.currency,
      draft.defaultOutputPrice,
      draft.defaultInputVideoPrice,
      'Enter a valid non-negative default output video price.',
      'Enter a valid non-negative default input reference video price.'
    )
    if (!parsedDefault.rate) {
      return { errorKey: parsedDefault.errorKey }
    }
    config.output_price_per_second = parsedDefault.rate.output_price_per_second
    config.input_video_price_per_second =
      parsedDefault.rate.input_video_price_per_second
  }

  if (!config.resolutions && config.output_price_per_second === undefined) {
    return {
      errorKey: 'Enable at least one resolution tier or default video rate.',
    }
  }

  return { config }
}

export function buildPreviewRows(
  values: ModelPricingFormValues,
  mode: PricingMode,
  billingExpr: string,
  requestRuleExpr: string,
  promptPrice: string,
  lanePrices: Record<LaneKey, string>,
  laneEnabled: Record<LaneKey, boolean>,
  t: (key: string) => string,
  videoPricingDraft?: VideoPricingDraft,
  currency: PriceCurrency = 'USD'
): PreviewRow[] {
  if (mode === 'video_per_second') {
    const rows: PreviewRow[] = [
      { key: 'mode', label: 'BillingMode', value: 'video_per_second' },
    ]
    const pushRateRow = (
      key: string,
      label: string,
      outputPrice: string,
      inputVideoPrice: string
    ) => {
      const symbol = videoPricingDraft?.currency === 'CNY' ? '¥' : '$'
      const outStr = outputPrice ? `${symbol}${outputPrice}/s` : t('Empty')
      const inStr =
        inputVideoPrice !== ''
          ? `${symbol}${inputVideoPrice}/s`
          : `${symbol}0/s`
      rows.push({
        key,
        label,
        value: `${t('Output')} ${outStr} · ${t('Input video')} ${inStr}`,
      })
    }
    if (videoPricingDraft) {
      const aliasTier = inferVideoResolutionTierFromModelName(values.name)
      for (const tier of VIDEO_RESOLUTION_TIERS) {
        if (aliasTier === tier) {
          const active = getEffectiveAliasVideoRateDraft(
            videoPricingDraft,
            aliasTier
          )
          pushRateRow(
            `video-${tier}`,
            tier,
            active.outputPrice,
            active.inputVideoPrice
          )
          continue
        }
        const item = videoPricingDraft.resolutions[tier]
        if (!item.enabled) continue
        pushRateRow(
          `video-${tier}`,
          tier,
          item.outputPrice,
          item.inputVideoPrice
        )
      }
      if (!aliasTier && videoPricingDraft.useDefaultRate) {
        pushRateRow(
          'video-default',
          t('Default rate'),
          videoPricingDraft.defaultOutputPrice,
          videoPricingDraft.defaultInputVideoPrice
        )
      }
    }
    if (rows.length === 1) {
      rows.push({
        key: 'video-empty',
        label: t('Rates'),
        value: t('Empty'),
      })
    }
    return rows
  }

  if (mode === 'tiered_expr') {
    const effectiveExpr = combineBillingExpr(billingExpr, requestRuleExpr)
    return [
      { key: 'mode', label: 'BillingMode', value: 'tiered_expr' },
      {
        key: 'expr',
        label: t('Expression'),
        value: effectiveExpr || t('Empty'),
        multiline: true,
      },
    ]
  }

  const unit = currency === 'CNY' ? '¥' : '$'
  if (mode === 'per-request') {
    return [
      {
        key: 'price',
        label: t('Fixed price'),
        value: values.price ? unit + values.price : t('Empty'),
      },
    ]
  }

  return [
    {
      key: 'inputPrice',
      label: t('Input price'),
      value: promptPrice ? `${unit}${promptPrice}` : t('Empty'),
    },
    {
      key: 'completion',
      label: t('Completion price'),
      value:
        laneEnabled.completion && lanePrices.completion
          ? `${unit}${lanePrices.completion}`
          : t('Empty'),
    },
    {
      key: 'cache',
      label: t('Cache read price'),
      value:
        laneEnabled.cache && lanePrices.cache
          ? `${unit}${lanePrices.cache}`
          : t('Empty'),
    },
    {
      key: 'createCache',
      label: t('Cache write price'),
      value:
        laneEnabled.createCache && lanePrices.createCache
          ? `${unit}${lanePrices.createCache}`
          : t('Empty'),
    },
    {
      key: 'image',
      label: t('Image input price'),
      value:
        laneEnabled.image && lanePrices.image
          ? `${unit}${lanePrices.image}`
          : t('Empty'),
    },
    {
      key: 'audio',
      label: t('Audio input price'),
      value:
        laneEnabled.audioInput && lanePrices.audioInput
          ? `${unit}${lanePrices.audioInput}`
          : t('Empty'),
    },
    {
      key: 'audioCompletion',
      label: t('Audio output price'),
      value:
        laneEnabled.audioOutput && lanePrices.audioOutput
          ? `${unit}${lanePrices.audioOutput}`
          : t('Empty'),
    },
  ]
}
