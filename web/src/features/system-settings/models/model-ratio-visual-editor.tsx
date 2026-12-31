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

import { useQueryClient } from '@tanstack/react-query'
import type {
  ColumnFiltersState,
  PaginationState,
  RowSelectionState,
  VisibilityState,
  SortingState,
} from '@tanstack/react-table'
import { Copy, Plus, X } from 'lucide-react'
import {
  useState,
  useMemo,
  memo,
  useCallback,
  useEffect,
  forwardRef,
  useImperativeHandle,
  useRef,
} from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import {
  DataTableBulkActions,
  DataTableToolbar,
  DataTablePagination,
  DataTableRow,
  DataTableView,
  useDataTable,
} from '@/components/data-table'
import { Button } from '@/components/ui/button'
import { combineBillingExpr } from '@/features/pricing/lib/billing-expr'
import type { VideoPricingConfig } from '@/features/pricing/types'
import { useMediaQuery } from '@/hooks'
import { cn } from '@/lib/utils'
import type { WeeklySchedule } from '@/lib/weekly-schedule'

import { useSystemOptions } from '../hooks/use-system-options'
import { safeJsonParse } from '../utils/json-parser'
import {
  mediaKey,
  readMediaOptions,
  type ModelDraftGuard,
  type MediaEditorContext,
} from './media-pricing'
import type { CNYPriceMap } from './model-currency'
import type { PricingMode } from './model-pricing-core'
import {
  ModelPricingEditorPanel,
  type ModelPricingEditorPanelHandle,
  ModelPricingSheet,
  type ModelRatioData,
} from './model-pricing-sheet'
import {
  buildModelSnapshots,
  getSnapshotSignature,
  isBasePricingUnset,
  type ModelRow,
} from './model-pricing-snapshots'
import { buildModelRatioColumns } from './model-ratio-table-columns'
import { usePriceView } from './pricing-currency-context'

type ModelRatioVisualEditorProps = {
  guard: ModelDraftGuard
  savedModelPrice: string
  savedModelCNYPrice: string
  savedModelRatio: string
  savedCacheRatio: string
  savedCreateCacheRatio: string
  savedCompletionRatio: string
  savedImageRatio: string
  savedAudioRatio: string
  savedAudioCompletionRatio: string
  savedBillingMode: string
  savedBillingExpr: string
  savedVideoPricing: string
  savedTimePricing: string
  modelPrice: string
  modelCNYPrice: string
  modelRatio: string
  cacheRatio: string
  createCacheRatio: string
  completionRatio: string
  imageRatio: string
  audioRatio: string
  audioCompletionRatio: string
  billingMode: string
  billingExpr: string
  videoPricing: string
  timePricing: string
  candidateModelNames?: string[]
  candidateModelsLoading?: boolean
  filterMode?: 'all' | 'unset'
  onChange: (field: string, value: string) => void
  onSave: () => void | Promise<void>
  isSaving: boolean
}

export type ModelRatioVisualEditorHandle = {
  commitOpenEditor: () => Promise<
    boolean | { remainingMedia: string; onSaved: () => void }
  >
}

const STORAGE_KEY = 'model-ratio-column-visibility'

const ModelRatioVisualEditorComponent = forwardRef<
  ModelRatioVisualEditorHandle,
  ModelRatioVisualEditorProps
