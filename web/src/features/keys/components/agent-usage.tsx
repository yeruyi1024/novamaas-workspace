import { ChartColumn, ChartNoAxesCombined, ChevronDown } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { quotaUnitsToDollars } from '@/lib/format'
import { cn } from '@/lib/utils'

import {
  logLink,
  money,
  rankModels,
  type Usage,
  type Totals,
} from '../agent-console'

export const panel =
  'bg-card text-card-foreground min-w-0 rounded-xl border border-border/80 shadow-xs'
export const heading =
  'flex items-center gap-2 text-sm font-semibold tracking-tight'
export const link =
  'text-sky-700 dark:text-sky-300 inline-flex items-center gap-1 text-sm font-medium hover:underline'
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

function dailyScale(points: number[], metric: Metric) {
  const low = Math.min(0, ...points)
  const high = Math.max(0, ...points)
  const span = high - low
  if (span === 0) return { ticks: [0], bottom: 0, top: 1 }
  const rough = span / 4
  const unit = 10 ** Math.floor(Math.log10(rough))
  const rounded =
    ([1, 2, 2.5, 5, 10].find((n) => n * unit >= rough) ?? 10) * unit
  const step = metric === 'quota' ? rounded : Math.ceil(rounded)
  const minIndex = Math.floor(low / step)
  const maxIndex = Math.ceil(high / step)
  const ticks = Array.from(
    { length: maxIndex - minIndex + 1 },
    (_, i) => (maxIndex - i) * step
  )
  return { ticks, bottom: minIndex * step, top: maxIndex * step }
}

