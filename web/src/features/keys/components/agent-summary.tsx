import {
  ArrowUpRight,
  Activity,
  Coins,
  Layers3,
  Wallet,
  ChevronDown,
} from 'lucide-react'
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import {
  Popover,
  PopoverTrigger,
  PopoverContent,
  PopoverTitle,
} from '@/components/ui/popover'
import { cn } from '@/lib/utils'

import {
  money,
  type Period,
  type Overview,
  type Usage,
  logLink,
} from '../agent-console'
import { panel, link } from './agent-usage'

function SummaryStat({
  label,
  figure,
  children,
  accent = false,
}: {
  label: ReactNode
  figure: ReactNode
  children?: ReactNode
  accent?: boolean
}) {
  return (
    <div
      className={cn(
        'min-w-0 px-4 py-4 sm:px-5 sm:py-5',
        accent && 'from-primary/10 to-primary/[0.02] bg-gradient-to-br'
      )}
    >
      <dt className='text-muted-foreground flex flex-wrap items-center justify-between gap-1 text-xs font-medium sm:text-sm'>
        {label}
      </dt>
      <dd
        className={cn(
          'mt-2 text-xl font-semibold tracking-tight tabular-nums [overflow-wrap:anywhere] sm:text-[1.65rem] sm:leading-8',
          accent && 'text-sky-700 dark:text-sky-300'
        )}
      >
        {figure}
      </dd>
      {children}
    </div>
  )
}

function Plans({ wallet }: { wallet: Overview }) {
  const { t } = useTranslation()
  const only = wallet.preference === 'subscription_only'
  if (!wallet.plans.length) {
    return only ? (
      <dd className='mt-2 text-xs'>{t('No active subscription')}</dd>
    ) : null
  }
  return (
    <dd className='mt-2'>
      <Popover>
        <PopoverTrigger className='inline-flex items-center gap-1 text-xs font-medium text-sky-700 dark:text-sky-300'>
          {t('Subscriptions')} ({wallet.plans.length}){' '}
          <ChevronDown className='size-3' />
        </PopoverTrigger>
        <PopoverContent align='start' className='max-h-64 overflow-auto p-4'>
          <PopoverTitle>{t('Subscriptions')}</PopoverTitle>
          {wallet.plans.map((plan) => (
            <div key={plan.id} className='border-t pt-2'>
              <div className='flex flex-wrap justify-between gap-1'>
                <span className='break-all'>{plan.title}</span>
                <strong>
                  {plan.unlimited ? t('Unlimited') : money(plan.remaining)}
                </strong>
              </div>
              <p className='text-muted-foreground text-xs'>
                {t('Expires at')} ·{' '}
                {new Date(plan.expires * 1000).toLocaleDateString()}
              </p>
            </div>
          ))}
        </PopoverContent>
      </Popover>
      {only &&
        wallet.plans.map((plan) => (
          <p className='text-sm font-semibold break-words' key={plan.id}>
            {plan.title} ·{' '}
            {plan.unlimited ? t('Unlimited') : money(plan.remaining)}
          </p>
        ))}
    </dd>
  )
}

export function AgentSummary({
  wallet,
  usage,
  period,
  onChange,
  canWallet,
  canLogs,
}: {
  wallet?: Overview
  usage?: Usage
  period: Period
  onChange: (p: Period) => void
  canWallet: boolean
  canLogs: boolean
}) {
  const { t } = useTranslation()
  const periods: Record<Period, string> = {
    '7d': t('Last 7 days'),
    '30d': t('Last 30 days'),
    month: t('Current calendar month'),
  }
  const total = usage?.days.every((day) => day.available)
    ? usage.total
    : undefined
  const walletLabel = (
    <span className='inline-flex items-center gap-1.5'>
      <Wallet className='size-4' />
      {t('Wallet balance')}
    </span>
  )
  return (
    <section className={cn(panel, 'overflow-hidden')}>
      <header className='flex flex-wrap items-center justify-between gap-2 px-4 py-3 sm:px-5'>
        <h3 className='text-sm font-semibold'>{t('Account and usage')}</h3>
        <div className='flex max-w-full flex-wrap items-center gap-3 max-sm:w-full max-sm:justify-between'>
          <div
            role='group'
            aria-label={t('Date range')}
            className='bg-muted dark:bg-background/60 inline-flex flex-wrap rounded-lg p-0.5'
          >
            {(Object.keys(periods) as Period[]).map((key) => (
              <button
                key={key}
                type='button'
                aria-pressed={key === period}
                onClick={() => onChange(key)}
                className='text-muted-foreground hover:text-foreground aria-pressed:bg-card aria-pressed:text-foreground rounded-md px-2.5 py-1.5 text-xs font-medium transition-colors aria-pressed:shadow-xs dark:aria-pressed:bg-white/15'
              >
                {periods[key]}
              </button>
            ))}
          </div>
          {canLogs && usage && (
            <a className={cn(link, 'text-xs')} href={logLink(usage)}>
              {t('Usage details')}
              <ArrowUpRight className='size-3.5' />
            </a>
          )}
        </div>
      </header>
      <dl className='grid grid-cols-2 border-t sm:grid-cols-4 sm:[&>div+div]:border-s [&>div:nth-child(even)]:border-s max-sm:[&>div:nth-child(n+3)]:border-t'>
        <SummaryStat
          label={
            canWallet ? (
              <a
                className='flex items-center gap-1 hover:text-sky-700 dark:hover:text-sky-300'
                href='/wallet'
                title={t('Go to wallet')}
              >
                {walletLabel}
                <ArrowUpRight className='size-3.5' />
              </a>
            ) : (
              walletLabel
            )
          }
          figure={wallet ? money(wallet.wallet) : '—'}
        >
          {wallet && <Plans wallet={wallet} />}
        </SummaryStat>
        <SummaryStat
          accent
          label={
            <span className='flex items-center gap-1.5 text-sky-700 dark:text-sky-300'>
              <Coins className='size-4' />
              {t('Agent cost')}
            </span>
          }
          figure={total ? money(total.quota) : '—'}
        >
          {total && total.quota < 0 && (
            <dd className='mt-1 text-xs text-emerald-600'>{t('Net refund')}</dd>
          )}
        </SummaryStat>
        <SummaryStat
          label={
            <span className='flex items-center gap-1.5'>
              <Activity className='size-4' />
              {t('Requests')}
            </span>
          }
          figure={total?.calls.toLocaleString() ?? '—'}
        />
        <SummaryStat
          label={
            <span className='flex items-center gap-1.5'>
              <Layers3 className='size-4' />
              {t('Token usage')}
            </span>
          }
          figure={total?.tokens.toLocaleString() ?? '—'}
        />
      </dl>
    </section>
  )
}
