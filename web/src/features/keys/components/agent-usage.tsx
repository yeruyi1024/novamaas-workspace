import { ChartColumn, ChartNoAxesCombined, ChevronDown } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { cn } from '@/lib/utils'

import {
  logLink,
  money,
  rankModels,
  type Usage,
  type Totals,
} from '../agent-console'

export const panel =
  'bg-card text-card-foreground min-w-0 rounded-2xl border shadow-xs'
export const heading = 'flex items-center gap-2 font-semibold tracking-tight'
export const link =
  'text-primary inline-flex items-center gap-1 text-sm font-medium hover:underline'
export const picker =
  'bg-background text-foreground max-w-full cursor-pointer rounded-lg border px-2 py-1.5 text-xs font-medium'
type Metric = keyof Totals
const value = (metric: Metric, n: number) =>
  metric === 'quota' ? money(n) : n.toLocaleString()

function MetricPicker({
  label,
  metric,
  select,
}: {
  label: string
  metric: Metric
  select: (m: Metric) => void
}) {
  const { t } = useTranslation()
  return (
    <select
      aria-label={label}
      className={picker}
      value={metric}
      onChange={(e) => select(e.target.value as Metric)}
    >
      <option value='quota'>{t('Cost')}</option>
      <option value='calls'>{t('Requests')}</option>
      <option value='tokens'>Tokens</option>
    </select>
  )
}

export function DailyChart({ usage }: { usage: Usage }) {
  const { t } = useTranslation()
  const [metric, setMetric] = useState<Metric>('quota')
  const [focus, setFocus] = useState<number | null>(null)
  const { days } = usage
  const points = days.map((d) => (d.available ? d[metric] : 0))
  const min = Math.min(0, ...points)
  const max = Math.max(0, ...points)
  const span = max - min || 1
  const zero = (100 * -min) / span
  const labels = [t('Cost'), t('Requests'), 'Tokens']
  const label = (d: Usage['days'][number]) =>
    `${d.date} · ${
      d.available
        ? `${labels[0]} ${money(d.quota)} · ${
            labels[1]
          } ${d.calls.toLocaleString()} · ${d.tokens.toLocaleString()} Tokens`
        : t('Data unavailable')
    }`
  const current = days[focus ?? days.length - 1]
  return (
    <section className='flex min-w-0 flex-col gap-3 border-t p-5 lg:border-s lg:border-t-0'>
      <header className='flex items-center justify-between gap-2'>
        <h3 className={heading}>
          <ChartColumn className='text-primary size-4' />
          {t('Daily usage')}
        </h3>
        <MetricPicker
          metric={metric}
          select={setMetric}
          label={t('Daily usage')}
        />
      </header>
      <div
        className='relative flex h-28 gap-px pt-1'
        onMouseLeave={() => setFocus(null)}
      >
        <div
          aria-hidden
          className='pointer-events-none absolute inset-x-0 top-1 bottom-6 flex flex-col justify-between'
        >
          {[0, 1, 2].map((i) => (
            <div key={i} className='border-border/60 border-t border-dashed' />
          ))}
          <div
            className='border-foreground/30 absolute inset-x-0 border-t'
            style={{ bottom: `${zero}%` }}
          />
        </div>
        {days.map((d, i) => {
          const today = i === days.length - 1
          const active = focus === i
          const tick =
            days.length <= 10 || (i % 6 === 0 && days.length - i > 4)
              ? d.date.slice(-2)
              : ''
          const n = points[i]
          return (
            <button
              key={d.date}
              aria-label={label(d)}
              type='button'
              onFocus={() => setFocus(i)}
              onBlur={() => setFocus(null)}
              onMouseEnter={() => setFocus(i)}
              onClick={() => setFocus(i)}
              className='group focus-visible:outline-primary relative flex min-w-0 flex-1 flex-col items-center rounded-sm focus-visible:outline-2'
            >
              <span className='relative w-[75%] max-w-8 flex-1'>
                <span
                  className={cn(
                    'absolute inset-x-0 rounded-[3px] transition-colors',
                    today || active ? 'bg-primary' : 'bg-primary/35',
                    n < 0 && 'bg-emerald-500',
                    !d.available && 'bg-muted-foreground/50'
                  )}
                  style={{
                    height: n
                      ? `max(2px, ${(Math.abs(n) * 100) / span}%)`
                      : '1px',
                    bottom: `${n < 0 ? zero + (n * 100) / span : zero}%`,
                  }}
                />
              </span>
              <span
                className={cn(
                  'flex h-6 items-end justify-center text-[11px] tabular-nums whitespace-nowrap',
                  today
                    ? 'text-primary font-semibold'
                    : 'text-muted-foreground',
                  today && days.length > 10 && '-translate-x-2'
                )}
              >
                {today ? t('Today') : tick}
              </span>
            </button>
          )
        })}
      </div>
      {current && (
        <p
          aria-live='polite'
          className='text-muted-foreground min-h-4 text-xs tabular-nums'
        >
          {label(current)}
        </p>
      )}
    </section>
  )
}

