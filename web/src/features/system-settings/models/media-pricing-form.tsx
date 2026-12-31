import { useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Button } from '@/components/ui/button'
import { FieldSet } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Switch } from '@/components/ui/switch'
import { MediaRates } from '@/features/pricing/components/media-rates'
import { useMediaUnits } from '@/features/pricing/lib/use-media-units'
import type { MediaPricing } from '@/features/pricing/types'
import {
  scheduleError,
  weekdayLabel,
  type WeeklySchedule,
} from '@/lib/weekly-schedule'

import { conflictingRates, pricingSchema } from './media-pricing'
import { MediaPriceInput, MediaRateRows } from './media-rate-rows'
import { usePriceView } from './pricing-currency-context'
import type { useMediaPricingEditor } from './use-media-pricing-editor'

type Mode = MediaPricing['mode']
const secondsModes = ['output_seconds', 'io_seconds', 'billed_seconds'] as const

type FormProps = {
  name: string
  editor: ReturnType<typeof useMediaPricingEditor>
  schedule: WeeklySchedule
  timeChanged: boolean
  staleTime: boolean
  onReset: () => void
  validateName: () => Promise<boolean>
  children: ReactNode
}

export function MediaPricingForm({
  name,
  editor,
  schedule,
  timeChanged,
  staleTime,
  onReset,
  validateName,
  children,
}: FormProps) {
  const { t, i18n } = useTranslation()
  const units = useMediaUnits()
  const view = usePriceView()
  const [error, setError] = useState('')
  const [review, setReview] = useState<'save' | 'remove'>()
  const [attempted, setAttempted] = useState(false)
  const { pricing: p, form, saved, saving, save } = editor
  const currency = view?.currency ?? p.currency
  const image = p.mode === 'image'
  const seconds = editor.tab === 'output_seconds'
  const dirty = timeChanged || editor.dirty
  const hasDraft = timeChanged || editor.hasDraft
  const checked = pricingSchema.safeParse(p)
  const path = checked.error?.issues[0]?.path
  const conflict = conflictingRates(p.rates ?? [])
  const missing = !p.rates?.length && p.input == null
  let problem = ''
  if (path) {
    problem = t('Invalid price')
    if (path[0] === 'rates') {
      problem = t('Check the price in row {{row}}.', {
        row: Number(path[1]) + 1,
      })
    }
    if (path[0] === 'free_inputs') {
      problem = `${t('Free inputs per request')} · 0–128`
    }
  } else if (missing) {
    problem = t('Add at least one price.')
  } else if (conflict) {
    problem = t(
      'Rows {{first}} and {{second}} overlap. Choose distinct conditions.',
      conflict
    )
  }

  async function commit() {
    try {
      if (review === 'remove') await save()
      else if (checked.success) {
        await save(checked.data, timeChanged ? schedule : undefined)
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : t('Save failed'))
    } finally {
      setReview(undefined)
    }
  }
  const removing = review === 'remove'
  return (
    <form
      noValidate
      className='@container/rates flex min-h-0 min-w-0 flex-1 flex-col text-sm'
      onSubmit={async (event) => {
        event.preventDefault()
        const root = event.currentTarget
        if (!(await validateName())) return
        setAttempted(true)
        setError('')
        if (staleTime || problem || scheduleError(schedule, true)) {
          requestAnimationFrame(() =>
            root
              .querySelector<HTMLElement>('[aria-invalid=true], [role=alert]')
              ?.focus()
          )
          return
        }
        setReview('save')
      }}
    >
      <FieldSet
        disabled={saving}
        className='min-h-0 min-w-0 flex-1 gap-5 overflow-y-auto p-4 pb-6'
      >
        {currency !== p.currency &&
          (p.input ||
            p.rates?.some((r) => r.price || r.input || r.hdr_extra)) && (
            <p className='text-muted-foreground text-xs'>
              {t(
                'Converted from {{source}}. Editing a price saves this model in {{target}}.',
                {
                  source: p.currency,
                  target: currency,
                }
              )}
            </p>
          )}
        {seconds && (
          <NativeSelect
            aria-label={t('Video per-second pricing')}
            className='w-full'
            value={p.mode}
            onChange={(event) => editor.select(event.target.value as Mode)}
          >
            {secondsModes.map((mode) => (
              <NativeSelectOption key={mode} value={mode}>
                {units[mode]}
              </NativeSelectOption>
            ))}
          </NativeSelect>
        )}
        {image && (
          <section className='grid gap-3 rounded-lg border p-3'>
            <div className='flex items-center justify-between gap-2 font-medium'>
              {t('Charge for input images')}
              <Switch
                aria-label={t('Charge for input images')}
                checked={p.input != null}
                onCheckedChange={(enabled) => {
                  form.setValue('input', enabled ? '' : undefined)
                  form.setValue('free_inputs', enabled ? 0 : undefined)
                }}
              />
            </div>
            {p.input != null && (
              <div className='grid gap-3 @sm/rates:grid-cols-2'>
                <label className='grid gap-1.5'>
                  {t('Input price')} · {currency} · {units.image}
                  <MediaPriceInput
                    form={form}
                    name='input'
                    invalid={attempted && path?.[0] === 'input'}
                  />
                </label>
                <label className='grid gap-1.5'>
                  {t('Free inputs per request')}
                  <Input
                    type='number'
                    min={0}
                    max={128}
                    value={
                      Number.isNaN(p.free_inputs) ? '' : (p.free_inputs ?? 0)
                    }
                    onChange={(e) =>
                      form.setValue('free_inputs', e.target.valueAsNumber)
                    }
                    aria-invalid={attempted && path?.[0] === 'free_inputs'}
                  />
                </label>
              </div>
            )}
          </section>
        )}
        <MediaRateRows
          key={p.mode}
          form={form}
          pricing={p}
          invalid={attempted ? path?.join('.') : undefined}
          conflict={conflict}
        />
        {(attempted || conflict) && problem && (
          <p role='alert' tabIndex={-1} className='text-destructive text-sm'>
            {problem}
          </p>
        )}
        {children}
      </FieldSet>
      <footer className='flex shrink-0 flex-wrap items-center gap-2 border-t p-3'>
        {error && (
          <p role='alert' className='text-destructive w-full break-words'>
            {error}
          </p>
        )}
        {saved && (
          <Button
            type='button'
            size='sm'
            variant='ghost'
            className='text-muted-foreground'
            disabled={saving}
            onClick={() => setReview('remove')}
          >
            {t('Restore base pricing')}
          </Button>
        )}
        <div className='ml-auto flex flex-wrap items-center gap-2'>
          {dirty && (
            <span className='text-muted-foreground text-xs'>
              {t('Unsaved changes')}
            </span>
          )}
          <Button
            type='button'
            variant='outline'
            disabled={!hasDraft || saving}
            onClick={() => {
              setAttempted(false)
              setError('')
              onReset()
            }}
          >
            {t('Reset')}
          </Button>
          <Button type='submit' disabled={!dirty || saving || staleTime}>
            {t('Save changes')}
          </Button>
        </div>
      </footer>
      <ConfirmDialog
        open={!!review && (removing || !staleTime)}
        onOpenChange={(open) => {
          if (!open && !saving) setReview(undefined)
        }}
        title={removing ? t('Restore base pricing') : t('Save model prices')}
        desc={<span className='break-all'>{name}</span>}
        destructive={removing}
        confirmText={removing ? t('Restore base pricing') : t('Save')}
        isLoading={saving}
        handleConfirm={commit}
      >
        {removing ? (
          <p className='text-sm'>
            {t(
              'This removes the media rates for this model. Saved time-based pricing stays in effect.'
            )}
          </p>
        ) : (
          <div className='max-h-[55dvh] space-y-3 overflow-y-auto text-sm'>
            <MediaRates pricing={p} exact />
            <div className='space-y-1 border-t pt-3'>
              <strong>
                {t('Time-based pricing')} ·{' '}
                {schedule.enabled ? schedule.timezone : t('Disabled')}
              </strong>
              {schedule.enabled &&
                schedule.rules.map((rule) => (
                  <p key={JSON.stringify(rule)}>
                    {rule.weekdays
                      .map((day) => weekdayLabel(day, i18n.language))
                      .join(' ')}{' '}
                    · {rule.start}–{rule.end} · {rule.multiplier}×
                  </p>
                ))}
            </div>
          </div>
        )}
      </ConfirmDialog>
    </form>
  )
}
