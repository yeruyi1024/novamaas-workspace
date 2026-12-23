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
import { useQuery } from '@tanstack/react-query'
import { ChevronDown, KeyRound, Settings2, WalletCards } from 'lucide-react'
import { useEffect, useMemo, useState } from 'react'
import { useForm, type SubmitErrorHandler } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { DateTimePicker } from '@/components/datetime-picker'
import {
  SideDrawerSection,
  SideDrawerSectionHeader,
  sideDrawerContentClassName,
  sideDrawerFooterClassName,
  sideDrawerFormClassName,
  sideDrawerHeaderClassName,
  sideDrawerSwitchItemClassName,
} from '@/components/drawer-layout'
import { MultiSelect } from '@/components/multi-select'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import {
  Form,
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import {
  Sheet,
  SheetClose,
  SheetContent,
  SheetDescription,
  SheetFooter,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'
import { useStatus } from '@/hooks/use-status'
import { getUserModels, getUserGroups } from '@/lib/api'
import { getCurrencyDisplay, getCurrencyLabel } from '@/lib/currency'
import { getEditableQuotaStep, quotaUnitsToEditableAmount } from '@/lib/format'
import { cn } from '@/lib/utils'

import {
  createApiKey,
  saveAgentSettings,
  updateApiKey,
  getApiKey,
  getTokenAutoGroups,
} from '../api'
import {
  API_KEY_STATUS,
  API_KEY_STATUSES,
  ERROR_MESSAGES,
  SUCCESS_MESSAGES,
} from '../constants'
import {
  getApiKeyFormSchema,
  type ApiKeyFormValues,
  getApiKeyFormDefaultValues,
  transformFormDataToPayload,
  transformApiKeyToFormDefaults,
} from '../lib'
import { type AgentSettings, type ApiKey, isAgentKey } from '../types'
import {
  ApiKeyGroupCombobox,
  type ApiKeyGroupOption,
} from './api-key-group-combobox'
import { AgentBadge } from './api-keys-cells'
import { useApiKeys } from './api-keys-provider'
import { AutoGroupOrderEditor } from './auto-group-order-editor'

type ApiKeyMutateDrawerProps = {
  open: boolean
  onOpenChange: (open: boolean) => void
  currentRow?: ApiKey
}

export function ApiKeysMutateDrawer(props: ApiKeyMutateDrawerProps) {
  const { triggerRefresh } = useApiKeys()
  return <KeyEditor {...props} triggerRefresh={triggerRefresh} />
}

type KeyEditorProps =
  | (ApiKeyMutateDrawerProps & { triggerRefresh: () => void; settings?: never })
  | {
      settings: AgentSettings
      onDirty?: (dirty: boolean) => void
      onSaved: (data: AgentSettings) => void
    }

export function KeyEditor(props: KeyEditorProps) {
  const { t } = useTranslation()
  const { settings } = props
  const open = settings ? true : props.open
  const currentRow = settings ? undefined : props.currentRow
  const isUpdate = !!currentRow || !!settings
  const currentRowId = currentRow?.id
  const [agentStatus, setAgentStatus] = useState(
    settings?.status ?? API_KEY_STATUS.DISABLED
  )
  const { status, loading: statusLoading } = useStatus()
  const [isSubmitting, setIsSubmitting] = useState(false)
  const [advancedOpen, setAdvancedOpen] = useState(false)
  const [initializedTarget, setInitializedTarget] = useState<string | null>(
    null
  )
  const defaultUseAutoGroup = status?.default_use_auto_group === true

  // Fetch models
  const { data: modelsData, isPending: modelsLoading } = useQuery({
    queryKey: ['user-models'],
    queryFn: getUserModels,
    enabled: open,
    staleTime: 0,
  })

  // Fetch groups
  const {
    data: groupsData,
    isFetched: groupsFetched,
    isFetching: groupsFetching,
  } = useQuery({
    queryKey: ['user-groups'],
    queryFn: getUserGroups,
    enabled: open,
    staleTime: 0,
  })

  const {
    data: apiKeyData,
    isFetched: apiKeyFetched,
    isFetching: apiKeyFetching,
  } = useQuery({
    queryKey: ['api-key', currentRowId],
    queryFn: () => getApiKey(currentRowId ?? 0),
    enabled: open && isUpdate && currentRowId !== undefined,
    staleTime: 0,
  })

  const {
    data: autoGroupsData,
    isFetched: autoGroupsFetched,
    isFetching: autoGroupsFetching,
  } = useQuery({
    queryKey: ['token-auto-groups'],
    queryFn: getTokenAutoGroups,
    enabled: open,
    staleTime: 0,
  })

  const models = modelsData?.data || []
  const groups = useMemo<ApiKeyGroupOption[]>(
    () =>
      Object.entries(groupsData?.data || {}).map(([key, info]) => ({
        value: key,
        label: key,
        desc: info.desc || key,
        ratio: info.ratio,
      })),
    [groupsData]
  )
  const backendHasAuto = groups.some((g) => g.value === 'auto')
  const availableAutoGroupNames = useMemo(
    () => groups.filter((group) => group.value !== 'auto').map((g) => g.value),
    [groups]
  )
  const globalAutoGroups = useMemo(() => {
    const available = new Set(availableAutoGroupNames)
    return (autoGroupsData?.data?.groups || []).filter((group) =>
      available.has(group)
    )
  }, [autoGroupsData, availableAutoGroupNames])
  const globalAutoGroupOptions = useMemo(() => {
    const groupsByValue = new Map(groups.map((group) => [group.value, group]))
    return globalAutoGroups.flatMap((group) => {
      const option = groupsByValue.get(group)
      return option ? [option] : []
    })
  }, [globalAutoGroups, groups])
  const agent =
    !!settings || isAgentKey(currentRow) || isAgentKey(apiKeyData?.data)
  const maxAutoGroups =
    Number.isInteger(autoGroupsData?.data?.max_count) &&
    Number(autoGroupsData?.data?.max_count) > 0
      ? Number(autoGroupsData?.data?.max_count)
      : 5
  const schema = useMemo(
    () =>
      getApiKeyFormSchema(t, maxAutoGroups, settings?.name ?? currentRow?.name),
    [t, maxAutoGroups, settings?.name, currentRow?.name]
  )

  const form = useForm<ApiKeyFormValues>({
    resolver: zodResolver(schema),
    defaultValues: getApiKeyFormDefaultValues(defaultUseAutoGroup),
  })

  const onDirty = settings ? props.onDirty : undefined
  const dirty =
    form.formState.isDirty || (!!settings && agentStatus !== settings.status)
  useEffect(() => {
    onDirty?.(dirty)
  }, [dirty, onDirty])

  // Load existing data when updating
  useEffect(() => {
    if (!open) {
      setInitializedTarget(null)
      return
    }
    if (
      !groupsFetched ||
      groupsFetching ||
      !autoGroupsFetched ||
      autoGroupsFetching
    ) {
      return
    }
    if (currentRow && (!apiKeyFetched || apiKeyFetching)) return
    if (!isUpdate && statusLoading) return

    const target = currentRow ? `update:${currentRow.id}` : 'create'
    if (initializedTarget === target) return
    if (settings) {
      form.reset(
        transformApiKeyToFormDefaults(
          settings,
          availableAutoGroupNames,
          maxAutoGroups,
          quotaUnitsToEditableAmount
        )
      )
      setInitializedTarget(target)
    } else if (isUpdate && currentRow) {
      if (apiKeyData?.success && apiKeyData.data) {
        form.reset(
          transformApiKeyToFormDefaults(
            apiKeyData.data,
            availableAutoGroupNames,
            maxAutoGroups
          )
        )
        setInitializedTarget(target)
      }
    } else {
      form.reset(
        getApiKeyFormDefaultValues(defaultUseAutoGroup && backendHasAuto)
      )
      setInitializedTarget(target)
    }
  }, [
    open,
    settings,
    isUpdate,
    currentRow,
    form,
    defaultUseAutoGroup,
    statusLoading,
    backendHasAuto,
    groupsFetched,
    groupsFetching,
    autoGroupsFetched,
    autoGroupsFetching,
    apiKeyData,
    apiKeyFetched,
    apiKeyFetching,
    availableAutoGroupNames,
    maxAutoGroups,
    initializedTarget,
  ])

  const formTarget = currentRow ? `update:${currentRow.id}` : 'create'
  const isFormInitialized = initializedTarget === formTarget
  const selectedGroup = form.watch('group')

  // Correct group after groups load: if the form value is not in available groups, fall back
  useEffect(() => {
    if (settings || groups.length === 0) return
    const currentGroup = selectedGroup
    if (currentGroup && !groups.some((g) => g.value === currentGroup)) {
      const fallback =
        groups.find((g) => g.value === 'default')?.value ??
        groups[0]?.value ??
        ''
      form.setValue('group', fallback)
      if (currentGroup === 'auto') {
        form.setValue('auto_groups', [])
        form.setValue('auto_groups_mode', 'inherit')
        form.setValue('cross_group_retry', false)
      }
    }
  }, [groups, form, selectedGroup, settings])

  const onSubmit = async (data: ApiKeyFormValues) => {
    if (
      settings?.status === API_KEY_STATUS.ENABLED &&
      agentStatus === API_KEY_STATUS.DISABLED &&
      !window.confirm(
        t(
          'Pause model calls on all NovaPath devices? They will stay signed in.'
        )
      )
    ) {
      return
    }
    setIsSubmitting(true)
    try {
      const basePayload = transformFormDataToPayload(data)

      if (props.settings) {
        const changeQuota =
          !data.unlimited_quota &&
          (props.settings.unlimited_quota ||
            form.getFieldState('remain_quota_dollars').isDirty)
        const saved = await saveAgentSettings(
          basePayload,
          agentStatus,
          changeQuota
        )
        props.onSaved(saved)
        form.reset(
          transformApiKeyToFormDefaults(
            saved,
            availableAutoGroupNames,
            maxAutoGroups,
            quotaUnitsToEditableAmount
          )
        )
        toast.success(t(SUCCESS_MESSAGES.AGENT_SETTINGS_SAVED))
        return
      }
      if (isUpdate && currentRow) {
        const result = await updateApiKey({
          ...basePayload,
          name: agent ? currentRow.name : basePayload.name,
          id: currentRow.id,
        })
        if (result.success) {
          toast.success(t(SUCCESS_MESSAGES.API_KEY_UPDATED))
          props.onOpenChange(false)
          props.triggerRefresh()
        } else {
          toast.error(result.message || t(ERROR_MESSAGES.UPDATE_FAILED))
        }
      } else {
        // Create mode - handle batch creation
        const count = data.tokenCount || 1
        let successCount = 0

        for (let i = 0; i < count; i++) {
          const result = await createApiKey({
            ...basePayload,
            name:
              i === 0 && data.name
                ? data.name
                : `${data.name || 'default'}-${Math.random().toString(36).slice(2, 8)}`,
          })
          if (result.success) {
            successCount++
          } else {
            toast.error(result.message || t(ERROR_MESSAGES.CREATE_FAILED))
            break
          }
        }

        if (successCount > 0) {
          toast.success(
            t('Successfully created {{count}} API Key(s)', {
              count: successCount,
            })
          )
          props.onOpenChange(false)
          props.triggerRefresh()
        }
      }
    } catch (error) {
      toast.error(
        settings && error instanceof Error && error.message
          ? error.message
          : t(ERROR_MESSAGES.UNEXPECTED)
      )
    } finally {
      setIsSubmitting(false)
    }
  }

  const onInvalid: SubmitErrorHandler<ApiKeyFormValues> = () => {
    toast.error(t('Please fix the highlighted fields before saving'))
  }

  const handleSetExpiry = (months: number, days: number, hours: number) => {
    if (months === 0 && days === 0 && hours === 0) {
      form.setValue('expired_time', undefined)
      return
    }

    const now = new Date()
    now.setMonth(now.getMonth() + months)
    now.setDate(now.getDate() + days)
    now.setHours(now.getHours() + hours)

    form.setValue('expired_time', now)
  }

  const { meta: currencyMeta } = getCurrencyDisplay()
  const currencyLabel = getCurrencyLabel()
  const tokensOnly = currencyMeta.kind === 'tokens'
  const regularQuotaStep = tokensOnly ? 1 : 0.01
  const quotaStep = settings ? getEditableQuotaStep() : regularQuotaStep
  const quotaLabel = t('Quota ({{currency}})', { currency: currencyLabel })
  const quotaPlaceholder = tokensOnly
    ? t('Enter quota in tokens')
    : t('Enter quota in {{currency}}', { currency: currencyLabel })
  const autoGroupsMode = form.watch('auto_groups_mode')
  const unlimitedQuota = form.watch('unlimited_quota')

  const basic = (
    <SideDrawerSection
      className={settings ? 'min-w-0 gap-5 border-0 pb-0' : undefined}
    >
      <SideDrawerSectionHeader
        title={
          settings ? (
            <span className='flex flex-wrap items-center gap-2'>
              {t('Basic Information')}
              <Badge
                variant='secondary'
                className='font-mono font-normal tracking-normal'
              >
                {settings.name}
              </Badge>
            </span>
          ) : (
            t('Basic Information')
          )
        }
        description={settings ? undefined : t('Set API key basic information')}
        className={settings ? 'items-center' : undefined}
        icon={<KeyRound className='size-4' />}
        iconTone='info'
      />
      {settings && (
        <div className='flex min-h-12 items-center justify-between gap-3 text-sm font-medium'>
          <span>
            {t('Agent access')}
            <span
              className={cn(
                'ms-2 inline-flex items-center gap-1.5 text-xs font-normal',
                agentStatus === API_KEY_STATUS.ENABLED
                  ? 'text-emerald-700 dark:text-emerald-400'
                  : 'text-muted-foreground'
              )}
            >
              <span className='size-1.5 rounded-full bg-current' />
              {t(API_KEY_STATUSES[agentStatus]?.label ?? 'Disabled')}
            </span>
          </span>
          <Switch
            aria-label={t('Agent access')}
            checked={agentStatus === API_KEY_STATUS.ENABLED}
            onCheckedChange={(checked) =>
              setAgentStatus(
                checked ? API_KEY_STATUS.ENABLED : API_KEY_STATUS.DISABLED
              )
            }
          />
        </div>
      )}
      {!settings && (
        <FormField
          control={form.control}
          name='name'
          render={({ field }) => (
            <FormItem>
              <FormLabel>{t('Name')}</FormLabel>
              <FormControl>
                <Input
                  {...field}
                  readOnly={agent}
                  placeholder={t('Enter a name')}
                />
              </FormControl>
              <FormMessage />
            </FormItem>
          )}
        />
      )}
      <FormField
        control={form.control}
        name='group'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Group')}</FormLabel>
            <FormControl>
              <ApiKeyGroupCombobox
                options={
                  settings
                    ? [{ value: '', label: t('Use account group') }, ...groups]
                    : groups
                }
                value={field.value}
                onValueChange={(group) => {
                  field.onChange(group)
                  if (group === 'auto') {
                    form.setValue('cross_group_retry', true, {
                      shouldDirty: true,
                    })
                    return
                  }
                  form.setValue('cross_group_retry', false, {
                    shouldDirty: true,
                  })
                }}
                placeholder={t('Select a group')}
              />
            </FormControl>
            <FormMessage />
          </FormItem>
        )}
      />

      {selectedGroup === 'auto' && (
        <FormField
          control={form.control}
          name='auto_groups'
          render={({ field }) => (
            <FormItem>
              <FormLabel>{t('Auto group order')}</FormLabel>
              <FormDescription>
                {t('Choose and order the groups this API key will try.')}
              </FormDescription>
              <FormControl>
                <AutoGroupOrderEditor
                  value={field.value}
                  mode={autoGroupsMode}
                  options={groups}
                  globalOptions={globalAutoGroupOptions}
                  maxCount={maxAutoGroups}
                  onChange={(value) => {
                    form.setValue('auto_groups_mode', value.mode, {
                      shouldDirty: true,
                      shouldValidate: false,
                    })
                    form.setValue(
                      'auto_groups',
                      value.groups.slice(0, maxAutoGroups),
                      {
                        shouldDirty: true,
                        shouldValidate: true,
                      }
                    )
                  }}
                />
              </FormControl>
              <FormMessage />
            </FormItem>
          )}
        />
      )}

      {selectedGroup === 'auto' && (
        <FormField
          control={form.control}
          name='cross_group_retry'
          render={({ field }) => (
            <FormItem className={sideDrawerSwitchItemClassName()}>
              <div className='flex flex-col gap-0.5'>
                <FormLabel className='text-sm'>
                  {t('Cross-group retry')}
                </FormLabel>
                <FormDescription className='line-clamp-2 text-xs sm:line-clamp-none'>
                  {t(
                    'When enabled, if channels in the current group fail, it will try channels in the next group in order.'
                  )}
                </FormDescription>
              </div>
              <FormControl>
                <Switch
                  checked={!!field.value}
                  onCheckedChange={field.onChange}
                />
              </FormControl>
            </FormItem>
          )}
        />
      )}

      <FormField
        control={form.control}
        name='expired_time'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Expiration Time')}</FormLabel>
            <div
              className={cn(
                'grid min-w-0 gap-2',
                !settings && 'sm:grid-cols-[minmax(0,1fr)_auto] sm:items-center'
              )}
            >
              <FormControl>
                <DateTimePicker
                  value={field.value}
                  onChange={field.onChange}
                  placeholder={t('Never expires')}
                  className='min-w-0 [&_input[type=time]]:w-24 sm:[&_input[type=time]]:w-32'
                />
              </FormControl>
              <div
                className={
                  settings
                    ? 'grid grid-cols-2 gap-2 sm:grid-cols-4'
                    : 'grid grid-cols-4 gap-2 sm:flex'
                }
              >
                <Button
                  type='button'
                  variant='outline'
                  size='sm'
                  className='px-2 text-xs sm:px-3 sm:text-sm'
                  onClick={() => handleSetExpiry(0, 0, 0)}
                >
                  {t('Never')}
                </Button>
                <Button
                  type='button'
                  variant='outline'
                  size='sm'
                  className='px-2 text-xs sm:px-3 sm:text-sm'
                  onClick={() => handleSetExpiry(1, 0, 0)}
                >
                  {t('1 Month')}
                </Button>
                <Button
                  type='button'
                  variant='outline'
                  size='sm'
                  className='px-2 text-xs sm:px-3 sm:text-sm'
                  onClick={() => handleSetExpiry(0, 1, 0)}
                >
                  {t('1 Day')}
                </Button>
                <Button
                  type='button'
                  variant='outline'
                  size='sm'
                  className='px-2 text-xs sm:px-3 sm:text-sm'
                  onClick={() => handleSetExpiry(0, 0, 1)}
                >
                  {t('1 Hour')}
                </Button>
              </div>
            </div>
            <FormMessage />
          </FormItem>
        )}
      />

      {!isUpdate && (
        <FormField
          control={form.control}
          name='tokenCount'
          render={({ field }) => (
            <FormItem>
              <FormLabel>{t('Quantity')}</FormLabel>
              <FormControl>
                <Input
                  {...field}
                  type='number'
                  min='1'
                  placeholder={t('Number of keys to create')}
                  onChange={(e) =>
                    field.onChange(Number.parseInt(e.target.value, 10) || 1)
                  }
                />
              </FormControl>
              <FormDescription>
                {t(
                  'Create multiple API keys at once (random suffix will be added to names)'
                )}
              </FormDescription>
              <FormMessage />
            </FormItem>
          )}
        />
      )}
    </SideDrawerSection>
  )
  const quota = (
    <SideDrawerSection>
      <SideDrawerSectionHeader
        title={t('Quota Settings')}
        description={settings ? undefined : t('Set quota amount and limits')}
        className={settings ? 'items-center' : undefined}
        icon={<WalletCards className='size-4' />}
        iconTone='success'
      />
      {!unlimitedQuota && (
        <FormField
          control={form.control}
          name='remain_quota_dollars'
          render={({ field }) => (
            <FormItem>
              <FormLabel>{quotaLabel}</FormLabel>
              <FormControl>
                <Input
                  {...field}
                  type='number'
                  step={quotaStep}
                  placeholder={quotaPlaceholder}
                  onChange={(e) =>
                    field.onChange(Number.parseFloat(e.target.value) || 0)
                  }
                />
              </FormControl>
              <FormDescription>
                {tokensOnly
                  ? t('Enter the quota amount in tokens')
                  : t('Enter the quota amount in {{currency}}', {
                      currency: currencyLabel,
                    })}
              </FormDescription>
              <FormMessage />
            </FormItem>
          )}
        />
      )}

      <FormField
        control={form.control}
        name='unlimited_quota'
        render={({ field }) => (
          <FormItem
            className={sideDrawerSwitchItemClassName(
              settings ? 'min-h-12 border-0 py-0' : undefined
            )}
          >
            <div className='flex flex-col gap-0.5'>
              <FormLabel className='text-sm'>{t('Unlimited Quota')}</FormLabel>
              <FormDescription className='text-xs'>
                {settings
                  ? t(
                      'No separate Agent limit. Wallet and subscription limits still apply.'
                    )
                  : t('Enable unlimited quota for this API key')}
              </FormDescription>
            </div>
            <FormControl>
              <Switch checked={field.value} onCheckedChange={field.onChange} />
            </FormControl>
          </FormItem>
        )}
      />
    </SideDrawerSection>
  )
  const restrictions = (
    <div className={cn('flex min-w-0 flex-col gap-4', !settings && 'pt-2')}>
      <FormField
        control={form.control}
        name='model_limits'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Model Limits')}</FormLabel>
            <FormControl>
              <MultiSelect
                options={models.map((m) => ({
                  label: m,
                  value: m,
                }))}
                selected={field.value}
                onChange={field.onChange}
                placeholder={t('Select models (empty for allow all)')}
              />
            </FormControl>
            <FormDescription>
              {t('Limit which models can be used with this key')}
            </FormDescription>
            <FormMessage />
          </FormItem>
        )}
      />

      <FormField
        control={form.control}
        name='allow_ips'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('IP Whitelist (supports CIDR)')}</FormLabel>
            <FormControl>
              <Textarea
                {...field}
                className='min-h-20 resize-none'
                placeholder={t('One IP per line (empty for no restriction)')}
                rows={3}
              />
            </FormControl>
            <FormDescription>
              {t(
                'Do not over-trust this feature. IP may be spoofed. Please use with nginx, CDN and other gateways.'
              )}
            </FormDescription>
            <FormMessage />
          </FormItem>
        )}
      />
    </div>
  )
  const editor = (
    <Form {...form}>
      <form
        id='api-key-form'
        onSubmit={form.handleSubmit(onSubmit, onInvalid)}
        aria-busy={!isFormInitialized}
        inert={!isFormInitialized || isSubmitting ? true : undefined}
        className={
          settings
            ? 'grid min-w-0 grid-cols-1 gap-6 p-4 sm:p-6 @3xl:grid-cols-2 @3xl:gap-7'
            : sideDrawerFormClassName('gap-5')
        }
      >
        {basic}
        {settings ? (
          <div className='min-w-0 space-y-6 border-t pt-6 @3xl:border-s @3xl:border-t-0 @3xl:ps-7 @3xl:pt-0'>
            {quota}
            <SideDrawerSection>
              <SideDrawerSectionHeader
                className='items-center'
                title={t('Access control')}
                icon={<Settings2 className='size-4' />}
              />
              {restrictions}
            </SideDrawerSection>
          </div>
        ) : (
          <>
            {quota}
            <Collapsible open={advancedOpen} onOpenChange={setAdvancedOpen}>
              <SideDrawerSection>
                <CollapsibleTrigger
                  render={
                    <button
                      type='button'
                      className='hover:bg-muted/40 flex w-full items-center gap-3 rounded-md py-1.5 text-left transition-colors'
                    />
                  }
                >
                  <SideDrawerSectionHeader
                    className='flex-1'
                    title={t('Advanced Settings')}
                    description={t('Set API key access restrictions')}
                    icon={<Settings2 className='size-4' />}
                  />
                  <ChevronDown
                    className={cn(
                      'text-muted-foreground size-4 shrink-0 transition-transform',
                      advancedOpen && 'rotate-180'
                    )}
                  />
                </CollapsibleTrigger>
                <CollapsibleContent>{restrictions}</CollapsibleContent>
              </SideDrawerSection>
            </Collapsible>
          </>
        )}
      </form>
    </Form>
  )
  if (props.settings) {
    if (modelsLoading || groupsFetching || autoGroupsFetching) {
      return <p role='status'>{t('Loading...')}</p>
    }
    if (
      !groupsData?.success ||
      !autoGroupsData?.success ||
      !modelsData?.success
    ) {
      return (
        <p role='alert'>
          {t('Failed to load Agent settings')}{' '}
          <Button variant='outline' onClick={() => window.location.reload()}>
            {t('Retry')}
          </Button>
        </p>
      )
    }
    return (
      <div className='bg-card @container'>
        {editor}
        <div className='bg-card sticky bottom-0 z-10 flex justify-end border-t px-4 py-3 sm:px-6'>
          <Button
            className='w-full sm:w-auto'
            type='submit'
            form='api-key-form'
            disabled={!isFormInitialized || isSubmitting}
          >
            {isSubmitting ? t('Saving...') : t('Save changes')}
          </Button>
        </div>
      </div>
    )
  }
  return (
    <Sheet
      open={open}
      onOpenChange={(v) => {
        props.onOpenChange(v)
        if (!v) {
          form.reset()
        }
      }}
    >
      <SheetContent
        className={sideDrawerContentClassName('max-w-none sm:!max-w-[620px]')}
      >
        <SheetHeader className={sideDrawerHeaderClassName()}>
          <SheetTitle className='flex items-center gap-2'>
            {isUpdate ? t('Update API Key') : t('Create API Key')}
            {agent && <AgentBadge />}
          </SheetTitle>
          <SheetDescription>
            {isUpdate
              ? t('Update the API key by providing necessary info.')
              : t('Add a new API key by providing necessary info.')}
          </SheetDescription>
        </SheetHeader>
        {editor}
        <SheetFooter className={sideDrawerFooterClassName()}>
          <SheetClose
            render={<Button variant='outline' className='w-full sm:w-auto' />}
          >
            {t('Close')}
          </SheetClose>
          <Button
            type='button'
            onClick={form.handleSubmit(onSubmit, onInvalid)}
            disabled={!isFormInitialized || isSubmitting}
            className='w-full sm:w-auto'
          >
            {isSubmitting ? t('Saving...') : t('Save changes')}
          </Button>
        </SheetFooter>
      </SheetContent>
    </Sheet>
  )
}