>(function ModelRatioVisualEditor(
  {
    guard,
    savedModelPrice,
    savedModelCNYPrice,
    savedModelRatio,
    savedCacheRatio,
    savedCreateCacheRatio,
    savedCompletionRatio,
    savedImageRatio,
    savedAudioRatio,
    savedAudioCompletionRatio,
    savedBillingMode,
    savedBillingExpr,
    savedVideoPricing,
    savedTimePricing,
    modelPrice,
    modelCNYPrice,
    modelRatio,
    cacheRatio,
    createCacheRatio,
    completionRatio,
    imageRatio,
    audioRatio,
    audioCompletionRatio,
    billingMode,
    billingExpr,
    videoPricing,
    timePricing,
    candidateModelNames,
    candidateModelsLoading,
    filterMode = 'all',
    onChange,
    onSave,
    isSaving,
  },
  ref
) {
  const { t } = useTranslation()
  const query = useSystemOptions()
  const client = useQueryClient()
  const mediaOptions = useMemo(
    () =>
      query.data?.success && query.data.data
        ? readMediaOptions(query.data.data)
        : undefined,
    [query.data]
  )
  const isMobile = useMediaQuery('(max-width: 767px)')
  const [editorOpen, setEditorOpen] = useState(false)
  const [editData, setEditData] = useState<ModelRatioData | null>(null)
  const [sorting, setSorting] = useState<SortingState>([])
  const [columnFilters, setColumnFilters] = useState<ColumnFiltersState>([])
  const [globalFilter, setGlobalFilter] = useState('')
  const [rowSelection, setRowSelection] = useState<RowSelectionState>({})
  const editorPanelRef = useRef<ModelPricingEditorPanelHandle>(null)
  const [pagination, setPagination] = useState<PaginationState>({
    pageIndex: 0,
    pageSize: 20,
  })
  const [columnVisibility, setColumnVisibility] = useState<VisibilityState>(
    () => {
      const saved = localStorage.getItem(STORAGE_KEY)
      if (saved) {
        try {
          return safeJsonParse<VisibilityState>(saved, {
            fallback: {
              cacheRatio: false,
              createCacheRatio: false,
              imageRatio: false,
              audioRatio: false,
              audioCompletionRatio: false,
            },
            silent: true,
          })
        } catch {
          return {
            cacheRatio: false,
            createCacheRatio: false,
            imageRatio: false,
            audioRatio: false,
            audioCompletionRatio: false,
          }
        }
      }
      return {
        cacheRatio: false,
        createCacheRatio: false,
        imageRatio: false,
        audioRatio: false,
        audioCompletionRatio: false,
      }
    }
  )

  useEffect(() => {
    localStorage.setItem(STORAGE_KEY, JSON.stringify(columnVisibility))
  }, [columnVisibility])

  const models = useMemo(() => {
    const savedRows = buildModelSnapshots({
      modelPrice: savedModelPrice,
      modelCNYPrice: savedModelCNYPrice,
      modelRatio: savedModelRatio,
      cacheRatio: savedCacheRatio,
      createCacheRatio: savedCreateCacheRatio,
      completionRatio: savedCompletionRatio,
      imageRatio: savedImageRatio,
      audioRatio: savedAudioRatio,
      audioCompletionRatio: savedAudioCompletionRatio,
      billingMode: savedBillingMode,
      billingExpr: savedBillingExpr,
      videoPricing: savedVideoPricing,
      timePricing: savedTimePricing,
    })
    const draftRows = buildModelSnapshots({
      modelPrice,
      modelCNYPrice,
      modelRatio,
      cacheRatio,
      createCacheRatio,
      completionRatio,
      imageRatio,
      audioRatio,
      audioCompletionRatio,
      billingMode,
      billingExpr,
      videoPricing,
      timePricing,
    })

    const savedByName = new Map(savedRows.map((row) => [row.name, row]))
    const draftByName = new Map(draftRows.map((row) => [row.name, row]))
    const modelNames =
      filterMode === 'unset'
        ? new Set(candidateModelNames ?? [])
        : new Set([
            ...savedByName.keys(),
            ...draftByName.keys(),
            ...Object.keys(mediaOptions?.prices ?? {}),
            ...(candidateModelNames ?? []),
          ])

    return [...modelNames]
      .map((name) => {
        const saved = savedByName.get(name)
        const draft = draftByName.get(name)
        const displayed = saved ??
          draft ?? { name, billingMode: 'per-token', hasConflict: false }
        const mediaPricing =
          mediaOptions && Object.hasOwn(mediaOptions.prices, name)
            ? mediaOptions.prices[name]
            : undefined
        let effectiveMode = displayed.billingMode
        if (mediaPricing) {
          const { mode } = mediaPricing
          effectiveMode =
            mode === 'image' || mode === 'video_tokens'
              ? mode
              : 'video_per_second'
        } else if (isBasePricingUnset(displayed)) effectiveMode = 'unset'
        const savedSignature = getSnapshotSignature(saved)
        const draftSignature = getSnapshotSignature(draft)

        return {
          ...displayed,
          billingMode: effectiveMode,
          hasConflict: !mediaPricing && displayed.hasConflict,
          mediaPricing,
          saved,
          draft,
          isDraftChanged: savedSignature !== draftSignature,
          isDraftDeleted: Boolean(saved && !draft),
          isDraftNew: Boolean(!saved && draft),
        }
      })
      .filter((row) => !row.isDraftDeleted || !!row.mediaPricing)
      .filter(
        (row) =>
          filterMode !== 'unset' ||
          (!row.mediaPricing && isBasePricingUnset(row.saved))
      )
      .sort((a, b) => a.name.localeCompare(b.name))
  }, [
    candidateModelNames,
    mediaOptions,
    filterMode,
    savedModelPrice,
    savedModelCNYPrice,
    savedModelRatio,
    savedCacheRatio,
    savedCreateCacheRatio,
    savedCompletionRatio,
    savedImageRatio,
    savedAudioRatio,
    savedAudioCompletionRatio,
    savedBillingMode,
    savedBillingExpr,
    savedVideoPricing,
    savedTimePricing,
    modelPrice,
    modelCNYPrice,
    modelRatio,
    cacheRatio,
    createCacheRatio,
    completionRatio,
    imageRatio,
    audioRatio,
    audioCompletionRatio,
    billingMode,
    billingExpr,
    videoPricing,
    timePricing,
  ])

  const modeCounts = useMemo(() => {
    const counts: Record<string, number> = {}
    for (const model of models) {
      const mode = model.billingMode ?? 'per-token'
      counts[mode] = (counts[mode] ?? 0) + 1
    }
    return counts
  }, [models])

  function closeEditor() {
    setEditorOpen(false)
    setEditData(null)
  }

  const media: MediaEditorContext | undefined = mediaOptions && {
    options: mediaOptions,
    guard,
    onSaved: async (name, next) => {
      await client.invalidateQueries({ queryKey: ['system-options'] })
      if (!next || filterMode === 'unset') {
        closeEditor()
      } else {
        setEditData({ ...editData, name })
      }
    },
  }

  const handleEdit = useCallback(
    (model: ModelRow) => {
      if (editorOpen && editData?.name === model.name) {
        return
      }
      guard.navigate(() => {
        const editableModel = model.draft ?? model.saved ?? model
        let editBillingMode: PricingMode = 'per-token'
        if (
          editableModel.billingMode === 'video_per_second' &&
          editableModel.videoPricing
        ) {
          editBillingMode = 'video_per_second'
        } else if (editableModel.billingMode === 'tiered_expr') {
          editBillingMode = 'tiered_expr'
        } else if (editableModel.price && editableModel.price !== '') {
          editBillingMode = 'per-request'
        }
        setEditData({
          name: editableModel.name,
          price: editableModel.price,
          ratio: editableModel.ratio,
          cacheRatio: editableModel.cacheRatio,
          createCacheRatio: editableModel.createCacheRatio,
          completionRatio: editableModel.completionRatio,
          imageRatio: editableModel.imageRatio,
          audioRatio: editableModel.audioRatio,
          audioCompletionRatio: editableModel.audioCompletionRatio,
          billingMode: editBillingMode,
          billingExpr: editableModel.billingExpr,
          requestRuleExpr: editableModel.requestRuleExpr,
          videoPricing: editableModel.videoPricing,
          timePricing: editableModel.timePricing,
          currency: editableModel.currency,
        })
        setEditorOpen(true)
      })
    },
    [guard, editorOpen, editData?.name]
  )

  const handleAdd = useCallback(() => {
    guard.navigate(() => {
      setEditData(null)
      setEditorOpen(true)
    })
  }, [guard])

  const handleDelete = useCallback(
    (name: string) => {
      const priceMap = safeJsonParse<Record<string, number>>(modelPrice, {
        fallback: {},
        silent: true,
      })
      const ratioMap = safeJsonParse<Record<string, number>>(modelRatio, {
        fallback: {},
        silent: true,
      })
      const cacheMap = safeJsonParse<Record<string, number>>(cacheRatio, {
        fallback: {},
        silent: true,
      })
      const createCacheMap = safeJsonParse<Record<string, number>>(
        createCacheRatio,
        { fallback: {}, silent: true }
      )
      const completionMap = safeJsonParse<Record<string, number>>(
        completionRatio,
        { fallback: {}, silent: true }
      )
      const imageMap = safeJsonParse<Record<string, number>>(imageRatio, {
        fallback: {},
        silent: true,
      })
      const audioMap = safeJsonParse<Record<string, number>>(audioRatio, {
        fallback: {},
        silent: true,
      })
      const audioCompletionMap = safeJsonParse<Record<string, number>>(
        audioCompletionRatio,
        { fallback: {}, silent: true }
      )
      const billingModeMap = safeJsonParse<Record<string, string>>(
        billingMode,
        { fallback: {}, silent: true }
      )
      const billingExprMap = safeJsonParse<Record<string, string>>(
        billingExpr,
        { fallback: {}, silent: true }
      )
      const cnyMap = safeJsonParse<CNYPriceMap>(modelCNYPrice, {
        fallback: {},
        silent: true,
      })
      const timePricingMap = safeJsonParse<Record<string, WeeklySchedule>>(
        timePricing,
        { fallback: {}, silent: true }
      )
      const videoPricingMap = safeJsonParse<Record<string, VideoPricingConfig>>(
        videoPricing,
        { fallback: {}, silent: true }
      )

      delete priceMap[name]
      delete ratioMap[name]
      delete cacheMap[name]
      delete createCacheMap[name]
      delete completionMap[name]
      delete imageMap[name]
      delete audioMap[name]
      delete audioCompletionMap[name]
      delete billingModeMap[name]
      delete billingExprMap[name]
      delete videoPricingMap[name]
      delete timePricingMap[name]
      delete cnyMap[name]

      onChange('ModelCNYPrice', JSON.stringify(cnyMap, null, 2))
      onChange('ModelPrice', JSON.stringify(priceMap, null, 2))
      onChange('ModelRatio', JSON.stringify(ratioMap, null, 2))
      onChange('CacheRatio', JSON.stringify(cacheMap, null, 2))
      onChange('CreateCacheRatio', JSON.stringify(createCacheMap, null, 2))
      onChange('CompletionRatio', JSON.stringify(completionMap, null, 2))
      onChange('ImageRatio', JSON.stringify(imageMap, null, 2))
      onChange('AudioRatio', JSON.stringify(audioMap, null, 2))
      onChange(
        'AudioCompletionRatio',
        JSON.stringify(audioCompletionMap, null, 2)
      )
      onChange(
        'billing_setting.billing_mode',
        JSON.stringify(billingModeMap, null, 2)
      )
      onChange(
        'billing_setting.billing_expr',
        JSON.stringify(billingExprMap, null, 2)
      )
      onChange(
        'billing_setting.time_pricing',
        JSON.stringify(timePricingMap, null, 2)
      )
      onChange(
        'billing_setting.video_pricing',
        JSON.stringify(videoPricingMap, null, 2)
      )

      if (editData?.name === name) {
        setEditData(null)
        setEditorOpen(false)
      }
    },
    [
      modelPrice,
      modelCNYPrice,
      modelRatio,
      cacheRatio,
      createCacheRatio,
      completionRatio,
      imageRatio,
      audioRatio,
      audioCompletionRatio,
      billingMode,
      billingExpr,
      videoPricing,
      timePricing,
      onChange,
      editData,
    ]
  )

  const view = usePriceView()
  const columns = useMemo(
    () =>
      buildModelRatioColumns({
        view,
        onDelete: handleDelete,
        onEdit: handleEdit,
        deleteDisabled: filterMode === 'unset',
        t,
      }),
    [handleEdit, handleDelete, filterMode, t, view]
  )

  const ensurePageInRange = useCallback((pageCount: number) => {
    setPagination((prev) =>
      pageCount > 0 && prev.pageIndex >= pageCount
        ? { ...prev, pageIndex: pageCount - 1 }
        : prev
    )
  }, [])

  const { table } = useDataTable({
    data: models,
    columns,
    getRowId: (row) => row.name,
    ensurePageInRange,
    sorting,
    columnFilters,
    globalFilter,
    columnVisibility,
    pagination,
    rowSelection,
    enableRowSelection: (row) => !row.original.mediaPricing,
    onSortingChange: setSorting,
    onColumnFiltersChange: setColumnFilters,
    onGlobalFilterChange: setGlobalFilter,
    onColumnVisibilityChange: setColumnVisibility,
    onPaginationChange: setPagination,
    onRowSelectionChange: setRowSelection,
    autoResetPageIndex: false,
    globalFilterFn: (row, _columnId, filterValue) => {
      const searchValue = String(filterValue).toLowerCase()
      return row.original.name.toLowerCase().includes(searchValue)
    },
  })

  const persistPricingData = useCallback(
    (data: ModelRatioData, targetNames: string[] = [data.name]) => {
      const priceMap = safeJsonParse<Record<string, number>>(modelPrice, {
        fallback: {},
        silent: true,
      })
      const ratioMap = safeJsonParse<Record<string, number>>(modelRatio, {
        fallback: {},
        silent: true,
      })
      const cacheMap = safeJsonParse<Record<string, number>>(cacheRatio, {
        fallback: {},
        silent: true,
      })
      const createCacheMap = safeJsonParse<Record<string, number>>(
        createCacheRatio,
        { fallback: {}, silent: true }
      )
      const completionMap = safeJsonParse<Record<string, number>>(
        completionRatio,
        { fallback: {}, silent: true }
      )
      const imageMap = safeJsonParse<Record<string, number>>(imageRatio, {
        fallback: {},
        silent: true,
      })
      const audioMap = safeJsonParse<Record<string, number>>(audioRatio, {
        fallback: {},
        silent: true,
      })
      const audioCompletionMap = safeJsonParse<Record<string, number>>(
        audioCompletionRatio,
        { fallback: {}, silent: true }
      )
      const billingModeMap = safeJsonParse<Record<string, string>>(
        billingMode,
        { fallback: {}, silent: true }
      )
      const billingExprMap = safeJsonParse<Record<string, string>>(
        billingExpr,
        { fallback: {}, silent: true }
      )
      const cnyMap = safeJsonParse<CNYPriceMap>(modelCNYPrice, {
        fallback: {},
        silent: true,
      })
      const timePricingMap = safeJsonParse<Record<string, WeeklySchedule>>(
        timePricing,
        { fallback: {}, silent: true }
      )
      const videoPricingMap = safeJsonParse<Record<string, VideoPricingConfig>>(
        videoPricing,
        { fallback: {}, silent: true }
      )

      const setIfPresent = (
        target: Record<string, number>,
        name: string,
        value: string | undefined
      ) => {
        if (!value || value === '') return
        const parsed = Number.parseFloat(value)
        if (Number.isFinite(parsed)) target[name] = parsed
      }

      targetNames.forEach((name) => {
        delete priceMap[name]
        delete ratioMap[name]
        delete cacheMap[name]
        delete createCacheMap[name]
        delete completionMap[name]
        delete imageMap[name]
        delete audioMap[name]
        delete audioCompletionMap[name]
        delete billingModeMap[name]
        delete billingExprMap[name]
        delete videoPricingMap[name]
        delete timePricingMap[name]
        delete cnyMap[name]

        if (data.timePricing) timePricingMap[name] = data.timePricing
        if (data.billingMode === 'video_per_second') {
          if (data.videoPricing) {
            billingModeMap[name] = 'video_per_second'
            videoPricingMap[name] = data.videoPricing
          }
        } else if (data.billingMode === 'tiered_expr') {
          const combined = combineBillingExpr(
            data.billingExpr || '',
            data.requestRuleExpr || ''
          )
          if (combined) {
            billingModeMap[name] = 'tiered_expr'
            billingExprMap[name] = combined
          }
          // Always serialize ratio/price values for tiered_expr models so they
          // serve as fallback during multi-instance sync delays. The backend's
          // ModelPriceHelper checks billing_mode first, so these values are
          // only consulted when billing_setting hasn't propagated yet.
          setIfPresent(priceMap, name, data.price)
          setIfPresent(ratioMap, name, data.ratio)
          setIfPresent(cacheMap, name, data.cacheRatio)
          setIfPresent(createCacheMap, name, data.createCacheRatio)
          setIfPresent(completionMap, name, data.completionRatio)
          setIfPresent(imageMap, name, data.imageRatio)
          setIfPresent(audioMap, name, data.audioRatio)
          setIfPresent(audioCompletionMap, name, data.audioCompletionRatio)
        } else if (data.billingMode === 'per-request') {
          if (data.currency === 'CNY') {
            cnyMap[name] = { per_request: Number(data.price) }
          } else setIfPresent(priceMap, name, data.price)
        } else {
          if (data.currency === 'CNY') {
            cnyMap[name] = { input_per_million: Number(data.ratio) * 2 }
          } else setIfPresent(ratioMap, name, data.ratio)
          setIfPresent(cacheMap, name, data.cacheRatio)
          setIfPresent(createCacheMap, name, data.createCacheRatio)
          setIfPresent(completionMap, name, data.completionRatio)
          setIfPresent(imageMap, name, data.imageRatio)
          setIfPresent(audioMap, name, data.audioRatio)
          setIfPresent(audioCompletionMap, name, data.audioCompletionRatio)
        }
      })

      onChange('ModelCNYPrice', JSON.stringify(cnyMap, null, 2))
      onChange('ModelPrice', JSON.stringify(priceMap, null, 2))
      onChange('ModelRatio', JSON.stringify(ratioMap, null, 2))
      onChange('CacheRatio', JSON.stringify(cacheMap, null, 2))
      onChange('CreateCacheRatio', JSON.stringify(createCacheMap, null, 2))
      onChange('CompletionRatio', JSON.stringify(completionMap, null, 2))
      onChange('ImageRatio', JSON.stringify(imageMap, null, 2))
      onChange('AudioRatio', JSON.stringify(audioMap, null, 2))
      onChange(
        'AudioCompletionRatio',
        JSON.stringify(audioCompletionMap, null, 2)
      )
      onChange(
        'billing_setting.billing_mode',
        JSON.stringify(billingModeMap, null, 2)
      )
      onChange(
        'billing_setting.billing_expr',
        JSON.stringify(billingExprMap, null, 2)
      )
      onChange(
        'billing_setting.time_pricing',
        JSON.stringify(timePricingMap, null, 2)
      )
      onChange(
        'billing_setting.video_pricing',
        JSON.stringify(videoPricingMap, null, 2)
      )
    },
    [
      modelPrice,
      modelCNYPrice,
      modelRatio,
      cacheRatio,
      createCacheRatio,
      completionRatio,
      imageRatio,
      audioRatio,
      audioCompletionRatio,
      billingMode,
      billingExpr,
      videoPricing,
      timePricing,
      onChange,
    ]
  )

  const handleBatchCopy = useCallback(async () => {
    if (!editData) {
      toast.error(t('Open a source model first'))
      return
    }

    let sourceData = editData
    if (editorOpen && editorPanelRef.current) {
      const committed = await editorPanelRef.current.commitDraft()
      if (!committed) return
      sourceData = committed
      setEditData(committed)
    }

    const targetNames = table
      .getFilteredSelectedRowModel()
      .rows.map((row) => row.original.name)

    if (targetNames.length === 0) {
      toast.error(t('Select at least one target model'))
      return
    }

    // Persist to the source model too, so targets never carry pricing the
    // source itself would lose if the editor draft were abandoned.
    persistPricingData(sourceData, [
      ...new Set([sourceData.name, ...targetNames]),
    ])
    table.resetRowSelection()
    toast.success(
      t('Applied {{name}} pricing to {{count}} models', {
        name: sourceData.name,
        count: targetNames.length,
      })
    )
  }, [editData, editorOpen, persistPricingData, t, table])

  useImperativeHandle(
    ref,
    () => ({
      commitOpenEditor: async () => {
        if (!editorOpen || !editorPanelRef.current) return true
        const data = await editorPanelRef.current.commitDraft()
        if (!data) return false
        if (mediaOptions && Object.hasOwn(mediaOptions.prices, data.name)) {
          persistPricingData(data)
          const remaining = { ...mediaOptions.prices }
          delete remaining[data.name]
          return {
            remainingMedia: JSON.stringify(remaining),
            onSaved: () => {
              guard.onDirtyChange(false)
              closeEditor()
            },
          }
        }
        if (!editorPanelRef.current.hasPriceEdits() && editData) {
          // Saving a schedule must not rewrite the underlying prices or normalize
          // legacy video aliases simply because a converted preview was open.
          if (
            JSON.stringify(editData.timePricing) !==
            JSON.stringify(data.timePricing)
          ) {
            const schedules = safeJsonParse<Record<string, WeeklySchedule>>(
              timePricing,
              { fallback: {}, silent: true }
            )
            if (data.timePricing) schedules[data.name] = data.timePricing
            else delete schedules[data.name]
            onChange(
              'billing_setting.time_pricing',
              JSON.stringify(schedules, null, 2)
            )
            setEditData({ ...editData, timePricing: data.timePricing })
          }
          return true
        }
        persistPricingData(data)
        setEditData(data)
        return true
      },
    }),
    [
      editorOpen,
      persistPricingData,
      editData,
      onChange,
      timePricing,
      mediaOptions,
      guard,
    ]
  )

  const hasRows = table.getRowModel().rows.length > 0

  let emptyStateText = t('No models configured. Use Add model to get started.')
  if (table.getState().globalFilter) {
    emptyStateText = t('No models match your search')
  } else if (filterMode === 'unset') {
    emptyStateText = candidateModelsLoading
      ? t('Loading...')
      : t('No models with unset prices')
  }

  if (query.isPending || candidateModelsLoading) return <p>{t('Loading...')}</p>
  if (
    !mediaOptions &&
    query.data?.data?.some((item) => item.key === mediaKey)
  ) {
    return (
      <p role='alert'>
        {t('Media rates')} · {t('Invalid JSON')}
      </p>
    )
  }
  return (
    <div className='flex flex-col gap-4'>
      <div
        className={cn(
          'grid h-[clamp(480px,calc(100dvh-13rem),900px)] min-h-0 grid-cols-1 gap-4',
          editorOpen &&
            'md:grid-cols-[minmax(270px,0.72fr)_minmax(0,1.28fr)] xl:grid-cols-[minmax(320px,0.68fr)_minmax(0,1.32fr)]'
        )}
      >
        <div className='flex min-h-0 min-w-0 flex-col gap-3'>
          <DataTableToolbar
            table={table}
            searchPlaceholder={t('Search models...')}
            searchDebounceMs={250}
            filters={[
              {
                columnId: 'billingMode',
                title: t('Mode'),
                options: [
                  {
                    label: t('Per image'),
                    value: 'image',
                    count: modeCounts.image ?? 0,
                  },
                  {
                    label: t('Video tokens'),
                    value: 'video_tokens',
                    count: modeCounts.video_tokens ?? 0,
                  },
                  {
                    label: t('Not configured'),
                    value: 'unset',
                    count: modeCounts.unset ?? 0,
                  },
                  {
                    label: t('Per-token'),
                    value: 'per-token',
                    count: modeCounts['per-token'],
                  },
                  {
                    label: t('Per-request'),
                    value: 'per-request',
                    count: modeCounts['per-request'],
                  },
                  {
                    label: t('Expression'),
                    value: 'tiered_expr',
                    count: modeCounts.tiered_expr,
                  },
                  {
                    label: t('Video per-second'),
                    value: 'video_per_second',
                    count: modeCounts.video_per_second,
                  },
                ],
              },
            ]}
            preActions={
              filterMode === 'unset' ? undefined : (
                <Button onClick={handleAdd}>
                  <Plus data-icon='inline-start' />
                  {t('Add model')}
                </Button>
              )
            }
          />

          {!hasRows ? (
            <div className='text-muted-foreground rounded-lg border border-dashed p-8 text-center'>
              {emptyStateText}
            </div>
          ) : (
            <DataTableView
              table={table}
              containerClassName='@container/pricing min-h-0 flex-1 rounded-md'
              tableContainerClassName='h-full'
              tableClassName='table-fixed'
              tableHeaderClassName='[&_tr]:border-b-0'
              splitHeaderScrollClassName='h-full'
              bodyContainerClassName='[scrollbar-gutter:stable]'
              splitHeader
              getColumnClassName={(id) => {
                if (id === 'priceSummary') {
                  return 'hidden @min-[852px]/pricing:table-cell'
                }
                if (id === 'billingMode') {
                  return 'hidden @min-[472px]/pricing:table-cell'
                }
              }}
              colgroup={
                <colgroup>
                  <col className='w-9' />
                  <col />
                  {table.getColumn('billingMode')?.getIsVisible() && (
                    <col className='hidden w-32 @min-[472px]/pricing:table-column' />
                  )}
                  {table.getColumn('priceSummary')?.getIsVisible() && (
                    <col className='hidden w-[42%] @min-[852px]/pricing:table-column' />
                  )}
                  <col className='w-24' />
                </colgroup>
              }
              renderRow={(row, { getCellClassName }) => (
                <DataTableRow
                  key={row.id}
                  row={row}
                  className={
                    editData?.name === row.original.name
                      ? 'bg-muted/45 hover:bg-muted/50 data-[state=selected]:bg-muted group'
                      : 'group'
                  }
                  getColumnClassName={(columnId) =>
                    columnId === 'actions' &&
                    editData?.name === row.original.name
                      ? getCellClassName(columnId, 'bg-muted')
                      : getCellClassName(columnId)
                  }
                  onClick={(event) => {
                    const target = event.target as HTMLElement
                    if (target.closest('button, [role="checkbox"]')) return
                    handleEdit(row.original)
                  }}
                />
              )}
            />
          )}

          {hasRows && <DataTablePagination table={table} />}
        </div>

        {editorOpen && !isMobile && (
          <div className='relative min-h-0 min-w-0'>
            <ModelPricingEditorPanel
              key={editData?.name}
              media={media}
              ref={editorPanelRef}
              editData={editData}
              onSave={onSave}
              isSaving={isSaving}
              className='h-full min-h-0'
            />
            <Button
              variant='ghost'
              size='icon-sm'
              className='absolute end-3 top-3'
              aria-label={t('Close')}
              onClick={() => guard.navigate(closeEditor)}
            >
              <X />
            </Button>
          </div>
        )}
      </div>

      <DataTableBulkActions table={table} entityName={t('model')}>
        <Button
          size='sm'
          disabled={!editData || !!mediaOptions?.prices[editData.name]}
          onClick={handleBatchCopy}
        >
          <Copy data-icon='inline-start' />
          {editData
            ? t('Copy {{name}} pricing', { name: editData.name })
            : t('Open a source model first')}
        </Button>
      </DataTableBulkActions>

      {isMobile && (
        <ModelPricingSheet
          key={editData?.name}
          media={media}
          ref={editorPanelRef}
          open={editorOpen}
          onOpenChange={(open) => {
            if (!open) guard.navigate(closeEditor)
          }}
          editData={editData}
          onSave={onSave}
          isSaving={isSaving}
        />
      )}
    </div>
  )
})