export function ModelRanking({
  usage,
  canLogs = true,
}: {
  usage: Usage
  canLogs?: boolean
}) {
  const { t } = useTranslation()
  const [metric, setMetric] = useState<Metric>('quota')
  const { entries, sum, percent } = rankModels(usage.models, metric)
  const rest = entries.slice(5)
  const other = rest.reduce((n, item) => n + item.value, 0)
  const scale = Math.max(
    1,
    Math.abs(other),
    ...entries.map((e) => Math.abs(e.value))
  )
  function row(
    { name, value: n }: { name: string; value: number },
    summary = false
  ) {
    const text = summary ? t('Other') : name || t('Unrecognized')
    return (
      <div
        key={name}
        className='grid min-w-0 flex-1 grid-cols-[minmax(0,1fr)_auto] items-center gap-x-3 gap-y-1.5 text-sm'
      >
        {canLogs && name && !summary ? (
          <a
            title={name}
            className='truncate hover:underline'
            href={logLink(usage, name)}
          >
            {name}
          </a>
        ) : (
          <span className='truncate'>{text}</span>
        )}
        <span className='text-end font-medium tabular-nums'>
          {n > 0 && !percent ? '+' : ''}
          {value(metric, n)}
          {percent && (
            <span className='text-muted-foreground ms-2 inline-block w-12 text-xs'>
              {((100 * n) / sum).toFixed(1)}%
            </span>
          )}
        </span>
        <div className='bg-muted col-span-2 h-1.5 overflow-hidden rounded-full'>
          <div
            className={cn(
              'h-full rounded-full',
              n < 0 ? 'bg-emerald-500' : 'bg-primary/75'
            )}
            style={{ width: `${(Math.abs(n) * 100) / scale}%` }}
          />
        </div>
      </div>
    )
  }
  return (
    <>
      <header className='flex flex-wrap items-center justify-between gap-2'>
        <h3 className={heading}>
          <ChartNoAxesCombined className='text-primary size-4' />
          {t('Model usage')}
        </h3>
        <MetricPicker
          metric={metric}
          select={setMetric}
          label={t('Model usage')}
        />
      </header>
      {!entries.length || usage.days.some((d) => !d.available) ? (
        <div className='text-muted-foreground flex min-h-40 flex-col items-center justify-center gap-3 text-sm'>
          <ChartColumn className='size-8 opacity-50' />
          {t(
            usage.days.some((d) => !d.available)
              ? 'Data unavailable'
              : 'No Agent usage in this period'
          )}
        </div>
      ) : (
        <div className='mt-5 space-y-4'>
          {entries.slice(0, 5).map((e) => row(e))}
          {rest.length > 0 && (
            <details>
              <summary className='flex cursor-pointer items-center gap-1'>
                {row({ name: '', value: other }, true)}
                <ChevronDown className='size-4' />
              </summary>
              <div className='mt-4 space-y-4 border-s ps-3'>
                {rest.map((e) => row(e))}
              </div>
            </details>
          )}
        </div>
      )}
    </>
  )
}
