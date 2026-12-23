import { useQuery } from '@tanstack/react-query'
import {
  ArrowUpRight,
  Settings2,
  SlidersHorizontal,
  Wallet,
  Activity,
  Pencil,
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
import { useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { SectionPageLayout } from '@/components/layout'
import { Button } from '@/components/ui/button'
import {
  Sheet,
  SheetContent,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet'
import { useIsSidebarModuleVisible } from '@/hooks/use-sidebar-config'
import { useAuthStore } from '@/stores/auth-store'

import {
  type Usage,
  type Overview,
  type Period,
  readAgent,
  logLink,
  money,
} from './agent-console'
import { ensureAgentSettings } from './api'
import { AgentDevices } from './components/agent-devices'
import {
  DailyChart,
  ModelRanking,
  picker,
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

function Configuration({
  summary,
  edit,
}: {
  summary: Overview
  edit: () => void
}) {
  const { t } = useTranslation()
  const s = summary.settings
  const ips =
    s?.allow_ips
      ?.split(/[\n,]+/)
      .map((v) => v.trim())
      .filter(Boolean) ?? []
  return (
    <>
      <header className='flex items-center justify-between gap-2'>
        <h3 className={heading}>
          <SlidersHorizontal className='text-primary size-4' />
          {t('Agent configuration')}
        </h3>
        <Button variant='ghost' size='sm' onClick={edit}>
          <Pencil />
          {t('Edit')}
        </Button>
      </header>
      {!s ? (
        <div className='mt-6 space-y-2'>
          <h4 className='font-semibold'>
            {t('Get started with NovaPath Agent')}
          </h4>
          <p className='text-muted-foreground text-sm'>
            {t(
              'Agent and API keys share your wallet. Open settings to set a separate spending limit.'
            )}
          </p>
        </div>
      ) : (
        <dl className='[&_dt]:text-muted-foreground mt-3 divide-y text-sm [&_dd]:min-w-0 [&_dd]:text-end [&_dd]:break-words [&>div]:flex [&>div]:items-baseline [&>div]:justify-between [&>div]:gap-3 [&>div]:py-2.5'>
          <div>
            <dt>{t('Group')}</dt>
            <dd>
              {s.group === 'auto' ? (
                <details>
                  <summary className='cursor-pointer'>{t('Automatic')}</summary>
                  {s.auto_groups?.join(' → ') || t('Default')}
                  <br />
                  {t('Cross-group retry')} ·{' '}
                  {t(s.cross_group_retry ? 'Enabled' : 'Disabled')}
                </details>
              ) : (
                s.group || t('Follow account')
              )}
            </dd>
          </div>
          <div>
            <dt>{t('Agent limit remaining')}</dt>
            <dd className='font-medium tabular-nums'>
              {s.unlimited_quota ? t('Unlimited') : money(s.remain_quota)}
            </dd>
          </div>
          <div>
            <dt>{t('Available models')}</dt>
            <dd>
              {summary.models.length ? (
                <details>
                  <summary className={`cursor-pointer ${link}`}>
                    {summary.models.length} · {t('View')}
                  </summary>
                  <ul className='max-h-52 overflow-auto pt-1'>
                    {summary.models.map((name) => (
                      <li key={name}>{name}</li>
                    ))}
                  </ul>
                  <p className='text-muted-foreground text-xs'>
                    {t('Availability also depends on the client version.')}
                  </p>
                </details>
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
                <details>
                  <summary className='cursor-pointer'>
                    {ips.length} · {t('View')}
                  </summary>
                  {[...new Set(ips)].map((v) => (
                    <p key={v}>{v}</p>
                  ))}
                </details>
              ) : (
                t('Unlimited')
              )}
            </dd>
          </div>
        </dl>
      )}
    </>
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
  const total = usage.data?.total
  const missing = usage.data?.days.some((d) => !d.available)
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
  const subscriptionOnly = wallet?.preference === 'subscription_only'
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
        <div className='space-y-4 pb-4'>
          <section className={panel}>
            <header className='flex flex-wrap items-center justify-between gap-3 border-b px-5 py-3'>
              <h3 className={heading}>
                <Activity className='text-primary size-4' />
                {t('Account and usage')}
              </h3>
              <div className='flex items-center gap-3'>
                <select
                  className={picker}
                  value={period}
                  aria-label={t('Date range')}
                  onChange={(e) => {
                    const next = e.target.value as Period
                    const url = new URL(window.location.href)
                    url.searchParams.set('range', next)
                    window.history.replaceState(window.history.state, '', url)
                    setPeriod(next)
                  }}
                >
                  <option value='7d'>{t('Last 7 days')}</option>
                  <option value='30d'>{t('Last 30 days')}</option>
                  <option value='month'>{t('Current calendar month')}</option>
                </select>
                {canLogs && usage.data && (
                  <a href={logLink(usage.data)} className={link}>
                    {t('Usage details')}
                    <ArrowUpRight className='size-4' />
                  </a>
                )}
              </div>
            </header>
            <div className='grid min-w-0 grid-cols-1 lg:grid-cols-[1fr_1.15fr]'>
              <div className='from-primary/5 grid grid-cols-2 gap-4 rounded-bl-2xl bg-gradient-to-br to-transparent p-5 sm:p-6'>
                <div className='min-w-0 space-y-3'>
                  <h4 className='text-muted-foreground flex items-center gap-1.5 text-sm'>
                    <Wallet className='size-4' />
                    {t('Wallet balance')}
                  </h4>
                  {wallet ? (
                    <>
                      <div
                        className={`font-semibold tracking-tight break-words tabular-nums ${
                          subscriptionOnly ? 'text-lg' : 'text-xl xl:text-3xl'
                        }`}
                      >
                        {money(wallet.wallet)}
                      </div>
                      {canWallet && (
                        <a href='/wallet' className={link}>
                          {t('Go to wallet')}
                          <ArrowUpRight className='size-4' />
                        </a>
                      )}
                      {wallet.plans.length > 0 && (
                        <details open={subscriptionOnly} className='text-sm'>
                          <summary className='cursor-pointer font-medium'>
                            {t('Subscriptions')} ({wallet.plans.length})
                          </summary>
                          {wallet.plans.map((plan) => (
                            <p className='mt-2 break-words' key={plan.id}>
                              {plan.title} ·{' '}
                              {plan.unlimited
                                ? t('Unlimited')
                                : money(plan.remaining)}
                              <br />
                              {new Date(
                                plan.expires * 1000
                              ).toLocaleDateString()}
                            </p>
                          ))}
                        </details>
                      )}
                      {subscriptionOnly && !wallet.plans.length && (
                        <p className='text-muted-foreground text-sm'>
                          {t('No active subscription')}
                        </p>
                      )}
                    </>
                  ) : (
                    (overview.isPending && loading) || '—'
                  )}
                </div>
                <div className='min-w-0 space-y-3 border-s ps-4'>
                  <h4 className='text-muted-foreground text-sm'>
                    {t('Agent cost')}
                  </h4>
                  {total && !missing ? (
                    <>
                      <div className='text-xl font-semibold tracking-tight break-words tabular-nums xl:text-3xl'>
                        {money(total.quota)}
                      </div>
                      {total.quota < 0 && (
                        <p className='text-xs text-emerald-600'>
                          {t('Net refund')}
                        </p>
                      )}
                      <p className='text-muted-foreground text-sm break-words tabular-nums'>
                        {t('Requests')} · {total.calls.toLocaleString()}
                        <br />
                        {total.tokens.toLocaleString()} Tokens
                      </p>
                    </>
                  ) : (
                    (usage.isPending && loading) || '—'
                  )}
                </div>
              </div>
              {usage.data ? (
                <DailyChart key={period} usage={usage.data} />
              ) : (
                usageFallback
              )}
            </div>
          </section>
          <div className='grid min-w-0 gap-4 lg:grid-cols-2'>
            <section className={`${panel} p-5`}>
              {wallet ? (
                <Configuration summary={wallet} edit={edit} />
              ) : (
                overviewFallback
              )}
            </section>
            <section className={`${panel} p-5`}>
              {usage.data ? (
                <ModelRanking usage={usage.data} canLogs={canLogs} />
              ) : (
                usageFallback
              )}
            </section>
          </div>
          <AgentDevices userId={userId} />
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
            className='w-full gap-0 sm:max-w-2xl'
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