export const ModelRatioVisualEditor = memo(
  ModelRatioVisualEditorComponent,
  // Custom equality check - only re-render if JSON props actually changed
  (prevProps, nextProps) => {
    return (
      prevProps.guard === nextProps.guard &&
      prevProps.savedModelPrice === nextProps.savedModelPrice &&
      prevProps.savedModelCNYPrice === nextProps.savedModelCNYPrice &&
      prevProps.savedModelRatio === nextProps.savedModelRatio &&
      prevProps.savedCacheRatio === nextProps.savedCacheRatio &&
      prevProps.savedCreateCacheRatio === nextProps.savedCreateCacheRatio &&
      prevProps.savedCompletionRatio === nextProps.savedCompletionRatio &&
      prevProps.savedImageRatio === nextProps.savedImageRatio &&
      prevProps.savedAudioRatio === nextProps.savedAudioRatio &&
      prevProps.savedAudioCompletionRatio ===
        nextProps.savedAudioCompletionRatio &&
      prevProps.savedBillingMode === nextProps.savedBillingMode &&
      prevProps.savedVideoPricing === nextProps.savedVideoPricing &&
      prevProps.videoPricing === nextProps.videoPricing &&
      prevProps.savedTimePricing === nextProps.savedTimePricing &&
      prevProps.timePricing === nextProps.timePricing &&
      prevProps.savedBillingExpr === nextProps.savedBillingExpr &&
      prevProps.modelPrice === nextProps.modelPrice &&
      prevProps.modelCNYPrice === nextProps.modelCNYPrice &&
      prevProps.modelRatio === nextProps.modelRatio &&
      prevProps.cacheRatio === nextProps.cacheRatio &&
      prevProps.createCacheRatio === nextProps.createCacheRatio &&
      prevProps.completionRatio === nextProps.completionRatio &&
      prevProps.imageRatio === nextProps.imageRatio &&
      prevProps.audioRatio === nextProps.audioRatio &&
      prevProps.audioCompletionRatio === nextProps.audioCompletionRatio &&
      prevProps.billingMode === nextProps.billingMode &&
      prevProps.billingExpr === nextProps.billingExpr &&
      prevProps.candidateModelNames === nextProps.candidateModelNames &&
      prevProps.candidateModelsLoading === nextProps.candidateModelsLoading &&
      prevProps.filterMode === nextProps.filterMode &&
      prevProps.onChange === nextProps.onChange &&
      prevProps.onSave === nextProps.onSave &&
      prevProps.isSaving === nextProps.isSaving
    )
  }
)
