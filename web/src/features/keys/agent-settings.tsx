import { useQuery } from '@tanstack/react-query'
import {
  ChevronDown,
  Settings2,
  SlidersHorizontal,
  Pencil,
  Monitor,
} from 'lucide-react'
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
import { type ReactNode, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { SectionPageLayout } from '@/components/layout'
import { Button } from '@/components/ui/button'
import {
  Popover,
  PopoverContent,
  PopoverTitle,
  PopoverTrigger,
} from '@/components/ui/popover'
import {
  Sheet,
  SheetContent,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet'
import { useIsSidebarModuleVisible } from '@/hooks/use-sidebar-config'
import { cn } from '@/lib/utils'
import { useAuthStore } from '@/stores/auth-store'

import {
  type Usage,
  type Overview,
  type Period,
  readAgent,
  money,
} from './agent-console'
import { ensureAgentSettings } from './api'
import { AgentSummary } from './components/agent-summary'
import {
  DailyChart,
  ModelRanking,
  panel,
  heading,
  link,
} from './components/agent-usage'
import { KeyEditor } from './components/api-keys-mutate-drawer'
import { API_KEY_STATUSES } from './constants'
import type { AgentSettings } from './types'

function Retry({ retry }: { retry: () => void }) {
  const { t } = useTranslation()
  return (
    <div role='alert' className='flex flex-wrap items-center gap-3 p-4 text-sm'>
      {t('Data unavailable')}
      <Button variant='outline' size='sm' onClick={retry}>
        {t('Retry')}
      </Button>
    </div>
  )
}

function Reveal({
  title,
  caption,
  children,
}: {
  title: string
  caption: ReactNode
  children: ReactNode
}) {
  return (
    <Popover>
      <PopoverTrigger aria-label={title} className={cn(link, 'text-start')}>
        {caption}
        <ChevronDown className='size-3.5' />
      </PopoverTrigger>
      <PopoverContent className='max-h-64 overflow-y-auto p-4 break-words'>
        <PopoverTitle>{title}</PopoverTitle>
        {children}
      </PopoverContent>
    </Popover>
  )
}

function Configuration({
  summary,
  edit,
}: {
  summary: Overview
  edit: () => void
}) {
  const { t } = useTranslation()
  const s = summary.settings
  const ips = [
    ...new Set(
      s?.allow_ips
        ?.split(/[\n,]+/)
        .map((v) => v.trim())
        .filter(Boolean) ?? []
    ),
  ]
  return (
    <section
      className={cn(
        panel,
        'flex flex-wrap items-center gap-x-5 gap-y-3 px-4 py-4 sm:px-5'
      )}
    >
      <h3 className={cn(heading, 'text-sm')}>
        <SlidersHorizontal className='size-4 text-sky-600 dark:text-sky-400' />
        {t('Agent configuration')}
      </h3>
      {!s ? (
        <div className='order-last w-full lg:order-none lg:w-auto lg:flex-1'>
          <h4 className='text-sm font-medium'>
            {t('Get started with NovaPath Agent')}
          </h4>
          <p className='text-muted-foreground mt-1 text-xs'>
            {t(
              'Agent and API keys share your wallet. Open settings to set a separate spending limit.'
            )}
          </p>
        </div>
      ) : (
        <dl className='[&_dt]:text-muted-foreground order-last grid w-full min-w-0 grid-cols-2 gap-x-3 gap-y-3 text-sm sm:grid-cols-5 lg:order-none lg:w-auto lg:flex-1 lg:border-s lg:ps-5 [&_dd]:mt-1 [&_dd]:font-medium [&_dd]:break-words [&_dt]:text-xs'>
          <div>
            <dt>{t('Group')}</dt>
            <dd>
              {s.group === 'auto' ? (
                <Reveal title={t('Group')} caption={t('Automatic')}>
                  <p>{s.auto_groups?.join(' → ') || t('Default')}</p>
                  <p>
                    {t('Cross-group retry')} ·{' '}
                    {t(s.cross_group_retry ? 'Enabled' : 'Disabled')}
                  </p>
                </Reveal>
              ) : (
                s.group || t('Follow account')
              )}
            </dd>
          </div>
          <div>
            <dt>{t('Agent limit remaining')}</dt>
            <dd className='tabular-nums'>
              {s.unlimited_quota ? t('Unlimited') : money(s.remain_quota)}
            </dd>
          </div>
          <div>
            <dt>{t('Available models')}</dt>
            <dd>
              {summary.models.length ? (
                <Reveal
                  title={t('Available models')}
                  caption={summary.models.length}
                >
                  <ul className='space-y-1'>
                    {summary.models.map((name) => (
                      <li key={name}>{name}</li>
                    ))}
                  </ul>
                  <p className='text-muted-foreground text-xs'>
                    {t('Availability also depends on the client version.')}
                  </p>
                </Reveal>
              ) : (
                '0'
              )}
            </dd>
          </div>
          <div>
            <dt>{t('Expires at')}</dt>
            <dd>
              {s.expired_time === -1
                ? t('Never expires')
                : new Date(s.expired_time * 1000).toLocaleString()}
            </dd>
          </div>
          <div>
            <dt>{t('IP Whitelist')}</dt>
            <dd>
              {ips.length ? (
                <Reveal title={t('IP Whitelist')} caption={ips.length}>
                  {ips.map((ip) => (
                    <p key={ip}>{ip}</p>
                  ))}
                </Reveal>
              ) : (
                t('Unlimited')
              )}
            </dd>
          </div>
        </dl>
      )}
      <Button variant='outline' className='ms-auto' size='sm' onClick={edit}>
        <Pencil />
        {t('Edit')}
      </Button>
    </section>
  )
}

export function AgentSettingsPage() {
  const userId = useAuthStore((s) => s.auth.user?.id)
  return <Console key={userId} userId={userId} />
}

function Console({ userId }: { userId: number | undefined }) {
  const { t } = useTranslation()
  const [editing, setEditing] = useState(false)
  const [dirty, setDirty] = useState(false)
  const trigger = useRef<HTMLElement | null>(null)
  const canWallet = useIsSidebarModuleVisible('/wallet')
  const canLogs = useIsSidebarModuleVisible('/usage-logs/common')
  const [period, setPeriod] = useState<Period>(() => {
    const raw = new URLSearchParams(window.location.search).get('range')
    return raw === 'month' || raw === '30d' ? raw : '7d'
  })
  const overview = useQuery({
    queryKey: ['agent-overview', userId],
    queryFn: () => readAgent<Overview>('overview'),
    retry: false,
    gcTime: 0,
  })
  const usage = useQuery({
    queryKey: ['agent-usage', userId, period],
    queryFn: () => readAgent<Usage>(`usage?range=${period}`),
    retry: false,
    gcTime: 0,
  })
  const settings = useQuery({
    queryKey: ['agent-settings', userId, editing],
    queryFn: ensureAgentSettings,
    enabled: editing,
    retry: false,
    refetchOnWindowFocus: false,
    gcTime: 0,
  })
  function edit() {
    trigger.current = document.activeElement as HTMLElement
    setDirty(false)
    setEditing(true)
  }
  function close() {
    setEditing(false)
    setDirty(false)
    void overview.refetch()
  }
  function status(s: AgentSettings) {
    if (s.status !== 1) return s.status
    if (s.expired_time !== -1 && s.expired_time <= Date.now() / 1000) return 3
    if (!s.unlimited_quota && s.remain_quota <= 0) return 4
    return 1
  }
  const current = overview.data?.settings
  const state = current ? status(current) : null
  const loading = (
    <p role='status' className='text-muted-foreground p-5 text-sm'>
      {t('Loading...')}
    </p>
  )
  const overviewFallback = overview.isPending ? (
    loading
  ) : (
    <Retry retry={() => void overview.refetch()} />
  )
  const usageFallback = usage.isPending ? (
    loading
  ) : (
    <Retry retry={() => void usage.refetch()} />
  )
  const settingsFallback = settings.isPending ? (
    loading
  ) : (
    <Retry retry={() => void settings.refetch()} />
  )
  const wallet = overview.data
  return (
    <SectionPageLayout>
      <SectionPageLayout.Title>
        <title>{`${t('My Agent')} · NovaPath`}</title>NovaPath Agent
      </SectionPageLayout.Title>
      <SectionPageLayout.Actions>
        {state && (
          <span
            className={`inline-flex items-center gap-1.5 rounded-full px-2.5 py-1 text-xs font-medium ${
              state === 1
                ? 'bg-emerald-500/10 text-emerald-700 dark:text-emerald-400'
                : 'bg-muted text-muted-foreground'
            }`}
          >
            <span className='size-1.5 rounded-full bg-current' />
            {t(API_KEY_STATUSES[state]?.label ?? 'Disabled')}
          </span>
        )}
        <Button size='sm' onClick={edit}>
          <Settings2 />
          {t('Usage settings')}
        </Button>
      </SectionPageLayout.Actions>
      <SectionPageLayout.Content>
        <div className='grid min-w-0 gap-3 pb-4 sm:gap-4 lg:grid-cols-[minmax(0,1.52fr)_minmax(21rem,1fr)]'>
          <div className='min-w-0 lg:col-span-2'>
            <AgentSummary
              wallet={wallet}
              usage={usage.data}
              canWallet={canWallet}
              canLogs={canLogs}
              period={period}
              onChange={(next) => {
                const url = new URL(window.location.href)
                url.searchParams.set('range', next)
                window.history.replaceState(window.history.state, '', url)
                setPeriod(next)
              }}
            />
          </div>
          {usage.data ? (
            <section className={cn(panel, 'p-4 sm:p-5')}>
              <DailyChart key={period} usage={usage.data} />
            </section>
          ) : (
            <section className={cn(panel, 'lg:col-span-2')}>
              {usageFallback}
            </section>
          )}
          <div className='min-w-0 lg:order-1 lg:col-span-2'>
            {wallet ? (
              <Configuration summary={wallet} edit={edit} />
            ) : (
              overviewFallback
            )}
          </div>
          {usage.data && (
            <section className={cn(panel, 'p-4 sm:p-5')}>
              <ModelRanking usage={usage.data} />
            </section>
          )}
          <section
            aria-labelledby='agent-devices-heading'
            className={cn(
              panel,
              'flex flex-wrap items-center gap-x-5 gap-y-2 px-4 py-4 sm:px-5 lg:order-2 lg:col-span-2'
            )}
          >
            <h3 id='agent-devices-heading' className={heading}>
              <Monitor className='size-4 text-sky-600 dark:text-sky-400' />
              {t('Login devices')}
            </h3>
            <p className='text-muted-foreground text-sm sm:border-s sm:ps-5'>
              {t('Device management is not available yet.')}
            </p>
          </section>
        </div>
        <Sheet
          open={editing}
          onOpenChange={(open) => {
            if (
              !open &&
              (!dirty || window.confirm(t('Discard unsaved changes?')))
            ) {
              close()
            }
          }}
        >
          <SheetContent
            className='w-full gap-0 sm:max-w-[34rem]'
            finalFocus={trigger}
          >
            <SheetHeader className='border-b'>
              <SheetTitle>{t('Usage settings')}</SheetTitle>
            </SheetHeader>
            <div className='min-h-0 flex-1 overflow-y-auto'>
              {settings.isSuccess ? (
                <KeyEditor
                  settings={settings.data}
                  onDirty={setDirty}
                  onSaved={close}
                />
              ) : (
                settingsFallback
              )}
            </div>
          </SheetContent>
        </Sheet>
      </SectionPageLayout.Content>
    </SectionPageLayout>
  )
}
