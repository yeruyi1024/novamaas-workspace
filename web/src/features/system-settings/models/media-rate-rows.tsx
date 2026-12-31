import { Add01Icon, Delete02Icon } from '@hugeicons/core-free-icons'
import { HugeiconsIcon } from '@hugeicons/react'
import Decimal from 'decimal.js'
import { useState, type ReactNode } from 'react'
import { useFieldArray, type UseFormReturn } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { useMediaUnits } from '@/features/pricing/lib/use-media-units'
import type { MediaPricing } from '@/features/pricing/types'
import { cn } from '@/lib/utils'

import type { MediaRate } from './media-pricing'
import { displayPrice, type PriceView } from './model-currency'
import { usePriceView } from './pricing-currency-context'

type AmountField =
  | 'input'
  | `rates.${number}.${'input' | 'price' | 'hdr_extra'}`

function displayMediaAmount(
  value: string,
  source: MediaPricing['currency'],
  view?: PriceView
) {
  if (!view || source === view.currency || !value || value === '.') return value
  const converted = displayPrice(value, source, view)
  if (!converted) return value
  // The API accepts 18 fractional digits. Never round a paid tier down to free.
  const rounded = new Decimal(converted).toDecimalPlaces(18)
  return rounded.isZero() ? converted : rounded.toFixed()
}

export function MediaPriceInput({
  form,
  name,
  invalid,
}: {
  form: UseFormReturn<MediaPricing>
  name: AmountField
  invalid: boolean
}) {
  const view = usePriceView()
  const { currency, input, rates } = form.getValues()
  const convert = (value: string) => displayMediaAmount(value, currency, view)
  return (
    <Input
      inputMode='decimal'
      aria-invalid={invalid}
      value={convert(form.getValues(name) ?? '')}
      onChange={(event) => {
        // All tiers share one denomination. Only an amount edit adopts the view.
        if (view && currency !== view.currency) {
          if (input != null) form.setValue('input', convert(input))
          rates?.forEach((rate, i) => {
            for (const key of ['price', 'input', 'hdr_extra'] as const) {
              const value = rate[key]
              if (value != null) {
                form.setValue(`rates.${i}.${key}`, convert(value))
              }
            }
          })
          form.setValue('currency', view.currency)
        }
        form.setValue(name, event.target.value)
      }}
    />
  )
}

type RateRowsProps = {
  form: UseFormReturn<MediaPricing>
  pricing: MediaPricing
  invalid?: string
  conflict?: { first: number; second: number }
}

export function MediaRateRows({
  form,
  pricing,
  invalid,
  conflict,
}: RateRowsProps) {
  const { t } = useTranslation()
  const units = useMediaUnits()
  const { fields, append, replace, remove } = useFieldArray({
    control: form.control,
    name: 'rates',
  })
  const { mode, rates = [] } = pricing
  const currency = usePriceView()?.currency ?? pricing.currency
  const image = mode === 'image'
  const seconds = !image && mode !== 'video_tokens'
  const io = mode === 'io_seconds'
  const tiers = image
    ? ['1K', '1.5K', '2K', '3K', '4K']
    : ['480P', '720P', '1080P', '1K', '1.5K', '2K', '3K', '4K']
  const commonTiers = image ? ['1K', '2K', '4K'] : ['480P', '720P', '1080P']
  return (
    <section className='grid gap-2'>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <h4 className='font-medium'>
          {t('Price')} · {currency} · {units[mode]}
        </h4>
        <div className='flex flex-wrap gap-1'>
          {rates.some((rate) => !rate.resolution) && (
            <Button
              type='button'
              variant='outline'
              size='sm'
              onClick={() =>
                replace(
                  rates.flatMap((rate) =>
                    rate.resolution
                      ? [rate]
                      : commonTiers.map((resolution) => ({
                          ...rate,
                          resolution,
                        }))
                  )
                )
              }
            >
              {t('Split by resolution')}
            </Button>
          )}
          {!image && rates.some((rate) => rate.reference == null) && (
            <Button
              type='button'
              variant='outline'
              size='sm'
              onClick={() =>
                replace(
                  rates.flatMap((rate) =>
                    rate.reference != null
                      ? [rate]
                      : [false, true].map((reference) => ({
                          ...rate,
                          reference,
                        }))
                  )
                )
              }
            >
              {t('Split by reference video')}
            </Button>
          )}
        </div>
      </div>
      {fields.map((field, i) => {
        const rate = rates[i] ?? field
        const overlaps = conflict?.first === i + 1 || conflict?.second === i + 1
        return (
          <div
            key={field.id}
            className={cn(
              'rounded-lg border p-3',
              overlaps && 'border-destructive'
            )}
          >
            <div className='flex items-end gap-2'>
              <span className='text-muted-foreground mb-2 text-xs tabular-nums'>
                {i + 1}
              </span>
              <div
                className={cn(
                  'grid min-w-0 flex-1 grid-cols-2 items-end gap-2 text-xs',
                  io ? '@xl/rates:grid-cols-4' : '@md/rates:grid-cols-3'
                )}
              >
                <label className='grid gap-1.5'>
                  {t('Resolution')}
                  <NativeSelect
                    className='w-full'
                    value={rate.resolution ?? ''}
                    onChange={(event) =>
                      form.setValue(
                        `rates.${i}.resolution`,
                        event.target.value || undefined
                      )
                    }
                  >
                    <NativeSelectOption value=''>{t('All')}</NativeSelectOption>
                    {tiers.map((tier) => (
                      <NativeSelectOption key={tier}>{tier}</NativeSelectOption>
                    ))}
                  </NativeSelect>
                </label>
                {image ? (
                  <label className='grid gap-1.5'>
                    {t('Output')}
                    <NativeSelect
                      className='w-full'
                      value={rate.layer ? 'layer' : 'standard'}
                      onChange={(event) =>
                        form.setValue(
                          `rates.${i}.layer`,
                          event.target.value === 'layer' || undefined
                        )
                      }
                    >
                      <NativeSelectOption value='standard'>
                        {t('Standard')}
                      </NativeSelectOption>
                      <NativeSelectOption value='layer'>
                        {t('Layer')}
                      </NativeSelectOption>
                    </NativeSelect>
                  </label>
                ) : (
                  <RateCondition
                    label={t('Reference video')}
                    value={rate.reference}
                    onChange={(value) =>
                      form.setValue(`rates.${i}.reference`, value)
                    }
                  />
                )}
                {io && (
                  <label className='grid gap-1.5'>
                    {t('Input price')}
                    <MediaPriceInput
                      form={form}
                      name={`rates.${i}.input`}
                      invalid={invalid === `rates.${i}.input`}
                    />
                  </label>
                )}
                <label
                  className={cn(
                    'grid gap-1.5',
                    !io && 'col-span-2 @md/rates:col-span-1'
                  )}
                >
                  {io || image ? t('Output price') : t('Price')}
                  <MediaPriceInput
                    form={form}
                    name={`rates.${i}.price`}
                    invalid={invalid === `rates.${i}.price`}
                  />
                </label>
              </div>
              <Button
                type='button'
                size='icon-sm'
                variant='ghost'
                className='text-muted-foreground hover:text-destructive'
                aria-label={`${t('Remove')} ${i + 1}`}
                onClick={() => remove(i)}
              >
                <HugeiconsIcon icon={Delete02Icon} />
              </Button>
            </div>
            {seconds && (
              <VideoOptions
                rate={rate}
                surcharge={
                  <MediaPriceInput
                    form={form}
                    name={`rates.${i}.hdr_extra`}
                    invalid={invalid === `rates.${i}.hdr_extra`}
                  />
                }
                update={(changes) =>
                  form.setValue(`rates.${i}`, { ...rate, ...changes })
                }
              />
            )}
          </div>
        )
      })}
      <Button
        type='button'
        variant='outline'
        className='w-full border-dashed'
        onClick={() => append(io ? { input: '', price: '' } : { price: '' })}
      >
        <HugeiconsIcon icon={Add01Icon} data-icon='inline-start' />
        {t('Add rate')}
      </Button>
    </section>
  )
}

