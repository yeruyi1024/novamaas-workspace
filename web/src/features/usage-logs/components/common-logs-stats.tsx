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
import { useQuery } from '@tanstack/react-query'
import { getRouteApi } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'

import { Skeleton } from '@/components/ui/skeleton'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import {
  ADMIN_PERMISSION_ACTIONS,
  ADMIN_PERMISSION_RESOURCES,
  hasPermission,
} from '@/lib/admin-permissions'
import { formatLogQuota } from '@/lib/format'
import { cn } from '@/lib/utils'
import { useAuthStore } from '@/stores/auth-store'

import { getLogStats, getUserLogStats } from '../api'
import { DEFAULT_LOG_STATS } from '../constants'
import { buildApiParams } from '../lib/utils'
import { useLogsViewScope, useUsageLogsContext } from './usage-logs-provider'

const route = getRouteApi('/_authenticated/usage-logs/$section')

function formatProfitRate(profit: number, base: number): string {
  if (!Number.isFinite(profit) || !Number.isFinite(base) || base === 0) {
    return '—'
  }
  return `${((profit / base) * 100).toFixed(2)}%`
}

function StatBadge(props: {
  label: string
  value: string | number
  accent: string
}) {
  return (
    <span className='border-border/60 bg-muted/25 inline-flex h-7 items-center gap-2 rounded-md border px-2.5 text-xs shadow-xs'>
      <span className={cn('h-3.5 w-0.5 rounded-full', props.accent)} />
      <span className='text-muted-foreground'>{props.label}</span>
      <span className='text-foreground/85 font-mono font-semibold tabular-nums'>
        {props.value}
      </span>
    </span>
  )
}

export function CommonLogsStats() {
  const { t } = useTranslation()
  const { isAdminView: isAdmin } = useLogsViewScope()
  const searchParams = route.useSearch()
  const { sensitiveVisible } = useUsageLogsContext()
  const user = useAuthStore((state) => state.auth.user)
  const canViewFinancialAccounting = hasPermission(
    user,
    ADMIN_PERMISSION_RESOURCES.FINANCIAL_ACCOUNTING,
    ADMIN_PERMISSION_ACTIONS.VIEW
  )

  const {
    data: stats,
    isLoading,
    isError,
  } = useQuery({
    queryKey: ['usage-logs-stats', isAdmin, searchParams, user?.id],
    queryFn: async () => {
      const params = buildApiParams({
        page: 1,
        pageSize: 1,
        searchParams,
        columnFilters: [],
        isAdmin,
      })

      const result = isAdmin
        ? await getLogStats(params)
        : await getUserLogStats(params)

      if (
        searchParams.source === 'agent' &&
        (!result.success || !result.data)
      ) {
        throw new Error(result.message)
      }
      return result.success
        ? result.data || DEFAULT_LOG_STATS
        : DEFAULT_LOG_STATS
    },
    placeholderData: (previousData) =>
      searchParams.source === 'agent' ? undefined : previousData,
  })

  if (isLoading) {
    return (
      <div className='flex items-center gap-2'>
        <Skeleton className='h-7 w-[150px] rounded-md' />
        <Skeleton className='h-7 w-[100px] rounded-md' />
        <Skeleton className='h-7 w-[120px] rounded-md' />
      </div>
    )
  }

  if (searchParams.source === 'agent') {
    if (isError) return <span role='alert'>{t('Data unavailable')}</span>
    return (
      <div className='flex flex-wrap gap-2'>
        <StatBadge
          label={t('Agent cost')}
          value={sensitiveVisible ? formatLogQuota(stats?.quota || 0) : '••••'}
          accent='bg-sky-500/70'
        />
        <StatBadge
          label={t('Requests')}
          value={stats?.requests ?? 0}
          accent='bg-slate-400/70'
        />
      </div>
    )
  }
  const profitDisplay = sensitiveVisible
    ? formatLogQuota(stats?.profit_quota || 0)
    : '••••'
  const revenueProfitRate = formatProfitRate(
    stats?.profit_quota || 0,
    stats?.revenue_quota || 0
  )
  const costProfitRate = formatProfitRate(
    stats?.profit_quota || 0,
    stats?.cost_quota || 0
  )

  const profitBadge = (
    <StatBadge
      label={t('Profit amount')}
      value={profitDisplay}
      accent='bg-emerald-500/70'
    />
  )

  return (
    <div className='flex flex-wrap items-center gap-2'>
      <StatBadge
        label={t('Usage')}
        value={sensitiveVisible ? formatLogQuota(stats?.quota || 0) : '••••'}
        accent='bg-sky-500/70'
      />
      <StatBadge
        label={t('RPM')}
        value={stats?.rpm || 0}
        accent='bg-rose-500/65'
      />
      <StatBadge
        label={t('TPM')}
        value={stats?.tpm || 0}
        accent='bg-slate-400/70'
      />
      {canViewFinancialAccounting ? (
        <>
          <StatBadge
            label={t('Turnover')}
            value={
              sensitiveVisible
                ? formatLogQuota(stats?.revenue_quota || 0)
                : '••••'
            }
            accent='bg-violet-500/70'
          />
          <StatBadge
            label={t('Cost amount')}
            value={
              sensitiveVisible ? formatLogQuota(stats?.cost_quota || 0) : '••••'
            }
            accent='bg-amber-500/70'
          />
          {sensitiveVisible ? (
            <Tooltip>
              <TooltipTrigger
                render={
                  <button
                    type='button'
                    className='focus-visible:outline-ring cursor-help rounded-md focus-visible:outline-2 focus-visible:outline-offset-2'
                    aria-label={`${t('Profit amount')}: ${profitDisplay}. ${t('Revenue profit margin')}: ${revenueProfitRate}. ${t('Cost profit margin')}: ${costProfitRate}`}
                  />
                }
              >
                {profitBadge}
              </TooltipTrigger>
              <TooltipContent
                side='bottom'
                className='grid grid-cols-2 gap-x-4 gap-y-1 tabular-nums'
              >
                <span>{t('Revenue profit margin')}</span>
                <span className='text-right font-semibold'>
                  {revenueProfitRate}
                </span>
                <span>{t('Cost profit margin')}</span>
                <span className='text-right font-semibold'>
                  {costProfitRate}
                </span>
              </TooltipContent>
            </Tooltip>
          ) : (
            profitBadge
          )}
        </>
      ) : null}
    </div>
  )
}