export function DailyChart({ usage }: { usage: Usage }) {
  const { t } = useTranslation()
  const [metric, setMetric] = useState<Metric>('quota')
  const [focus, setFocus] = useState<number | null>(null)
  const { days } = usage
  const points = days.map((d) => (d.available ? d[metric] : 0))
  const factor = metric === 'quota' ? quotaUnitsToDollars(1) || 1 : 1
  const { ticks, bottom, top } = dailyScale(
    points.map((n) => n * factor),
    metric
  )
  const span = top - bottom
  const zero = (100 * -bottom) / span
  const scaleLabel = (n: number) => value(metric, n / factor)
  const labels = [t('Cost'), t('Requests')]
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
    <section className='flex h-full min-h-64 min-w-0 flex-col gap-4'>
      <header className='flex items-center justify-between gap-2'>
        <h3 className={heading}>
          <ChartColumn className='size-4 text-sky-600 dark:text-sky-400' />
          {t('Daily usage')}
        </h3>
        <MetricPicker
          metric={metric}
          select={setMetric}
          label={t('Daily usage')}
        />
      </header>
      <div className='grid flex-1 grid-cols-[auto_minmax(0,1fr)] gap-2 pt-2'>
        <div
          aria-hidden
          className='text-muted-foreground relative mb-6 min-h-36 text-right text-[11px] tabular-nums'
        >
          {ticks.map((n) => (
            <div
              key={n}
              className='absolute end-0 translate-y-1/2 whitespace-nowrap'
              style={{ bottom: `${((n - bottom) / span) * 100}%` }}
            >
              {scaleLabel(n)}
            </div>
          ))}
          <span className='invisible'>
            {ticks.map(scaleLabel).sort((a, b) => b.length - a.length)[0]}
          </span>
        </div>
        <div
          className='relative flex min-w-0 gap-px'
          onMouseLeave={() => setFocus(null)}
        >
          <div
            aria-hidden
            className='pointer-events-none absolute inset-x-0 top-0 bottom-6'
          >
            {ticks.map((n) => (
              <div
                key={n}
                className={cn(
                  'absolute inset-x-0 border-t',
                  n === 0
                    ? 'border-foreground/25'
                    : 'border-border/70 border-dashed'
                )}
                style={{ bottom: `${((n - bottom) / span) * 100}%` }}
              />
            ))}
          </div>
          {days.map((d, i) => {
            const today = i === days.length - 1
            const active = focus === i
            const tick =
              days.length <= 10 || (i % 6 === 0 && days.length - i > 4)
            const monthDay = d.date.slice(5).replace('-', '/')
            const n = points[i] * factor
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
                {active && (
                  <span
                    aria-hidden
                    className='absolute inset-x-0 top-0 bottom-6 rounded bg-sky-500/10'
                  />
                )}
                <span className='relative w-[65%] max-w-10 flex-1'>
                  <span
                    className={cn(
                      'absolute inset-x-0 rounded-[3px] transition-colors',
                      today || active
                        ? 'bg-sky-500 dark:bg-sky-400'
                        : 'bg-sky-200 dark:bg-sky-800',
                      n > 0 && 'rounded-b-none',
                      n < 0 &&
                        'rounded-t-none bg-emerald-500 dark:bg-emerald-400',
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
                      ? 'text-sky-700 dark:text-sky-300 font-semibold'
                      : 'text-muted-foreground',
                    today && days.length > 10 && '-translate-x-2',
                    !today && i === 0 && days.length > 10 && 'sm:translate-x-2'
                  )}
                >
                  {today && t('Today')}
                  {!today && tick && (
                    <>
                      <span className='sm:hidden'>{d.date.slice(-2)}</span>
                      <span className='hidden sm:inline'>{monthDay}</span>
                    </>
                  )}
                </span>
              </button>
            )
          })}
        </div>
      </div>
      {current && (
        <div
          aria-live='polite'
          className='bg-muted/60 flex flex-wrap items-center justify-between gap-x-3 gap-y-1 rounded-lg px-3 py-2.5 text-xs leading-5 tabular-nums dark:bg-white/5'
        >
          {!current.available ? (
            <span>{label(current)}</span>
          ) : (
            <>
              <time dateTime={current.date} className='text-muted-foreground'>
                {current.date}
              </time>
              <span className='text-muted-foreground'>
                {t('Cost')}{' '}
                <strong className='text-foreground font-medium'>
                  {money(current.quota)}
                </strong>
              </span>
              <span className='text-muted-foreground'>
                {t('Requests')}{' '}
                <strong className='text-foreground font-medium'>
                  {current.calls.toLocaleString()}
                </strong>
              </span>
              <span className='text-muted-foreground'>
                Tokens{' '}
                <strong className='text-foreground font-medium'>
                  {current.tokens.toLocaleString()}
                </strong>
              </span>
            </>
          )}
        </div>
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
  const scale = percent
    ? sum
    : Math.max(1, Math.abs(other), ...entries.map((e) => Math.abs(e.value)))
  const unavailable = usage.days.some((d) => !d.available)
  function row(
    { name, value: n }: { name: string; value: number },
    summary = false
  ) {
    const text = summary ? t('Other') : name || t('Unrecognized')
    const width = (Math.abs(n) * 100) / scale
    return (
      <div
        key={name}
        className='grid min-w-0 flex-1 grid-cols-[minmax(0,1fr)_auto] items-center gap-x-3 gap-y-1.5 text-[13px]'
      >
        {canLogs && name && !summary ? (
          <a
            title={name}
            className='truncate font-medium hover:text-sky-700 hover:underline dark:hover:text-sky-300'
            href={logLink(usage, name)}
          >
            {name}
          </a>
        ) : (
          <span className='flex min-w-0 items-center gap-1'>
            <span className='truncate'>{text}</span>
            {summary && (
              <ChevronDown className='size-3.5 transition-transform group-open:rotate-180' />
            )}
          </span>
        )}
        <span className='text-end font-medium tabular-nums'>
          {n > 0 && !percent ? '+' : ''}
          {value(metric, n)}
          {percent && (
            <span className='text-muted-foreground ms-2 inline-block w-12 text-xs'>
              {width.toFixed(1)}%
            </span>
          )}
        </span>
        <div
          role={percent ? 'meter' : undefined}
          aria-label={percent ? text : undefined}
          aria-valuenow={percent ? Number(width.toFixed(1)) : undefined}
          aria-valuemin={percent ? 0 : undefined}
          aria-valuemax={percent ? 100 : undefined}
          className='bg-muted col-span-2 h-1 overflow-hidden rounded-full dark:bg-white/10'
        >
          <div
            className={cn(
              'h-full rounded-full',
              n < 0 ? 'bg-emerald-500' : 'bg-sky-500 dark:bg-sky-400'
            )}
            style={{ width: `${width}%` }}
          />
        </div>
      </div>
    )
  }
  return (
    <>
      <header className='flex flex-wrap items-center justify-between gap-2'>
        <h3 className={heading}>
          <ChartNoAxesCombined className='size-4 text-sky-600 dark:text-sky-400' />
          {t('Model usage')}
        </h3>
        <MetricPicker
          metric={metric}
          select={setMetric}
          label={t('Model usage')}
        />
      </header>
      {!entries.length || unavailable ? (
        <div className='text-muted-foreground flex min-h-40 flex-col items-center justify-center gap-3 text-sm'>
          <ChartColumn className='size-8 opacity-50' />
          {t(
            unavailable ? 'Data unavailable' : 'No Agent usage in this period'
          )}
        </div>
      ) : (
        <div className='mt-4 space-y-2.5'>
          {entries.slice(0, 5).map((e) => row(e))}
          {rest.length > 0 && (
            <details className='group'>
              <summary className='flex cursor-pointer'>
                {row({ name: '', value: other }, true)}
              </summary>
              <div className='mt-3 max-h-44 space-y-3 overflow-auto border-s ps-3 pe-1'>
                {rest.map((e) => row(e))}
              </div>
            </details>
          )}
        </div>
      )}
    </>
  )
}