function RateCondition({
  label,
  value,
  onChange,
}: {
  label: string
  value?: boolean
  onChange: (next?: boolean) => void
}) {
  const { t } = useTranslation()
  return (
    <label className='grid gap-1.5'>
      {label}
      <NativeSelect
        className='w-full'
        value={String(value ?? '')}
        onChange={(event) =>
          onChange(
            event.target.value === ''
              ? undefined
              : event.target.value === 'true'
          )
        }
      >
        <NativeSelectOption value=''>{t('All')}</NativeSelectOption>
        <NativeSelectOption value='true'>{t('Yes')}</NativeSelectOption>
        <NativeSelectOption value='false'>{t('No')}</NativeSelectOption>
      </NativeSelect>
    </label>
  )
}

function VideoOptions({
  rate,
  update,
  surcharge,
}: {
  rate: MediaRate
  update: (changes: Partial<MediaRate>) => void
  surcharge: ReactNode
}) {
  const { t } = useTranslation()
  const [expanded, setExpanded] = useState(false)
  const active =
    rate.audio != null || rate.hdr != null || rate.hdr_extra != null
  return (
    <div className='mt-2 text-xs'>
      {!active && (
        <Button
          type='button'
          size='sm'
          variant='ghost'
          aria-expanded={expanded}
          className='text-muted-foreground h-6'
          onClick={() => setExpanded(!expanded)}
        >
          {expanded ? '−' : '+'} {t('Audio')} / HDR
        </Button>
      )}
      {(expanded || active) && (
        <div className='grid grid-cols-2 items-end gap-2 border-t pt-2 @xl/rates:grid-cols-3'>
          <RateCondition
            label={t('Audio')}
            value={rate.audio}
            onChange={(value) => update({ audio: value })}
          />
          <label className='grid gap-1.5'>
            HDR
            <NativeSelect
              className='w-full'
              value={rate.hdr_extra != null ? 'extra' : String(rate.hdr ?? '')}
              onChange={(event) => {
                const value = event.target.value
                update({
                  hdr:
                    value === 'true' || value === 'false'
                      ? value === 'true'
                      : undefined,
                  hdr_extra: value === 'extra' ? '' : undefined,
                })
              }}
            >
              <NativeSelectOption value=''>{t('All')}</NativeSelectOption>
              <NativeSelectOption value='false'>SDR</NativeSelectOption>
              <NativeSelectOption value='true'>HDR</NativeSelectOption>
              <NativeSelectOption value='extra'>
                {t('HDR surcharge per output second')}
              </NativeSelectOption>
            </NativeSelect>
          </label>
          {rate.hdr_extra != null && (
            <label className='col-span-2 grid gap-1.5 @xl/rates:col-span-1'>
              {t('HDR surcharge per output second')}
              {surcharge}
            </label>
          )}
        </div>
      )}
    </div>
  )
}
