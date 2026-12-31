import { z } from 'zod'

import type { MediaPricing } from '@/features/pricing/types'
import { weeklySchema } from '@/lib/weekly-schedule'

export const mediaKey = 'billing_setting.media_pricing'
export const timeKey = 'billing_setting.time_pricing'

const decimal = z.string().regex(/^[0-9]{1,12}(\.[0-9]{1,18})?$/)
export const pricingSchema = z.object({
  mode: z.enum([
    'image',
    'output_seconds',
    'io_seconds',
    'billed_seconds',
    'video_tokens',
  ]),
  currency: z.enum(['CNY', 'USD']),
  input: decimal.optional(),
  free_inputs: z.number().int().min(0).max(128).optional(),
  rates: z
    .array(
      z.object({
        price: decimal,
        input: decimal.optional(),
        hdr_extra: decimal.optional(),
        resolution: z.string().optional(),
        reference: z.boolean().optional(),
        audio: z.boolean().optional(),
        hdr: z.boolean().optional(),
        layer: z.boolean().optional(),
      })
    )
    .optional(),
})

export function readMediaOptions(options: { key: string; value: string }[]) {
  try {
    const media = options.find((o) => o.key === mediaKey)
    const time = options.find((o) => o.key === timeKey)
    if (!media || !time) return
    const prices = z
      .record(z.string(), pricingSchema)
      .parse(JSON.parse(media.value))
    // Keep other models' schedule entries intact when editing a single model.
    const schedules = z
      .record(z.string(), z.unknown())
      .parse(JSON.parse(time.value))
    return { prices, schedules }
  } catch {
    return
  }
}

export const scheduleSchema = weeklySchema.extend({
  enabled: weeklySchema.shape.enabled.default(false),
  timezone: weeklySchema.shape.timezone.default('Asia/Shanghai'),
  rules: weeklySchema.shape.rules.nullish().transform((rules) => rules ?? []),
})

export type MediaRate = NonNullable<MediaPricing['rates']>[number]

export function conflictingRates(rates: MediaRate[]) {
  for (const [index, rate] of rates.entries()) {
    for (let i = 0; i < index; i++) {
      const other = rates[i]
      if (!!rate.layer !== !!other.layer) continue
      if (
        rate.resolution &&
        other.resolution &&
        rate.resolution !== other.resolution
      ) {
        continue
      }
      const flags = ['reference', 'audio', 'hdr'] as const
      if (
        flags.every(
          (key) =>
            rate[key] == null || other[key] == null || rate[key] === other[key]
        )
      ) {
        return { first: i + 1, second: index + 1 }
      }
    }
  }
}

export type ModelDraftGuard = {
  onDirtyChange: (dirty: boolean) => void
  navigate: (action: () => void) => void
}

export type MediaEditorContext = {
  options: NonNullable<ReturnType<typeof readMediaOptions>>
  guard: ModelDraftGuard
  onSaved: (name: string, next?: MediaPricing) => Promise<void>
}
