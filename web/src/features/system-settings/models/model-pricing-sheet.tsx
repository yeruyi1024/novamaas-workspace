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
import { zodResolver } from '@hookform/resolvers/zod'
import { AlertTriangle, Save } from 'lucide-react'
import {
  forwardRef,
  useCallback,
  useEffect,
  useImperativeHandle,
  useMemo,
  useState,
} from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { sideDrawerContentClassName } from '@/components/drawer-layout'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import {
  Field,
  FieldDescription,
  FieldGroup,
  FieldLabel,
} from '@/components/ui/field'
import {
  Form,
  FormControl,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import {
  InputGroup,
  InputGroupAddon,
  InputGroupInput,
} from '@/components/ui/input-group'
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { ScheduleEditor } from '@/components/weekly-schedule'
import { cn } from '@/lib/utils'
import {
  emptySchedule,
  scheduleError,
  type WeeklySchedule,
} from '@/lib/weekly-schedule'

import { scheduleSchema, type MediaEditorContext } from './media-pricing'
import { MediaPricingForm } from './media-pricing-form'
import {
  displayPrice,
  validBasePrice,
  type PriceCurrency,
} from './model-currency'
import {
  EMPTY_LANE_ENABLED,
  EMPTY_LANE_PRICES,
  buildPreviewRows,
  createInitialLaneState,
  createInitialVideoPricingDraft,
  createModelPricingSchema,
  displayVideoDraft,
  hasValue,
  laneConfigs,
  numericDraftRegex,
  ratioFieldByLane,
  toNumberOrNull,
  videoPricingDraftToConfig,
  type LaneKey,
  type ModelPricingFormValues,
  type ModelRatioData,
  type PricingMode,
  type VideoPricingDraft,
} from './model-pricing-core'
import { PriceInput, PriceLane } from './model-pricing-inputs'
import { usePriceView } from './pricing-currency-context'
import { dividePrice } from './pricing-format'
import { useMediaPricingEditor } from './use-media-pricing-editor'
import { VideoPricingEditor } from './video-pricing-editor'

export type { ModelRatioData } from './model-pricing-core'

type ModelPricingSheetProps = {
  media?: MediaEditorContext
  open: boolean
  onOpenChange: (open: boolean) => void
  editData?: ModelRatioData | null
  onSave?: () => void | Promise<void>
  isSaving?: boolean
}

type ModelPricingEditorPanelProps = Omit<
  ModelPricingSheetProps,
  'open' | 'onOpenChange'
> & {
  className?: string
}

export type ModelPricingEditorPanelHandle = {
  hasPriceEdits: () => boolean
  commitDraft: () => Promise<ModelRatioData | null>
}

export const ModelPricingSheet = forwardRef<
  ModelPricingEditorPanelHandle,
  ModelPricingSheetProps
>(function ModelPricingSheet(
  { open, onOpenChange, editData, onSave, isSaving, media },
  ref
) {
  const { t } = useTranslation()
  const title = editData ? t('Edit model pricing') : t('Add model pricing')
  const description = editData?.name || t('New model')

  return (
    <Sheet open={open} onOpenChange={onOpenChange}>
      <SheetContent
        side='right'
        className={sideDrawerContentClassName('sm:max-w-2xl')}
      >
        <SheetHeader className='sr-only'>
          <SheetTitle>{title}</SheetTitle>
          <SheetDescription>{description}</SheetDescription>
        </SheetHeader>
        <ModelPricingEditorPanel
          ref={ref}
          media={media}
          editData={editData}
          onSave={onSave}
          isSaving={isSaving}
          className='h-full rounded-none border-0'
        />
      </SheetContent>
    </Sheet>
  )
})

export const ModelPricingEditorPanel = forwardRef<
  ModelPricingEditorPanelHandle,
  ModelPricingEditorPanelProps
>(function ModelPricingEditorPanel(
  { editData, className, onSave, isSaving, media },
  ref
) {
  const { t } = useTranslation()
  const [selectedMode, setPricingMode] = useState<PricingMode | null>(null)
  const pricingMode = selectedMode ?? 'per-token'
  const [promptPrice, setPromptPrice] = useState('')
  const [lanePrices, setLanePrices] = useState<Record<LaneKey, string>>({
    ...EMPTY_LANE_PRICES,
  })
  const [laneEnabled, setLaneEnabled] = useState<Record<LaneKey, boolean>>({
    ...EMPTY_LANE_ENABLED,
  })
  const [billingExpr, setBillingExpr] = useState('')
  const [requestRuleExpr, setRequestRuleExpr] = useState('')
  const [videoPricingDraft, setVideoPricingDraft] = useState<VideoPricingDraft>(
    () => createInitialVideoPricingDraft(null)
  )
  const [videoPricingError, setVideoPricingError] = useState('')
  const view = usePriceView()
  const [priceEdited, setPriceEdited] = useState(false)
  const [baseCurrency, setCurrency] = useState<PriceCurrency>('USD')
  const [priceError, setPriceError] = useState(false)
  const [timeDraft, setTimeDraft] = useState<{
    base: string
    value: WeeklySchedule
  }>()
  const [confirmBase, setConfirmBase] = useState(false)
  const isEditMode = !!editData

  const form = useForm<ModelPricingFormValues>({
    resolver: zodResolver(createModelPricingSchema(t)),
    defaultValues: {
      name: '',
      price: '',
      ratio: '',
      cacheRatio: '',
      createCacheRatio: '',
      completionRatio: '',
      imageRatio: '',
      audioRatio: '',
      audioCompletionRatio: '',
    },
  })

  useEffect(() => {
    const nextLaneState = createInitialLaneState(editData)

    if (editData) {
      form.reset({
        name: editData.name,
        price: editData.price || '',
        ratio: editData.ratio || '',
        cacheRatio: editData.cacheRatio || '',
        createCacheRatio: editData.createCacheRatio || '',
        completionRatio: editData.completionRatio || '',
        imageRatio: editData.imageRatio || '',
        audioRatio: editData.audioRatio || '',
        audioCompletionRatio: editData.audioCompletionRatio || '',
      })
      let nextMode: PricingMode | null = editData.ratio ? 'per-token' : null
      if (editData.billingMode === 'video_per_second') {
        nextMode = 'video_per_second'
      } else if (editData.billingMode === 'tiered_expr') {
        nextMode = 'tiered_expr'
      } else if (editData.price) {
        nextMode = 'per-request'
      }
      setPricingMode(nextMode)
      setBillingExpr(editData.billingExpr || '')
      setRequestRuleExpr(editData.requestRuleExpr || '')
      setVideoPricingDraft(
        createInitialVideoPricingDraft(editData.videoPricing, editData.name)
      )
      setVideoPricingError('')
    } else {
      form.reset({
        name: '',
        price: '',
        ratio: '',
        cacheRatio: '',
        createCacheRatio: '',
        completionRatio: '',
        imageRatio: '',
        audioRatio: '',
        audioCompletionRatio: '',
      })
      setPricingMode(null)
      setBillingExpr('')
      setRequestRuleExpr('')
      setVideoPricingDraft(createInitialVideoPricingDraft(null))
      setVideoPricingError('')
    }

    setPromptPrice(nextLaneState.promptPrice)
    setLanePrices(nextLaneState.prices)
    setLaneEnabled(nextLaneState.enabled)
    setPriceEdited(false)
    setCurrency(editData?.currency ?? 'USD')
    setPriceError(false)
    setTimeDraft(undefined)
  }, [editData, form])

  const setFormValue = (field: keyof ModelPricingFormValues, value: string) => {
    form.setValue(field, value, {
      shouldDirty: true,
      shouldValidate: true,
    })
  }

  const watchedValues = form.watch()
  const name = editData?.name ?? watchedValues.name.trim()
  const mediaEditor = useMediaPricingEditor(media, name, isEditMode)
  const { active: mediaActive, saved: savedMedia } = mediaEditor
  const baseTab = media ? selectedMode : pricingMode
  const choosingMode = !baseTab && !mediaActive
  const savedTime = scheduleSchema.safeParse(
    media && Object.hasOwn(media.options.schedules, name)
      ? media.options.schedules[name]
      : (editData?.timePricing ?? emptySchedule)
  )
  const schedule = timeDraft?.value ?? savedTime.data ?? emptySchedule
  const currentTime = JSON.stringify(savedTime.data)
  const timeChanged = !!timeDraft && JSON.stringify(schedule) !== currentTime
  const staleTime = timeChanged && timeDraft.base !== currentTime
  const timePricing =
    timeDraft || editData?.timePricing || schedule.enabled
      ? schedule
      : undefined
  const guard = media?.guard
  const dirty = priceEdited || timeChanged || mediaEditor.hasDraft
  useEffect(() => {
    guard?.onDirtyChange(dirty)
  }, [dirty, guard])
  const currency = view?.currency ?? baseCurrency
  const convert = (value: string) => displayPrice(value, baseCurrency, view)
  const displayedInput = convert(promptPrice)
  const displayedFixed = convert(watchedValues.price ?? '')
  const displayedLanes = { ...lanePrices }
  for (const { key } of laneConfigs) {
    displayedLanes[key] = convert(lanePrices[key])
  }
  const displayedVideo = displayVideoDraft(videoPricingDraft, view)
  const videoMode = pricingMode === 'video_per_second'
  const effectiveCurrency = videoMode ? displayedVideo.currency : currency
  const saveCurrency = videoMode ? videoPricingDraft.currency : baseCurrency
  const priceExists = videoMode
    ? !!editData?.videoPricing
    : !!(editData?.price || editData?.ratio)
  const showConversion =
    effectiveCurrency !== saveCurrency && (priceEdited || priceExists)

  // Changing the view never writes form state. A monetary edit adopts the
  // displayed denomination for all amounts in this model, exactly once.
  function beginPriceEdit() {
    setPriceEdited(true)
    setPriceError(false)
    if (baseCurrency === currency) return
    setCurrency(currency)
    setPromptPrice(displayedInput)
    setLanePrices(displayedLanes)
    setFormValue('price', displayedFixed)
    setFormValue(
      'ratio',
      displayedInput && displayedInput !== '.'
        ? dividePrice(displayedInput, 2)
        : ''
    )
  }

  const deriveLaneRatio = (
    lane: LaneKey,
    price: string,
    nextPromptPrice = displayedInput,
    nextLanePrices = displayedLanes
  ) => {
    const priceNumber = toNumberOrNull(price)
    if (priceNumber === null) return ''

    if (lane === 'audioOutput') {
      const audioInputPrice = toNumberOrNull(nextLanePrices.audioInput)
      if (audioInputPrice === null || audioInputPrice === 0) return ''
      return dividePrice(priceNumber, audioInputPrice)
    }

    const inputPrice = toNumberOrNull(nextPromptPrice)
    if (inputPrice === null || inputPrice === 0) return ''
    return dividePrice(priceNumber, inputPrice)
  }

  const syncLaneRatios = (
    nextPromptPrice = displayedInput,
    nextLanePrices = displayedLanes,
    nextLaneEnabled = laneEnabled
  ) => {
    const inputPrice = toNumberOrNull(nextPromptPrice)
    setFormValue('ratio', inputPrice !== null ? dividePrice(inputPrice, 2) : '')

    laneConfigs.forEach(({ key }) => {
      const ratioField = ratioFieldByLane[key]
      if (!nextLaneEnabled[key]) {
        setFormValue(ratioField, '')
        return
      }
      setFormValue(
        ratioField,
        deriveLaneRatio(
          key,
          nextLanePrices[key],
          nextPromptPrice,
          nextLanePrices
        )
      )
    })
  }

  const handlePromptPriceChange = (value: string) => {
    if (!numericDraftRegex.test(value)) return
    beginPriceEdit()
    setPromptPrice(value)
    syncLaneRatios(value, displayedLanes, laneEnabled)
  }

  const handleLanePriceChange = (lane: LaneKey, value: string) => {
    if (!numericDraftRegex.test(value)) return
    beginPriceEdit()
    const nextLanePrices = { ...displayedLanes, [lane]: value }
    setLanePrices(nextLanePrices)

    if (laneEnabled[lane]) {
      setFormValue(
        ratioFieldByLane[lane],
        deriveLaneRatio(lane, value, displayedInput, nextLanePrices)
      )
    }

    if (lane === 'audioInput' && laneEnabled.audioOutput) {
      setFormValue(
        'audioCompletionRatio',
        deriveLaneRatio(
          'audioOutput',
          nextLanePrices.audioOutput,
          displayedInput,
          nextLanePrices
        )
      )
    }
  }

  const handleLaneToggle = (lane: LaneKey, checked: boolean) => {
    setPriceEdited(true)
    const nextEnabled = { ...laneEnabled, [lane]: checked }
    let nextPrices = lanePrices

    if (!checked) {
      nextPrices = { ...nextPrices, [lane]: '' }
      setFormValue(ratioFieldByLane[lane], '')
      if (lane === 'audioInput') {
        nextEnabled.audioOutput = false
        nextPrices.audioOutput = ''
        setFormValue('audioCompletionRatio', '')
      }
    }

    setLaneEnabled(nextEnabled)
    setLanePrices(nextPrices)

    if (checked) {
      setFormValue(
        ratioFieldByLane[lane],
        deriveLaneRatio(lane, nextPrices[lane], promptPrice, nextPrices)
      )
    }
  }

  const handleModeChange = (value: string) => {
    if (mediaEditor.saving || isSaving) return
    if (
      media &&
      (value === 'image' ||
        value === 'output_seconds' ||
        value === 'video_tokens')
    ) {
      mediaEditor.select(
        value === 'output_seconds' ? mediaEditor.lastSeconds : value
      )
      return
    }
    mediaEditor.setActive(false)
    setPricingMode(value as PricingMode)
    setVideoPricingError('')
  }

  const previewRows = buildPreviewRows(
    { ...watchedValues, price: displayedFixed },
    pricingMode,
    billingExpr,
    requestRuleExpr,
    displayedInput,
    displayedLanes,
    laneEnabled,
    t,
    displayedVideo,
    currency
  )

  const warnings = useMemo(() => {
    const nextWarnings: string[] = []
    const hasConflict =
      !!editData?.price &&
      [
        editData.ratio,
        editData.completionRatio,
        editData.cacheRatio,
        editData.createCacheRatio,
        editData.imageRatio,
        editData.audioRatio,
        editData.audioCompletionRatio,
      ].some(hasValue)

    if (hasConflict) {
      nextWarnings.push(
        t(
          'This model has both fixed-price and token-price settings. Saving the current mode will rewrite the conflicting fields.'
        )
      )
    }

    if (
      pricingMode === 'per-token' &&
      toNumberOrNull(promptPrice) === null &&
      laneConfigs.some(
        ({ key }) => laneEnabled[key] && hasValue(lanePrices[key])
      )
    ) {
      nextWarnings.push(
        t('Input price is required before saving dependent prices.')
      )
    }

    if (
      pricingMode === 'per-token' &&
      laneEnabled.audioOutput &&
      !hasValue(lanePrices.audioInput)
    ) {
      nextWarnings.push(t('Audio output price requires an audio input price.'))
    }

    return nextWarnings
  }, [editData, laneEnabled, lanePrices, pricingMode, promptPrice, t])

  const validatePricingValues = useCallback(() => {
    if (timePricing && scheduleError(timePricing, true)) {
      return false
    }

    if (pricingMode === 'per-token' || pricingMode === 'per-request') {
      const price =
        pricingMode === 'per-token' ? promptPrice : form.getValues('price')
      const invalid =
        (!!savedMedia ||
          baseCurrency === 'CNY' ||
          editData?.currency === 'CNY') &&
        (!validBasePrice(price) ||
          (pricingMode === 'per-token' &&
            laneConfigs.some(
              ({ key }) =>
                laneEnabled[key] &&
                (!validBasePrice(lanePrices[key]) ||
                  Number(promptPrice) === 0 ||
                  (key === 'audioOutput' && !Number(lanePrices.audioInput)))
            )))
      setPriceError(invalid)
      if (invalid) {
        return false
      }
    }
    if (pricingMode === 'video_per_second') {
      const parsed = videoPricingDraftToConfig(
        videoPricingDraft,
        form.getValues('name')
      )
      if (!parsed.config) {
        setVideoPricingError(
          t(
            parsed.errorKey || 'Invalid video per-second pricing configuration.'
          )
        )
        return false
      }
      setVideoPricingError('')
      return true
    }

    if (
      pricingMode === 'per-token' &&
      toNumberOrNull(promptPrice) === null &&
      laneConfigs.some(
        ({ key }) => laneEnabled[key] && hasValue(lanePrices[key])
      )
    ) {
      form.setError('ratio', {
        message: t('Input price is required before saving dependent prices.'),
      })
      return false
    }

    if (
      pricingMode === 'per-token' &&
      laneEnabled.audioOutput &&
      !hasValue(lanePrices.audioInput)
    ) {
      form.setError('audioRatio', {
        message: t('Audio output price requires an audio input price.'),
      })
      return false
    }

    return true
  }, [
    baseCurrency,
    editData?.currency,
    savedMedia,
    timePricing,
    form,
    laneEnabled,
    lanePrices,
    pricingMode,
    promptPrice,
    t,
    videoPricingDraft,
  ])

  const buildSubmitData = useCallback(
    (values: ModelPricingFormValues) => {
      const data: ModelRatioData = {
        name: values.name.trim(),
        billingMode: pricingMode,
        timePricing,
        currency: baseCurrency,
        price: pricingMode === 'per-token' ? '' : values.price || '',
        ratio: values.ratio || '',
        cacheRatio: values.cacheRatio || '',
        createCacheRatio: values.createCacheRatio || '',
        completionRatio: values.completionRatio || '',
        imageRatio: values.imageRatio || '',
        audioRatio: values.audioRatio || '',
        audioCompletionRatio: values.audioCompletionRatio || '',
      }

      if (pricingMode === 'tiered_expr') {
        data.billingExpr = billingExpr
        data.requestRuleExpr = requestRuleExpr
      } else if (pricingMode === 'video_per_second') {
        const parsed = videoPricingDraftToConfig(videoPricingDraft, values.name)
        data.videoPricing = parsed.config
      }

      return data
    },
    [
      baseCurrency,
      billingExpr,
      pricingMode,
      requestRuleExpr,
      videoPricingDraft,
      timePricing,
    ]
  )

  useImperativeHandle(
    ref,
    () => ({
      hasPriceEdits: () =>
        !editData ||
        priceEdited ||
        pricingMode !== (editData.billingMode ?? 'per-token'),
      commitDraft: async () => {
        if (mediaActive || choosingMode || staleTime) return null
        const isValid = await form.trigger()
        if (!isValid || !validatePricingValues()) return null
        return buildSubmitData(form.getValues())
      },
    }),
    [
      form,
      validatePricingValues,
      mediaActive,
      choosingMode,
      staleTime,
      buildSubmitData,
      editData,
      priceEdited,
      pricingMode,
    ]
  )

  if (!savedTime.success) {
    return (
      <p role='alert'>
        {t('Time-based pricing')} · {t('Invalid JSON')}
      </p>
    )
  }
  const scheduleEditor = (
    <>
      <ScheduleEditor
        key={timeDraft?.base ?? currentTime}
        pricing
        value={schedule}
        onChange={(value) =>
          setTimeDraft(
            JSON.stringify(value) === currentTime
              ? undefined
              : { base: timeDraft?.base ?? currentTime, value }
          )
        }
      />
      {staleTime && (
        <div role='alert' className='flex flex-wrap items-center gap-2 text-sm'>
          <span className='text-destructive'>
            {t('The saved schedule changed while you were editing.')}
          </span>
          <Button
            type='button'
            variant='outline'
            onClick={() => setTimeDraft(undefined)}
          >
            {t('Use saved schedule')}
          </Button>
        </div>
      )}
    </>
  )

  return (
    <div
      className={cn(
        'bg-background @container/model-form flex min-h-0 flex-1 flex-col overflow-hidden rounded-xl border',
        className
      )}
    >
      <Form {...form}>
        <Tabs
          value={mediaActive ? mediaEditor.tab : baseTab}
          onValueChange={handleModeChange}
          className='min-h-0 flex-1 gap-0'
        >
          <header className='grid shrink-0 gap-3 border-b p-4'>
            <h3 className='truncate pe-9 text-base font-medium'>
              {editData?.name ?? t('Add model pricing')}
            </h3>
            {!isEditMode && (
              <FormField
                control={form.control}
                name='name'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Model name')}</FormLabel>
                    <FormControl>
                      <Input placeholder={t('gpt-4')} {...field} />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
            )}

            <TabsList
              aria-label={t('Billing mode')}
              className='flex w-full flex-wrap group-data-horizontal/tabs:h-auto [&>button]:min-h-8'
            >
              <TabsTrigger value='per-token'>{t('Per-token')}</TabsTrigger>
              <TabsTrigger value='per-request'>{t('Per-request')}</TabsTrigger>
              {media && (
                <>
                  <TabsTrigger value='image'>{t('Per image')}</TabsTrigger>
                  <TabsTrigger value='output_seconds'>
                    {t('Video per-second')}
                  </TabsTrigger>
                  <TabsTrigger value='video_tokens'>
                    {t('Video tokens')}
                  </TabsTrigger>
                </>
              )}
              {editData?.billingMode === 'tiered_expr' && (
                <TabsTrigger value='tiered_expr'>{t('Expression')}</TabsTrigger>
              )}
              {(!media || editData?.billingMode === 'video_per_second') && (
                <TabsTrigger value='video_per_second'>
                  {media ? t('Legacy video rates') : t('Video per-second')}
                </TabsTrigger>
              )}
            </TabsList>
          </header>
          {choosingMode && (
            <p className='text-muted-foreground p-4 text-sm'>
              {t('Choose a billing mode')}
            </p>
          )}
          {mediaActive && (
            <TabsContent
              value={mediaEditor.tab}
              className='flex min-h-0 flex-col'
            >
              <MediaPricingForm
                key={mediaEditor.pricing.mode}
                name={name}
                editor={mediaEditor}
                validateName={async () => {
                  if (!name) {
                    form.setError(
                      'name',
                      { message: t('Model name is required') },
                      { shouldFocus: true }
                    )
                    return false
                  }
                  return form.trigger('name', { shouldFocus: true })
                }}
                schedule={schedule}
                staleTime={staleTime}
                timeChanged={timeChanged}
                onReset={() => {
                  mediaEditor.reset()
                  setTimeDraft(undefined)
                }}
              >
                {scheduleEditor}
              </MediaPricingForm>
            </TabsContent>
          )}
          {!mediaActive && !choosingMode && (
            <form
              onSubmit={(event) => event.preventDefault()}
              className='flex min-h-0 flex-1 flex-col'
              autoComplete='off'
            >
              <div className='min-h-0 flex-1 overflow-y-auto p-4 pb-6'>
                <div className='grid items-start gap-4 @min-[800px]/model-form:grid-cols-[minmax(0,1fr)_minmax(200px,240px)]'>
                  <FieldGroup>
                    {pricingMode !== 'tiered_expr' && (
                      <p className='text-muted-foreground mt-1 text-xs'>
                        {showConversion
                          ? t(
                              'Converted from {{source}}. Editing a price saves this model in {{target}}.',
                              {
                                source: saveCurrency,
                                target: effectiveCurrency,
                              }
                            )
                          : t('Prices will be saved in {{currency}}.', {
                              currency: effectiveCurrency,
                            })}
                      </p>
                    )}
                    {warnings.length > 0 && (
                      <Alert variant='destructive'>
                        <AlertTriangle data-icon='inline-start' />
                        <AlertDescription>
                          <div className='flex flex-col gap-1'>
                            {warnings.map((warning) => (
                              <span key={warning}>{warning}</span>
                            ))}
                          </div>
                        </AlertDescription>
                      </Alert>
                    )}

                    {(pricingMode === 'per-token' ||
                      pricingMode === 'per-request') &&
                      priceError && (
                        <p role='alert' className='text-destructive text-sm'>
                          {t('Enter valid prices in the selected currency.')}
                        </p>
                      )}
                    <TabsContent value='per-token' className='pt-0'>
                      <FieldGroup className='gap-5'>
                        <Field>
                          <FieldLabel>{t('Input price')}</FieldLabel>
                          <PriceInput
                            currency={currency}
                            value={displayedInput}
                            placeholder='3'
                            onChange={handlePromptPriceChange}
                          />
                          <FieldDescription>
                            {t('{{currency}} per 1M tokens', { currency })}
                          </FieldDescription>
                        </Field>

                        <div className='grid grid-cols-[repeat(auto-fit,minmax(min(100%,400px),1fr))] gap-3'>
                          {laneConfigs.map((lane) => {
                            const disabled =
                              lane.key === 'audioOutput' &&
                              (!laneEnabled.audioInput ||
                                !hasValue(lanePrices.audioInput))
                            return (
                              <PriceLane
                                currency={currency}
                                key={lane.key}
                                title={t(lane.titleKey)}
                                description={t(lane.descriptionKey)}
                                placeholder={lane.placeholder}
                                value={displayedLanes[lane.key]}
                                enabled={laneEnabled[lane.key]}
                                disabled={disabled}
                                onEnabledChange={(checked) =>
                                  handleLaneToggle(lane.key, checked)
                                }
                                onChange={(value) =>
                                  handleLanePriceChange(lane.key, value)
                                }
                              />
                            )
                          })}
                        </div>
                      </FieldGroup>
                    </TabsContent>

                    <TabsContent value='per-request' className='pt-0'>
                      <FieldGroup className='gap-5'>
                        <FormField
                          control={form.control}
                          name='price'
                          render={({ field }) => (
                            <FormItem className='contents'>
                              <Field>
                                <FieldLabel>{t('Fixed price')}</FieldLabel>
                                <FormControl>
                                  <InputGroup>
                                    <InputGroupAddon>
                                      {currency === 'CNY' ? '¥' : '$'}
                                    </InputGroupAddon>
                                    <InputGroupInput
                                      inputMode='decimal'
                                      placeholder='0.01'
                                      {...field}
                                      value={displayedFixed}
                                      onChange={(event) => {
                                        const value = event.target.value
                                        if (numericDraftRegex.test(value)) {
                                          beginPriceEdit()
                                          field.onChange(value)
                                        }
                                      }}
                                    />
                                    <InputGroupAddon align='inline-end'>
                                      {t('per request')}
                                    </InputGroupAddon>
                                  </InputGroup>
                                </FormControl>
                                <FieldDescription>
                                  {t('{{currency}} per request', { currency })}
                                </FieldDescription>
                                <FormMessage />
                              </Field>
                            </FormItem>
                          )}
                        />
                      </FieldGroup>
                    </TabsContent>

                    {editData?.billingMode === 'tiered_expr' && (
                      <TabsContent value='tiered_expr'>
                        <pre className='break-all whitespace-pre-wrap'>
                          {billingExpr} {requestRuleExpr}
                        </pre>
                      </TabsContent>
                    )}
                    <TabsContent value='video_per_second' className='pt-0'>
                      <VideoPricingEditor
                        modelName={watchedValues.name}
                        draft={displayedVideo}
                        errorMessage={videoPricingError}
                        onChange={(next) => {
                          setPriceEdited(true)
                          setVideoPricingDraft(next)
                          if (videoPricingError) setVideoPricingError('')
                        }}
                      />
                    </TabsContent>
                    {editData?.billingMode === 'tiered_expr' && (
                      <p className='text-muted-foreground text-sm'>
                        {t(
                          'This multiplier also applies to expression discounts.'
                        )}
                      </p>
                    )}
                    {scheduleEditor}
                  </FieldGroup>

                  <aside className='bg-muted/20 sticky top-0 rounded-lg border'>
                    <div className='border-b px-3 py-2'>
                      <div className='text-sm font-medium'>{t('Preview')}</div>
                    </div>
                    <div className='divide-y'>
                      {previewRows.map((row) => (
                        <div key={row.key} className='grid gap-1 px-3 py-2.5'>
                          <span className='text-muted-foreground text-xs'>
                            {row.label}
                          </span>
                          <span
                            className={cn(
                              'min-w-0 text-sm',
                              row.multiline
                                ? 'font-mono text-xs leading-5 break-words whitespace-pre-wrap'
                                : 'truncate'
                            )}
                          >
                            {row.value}
                          </span>
                        </div>
                      ))}
                    </div>
                  </aside>
                </div>
              </div>
              {onSave && (
                <div className='bg-background/95 supports-[backdrop-filter]:bg-background/80 shrink-0 border-t p-3 backdrop-blur'>
                  <div className='flex flex-col-reverse gap-2 sm:flex-row sm:justify-end'>
                    <Button
                      type='button'
                      onClick={async () => {
                        if (!savedMedia) return onSave()
                        if ((await form.trigger()) && validatePricingValues()) {
                          setConfirmBase(true)
                        }
                      }}
                      disabled={isSaving || staleTime}
                      className='w-full sm:w-auto'
                    >
                      <Save data-icon='inline-start' />
                      {isSaving ? t('Saving...') : t('Save model prices')}
                    </Button>
                  </div>
                </div>
              )}
            </form>
          )}
        </Tabs>
        <ConfirmDialog
          open={confirmBase}
          onOpenChange={setConfirmBase}
          title={t('Save model prices')}
          desc={t(
            'This removes the media rates for this model. Saved time-based pricing stays in effect.'
          )}
          confirmText={t('Save')}
          isLoading={isSaving}
          handleConfirm={async () => {
            setConfirmBase(false)
            await onSave?.()
          }}
        />
      </Form>
    </div>
  )
})
