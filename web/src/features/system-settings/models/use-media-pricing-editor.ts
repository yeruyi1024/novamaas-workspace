import { useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import type { MediaPricing } from '@/features/pricing/types'
import type { WeeklySchedule } from '@/lib/weekly-schedule'

import { updateSystemOption } from '../api'
import { mediaKey, type MediaEditorContext } from './media-pricing'
import { usePriceView } from './pricing-currency-context'

type Mode = MediaPricing['mode']

function blankPricing(
  mode: Mode,
  currency: MediaPricing['currency']
): MediaPricing {
  return {
    mode,
    currency,
    rates: mode === 'io_seconds' ? [{ input: '', price: '' }] : [{ price: '' }],
  }
}

export function useMediaPricingEditor(
  media: MediaEditorContext | undefined,
  name: string,
  isEditMode: boolean
) {
  const { t } = useTranslation()
  const view = usePriceView()
  const saved =
    media && Object.hasOwn(media.options.prices, name)
      ? media.options.prices[name]
      : undefined
  const [active, setActive] = useState(isEditMode && !!saved)
  const [saving, setSaving] = useState(false)
  const [drafts, setDrafts] = useState<Partial<Record<Mode, MediaPricing>>>({})
  const [lastSeconds, setLastSeconds] = useState<Mode>('output_seconds')
  const form = useForm<MediaPricing>({
    defaultValues:
      isEditMode && saved
        ? { ...saved, rates: saved.rates ?? [] }
        : blankPricing('image', view?.currency ?? 'CNY'),
  })
  const pricing = form.watch()
  const { mode, currency } = pricing
  const seconds = mode !== 'image' && mode !== 'video_tokens'
  const tab = seconds ? 'output_seconds' : mode
  const original = saved ? { ...saved, rates: saved.rates ?? [] } : undefined
  const initial =
    original?.mode === mode ? original : blankPricing(mode, currency)
  const dirty = JSON.stringify(pricing) !== JSON.stringify(initial)
  const hasDraft = dirty || Object.keys(drafts).length > 0

  function select(modeToOpen: Mode) {
    setActive(true)
    if (modeToOpen === mode) return
    if (seconds) setLastSeconds(mode)
    const next = { ...drafts }
    if (dirty) next[mode] = form.getValues()
    const target =
      next[modeToOpen] ??
      (original?.mode === modeToOpen
        ? original
        : blankPricing(modeToOpen, view?.currency ?? currency))
    delete next[modeToOpen]
    setDrafts(next)
    form.reset(target)
  }

  function reset(value = saved) {
    setDrafts({})
    form.reset(
      value
        ? { ...value, rates: value.rates ?? [] }
        : blankPricing(mode, view?.currency ?? currency)
    )
  }

  async function save(next?: MediaPricing, time?: WeeklySchedule) {
    if (!media || !name) return
    const { prices, schedules } = media.options
    setSaving(true)
    try {
      const result = await updateSystemOption({
        key: mediaKey,
        value: JSON.stringify({ ...prices, [name]: next }),
        ...(time && {
          time_pricing: JSON.stringify({ ...schedules, [name]: time }),
        }),
      })
      if (!result.success) throw new Error(result.message || t('Save failed'))
      await media.onSaved(name, next)
      media.guard.onDirtyChange(false)
      if (next) reset(next)
      toast.success(t('Model prices saved successfully'))
    } finally {
      setSaving(false)
    }
  }

  return {
    active,
    setActive,
    saved,
    form,
    pricing,
    tab,
    lastSeconds: seconds ? mode : lastSeconds,
    select,
    dirty,
    hasDraft,
    reset,
    saving,
    save,
  }
}
