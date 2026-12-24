import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Switch } from '@/components/ui/switch'
import { useCurrentMinute } from '@/hooks/use-current-minute'
import {
  currentWindow,
  emptySchedule,
  scheduleError,
  weekdayLabel,
  type WeeklySchedule,
  type WindowRule,
} from '@/lib/weekly-schedule'

export function ScheduleEditor(props: {
  value?: WeeklySchedule
  pricing?: boolean
  onChange: (next: WeeklySchedule) => void
}) {
  const { t, i18n } = useTranslation()
  const schedule = props.value ?? emptySchedule
  const { rules } = schedule
  // Keep inputs mounted while their time and weekday fields are edited.
  const [rowKeys, setRowKeys] = useState(() => rules.map((_, i) => i))
  const append = () => {
    setRowKeys((keys) => [...keys, (keys.at(-1) ?? -1) + 1])
    props.onChange({ ...schedule, enabled: true, rules: [...rules, newRule] })
  }
  const label = props.pricing
    ? t('Time-based pricing')
    : t('Channel availability')
  const error = scheduleError(schedule, !!props.pricing)
  const newRule: WindowRule = {
    weekdays: [1, 2, 3, 4, 5, 6, 0],
    start: '00:00',
    end: '08:00',
    ...(props.pricing ? { multiplier: 1 } : {}),
  }
  const update = (index: number, patch: Partial<WindowRule>) =>
    props.onChange({
      ...schedule,
      rules: rules.map((r, i) => (i === index ? { ...r, ...patch } : r)),
    })
  return (
    <section className='space-y-3 rounded-lg border p-3 text-sm'>
      <div className='flex items-center justify-between gap-2 font-medium'>
        {label}
        <Switch
          aria-label={label}
          checked={schedule.enabled}
          onCheckedChange={(enabled) => {
            if (enabled && !rules.length) {
              append()
              return
            }
            props.onChange({ ...schedule, enabled })
          }}
        />
      </div>
      <p className='text-muted-foreground text-xs'>
        {props.pricing
          ? t('Applies on top of group pricing. Other times use 1×.')
          : t('When enabled, only listed times allow new requests.')}
      </p>
      {schedule.enabled && (
        <>
          <p className='text-muted-foreground text-xs'>
            {t('Use HH:mm. Earlier end times roll over to the next day.')}
          </p>
          <label className='grid gap-1'>
            {t('Time zone')}
            <Input
              value={schedule.timezone}
              placeholder='Asia/Shanghai'
              onChange={(e) =>
                props.onChange({ ...schedule, timezone: e.target.value })
              }
            />
          </label>
          {rules.map((rule, i) => (
            <fieldset
              key={rowKeys[i]}
              className='min-w-0 space-y-3 border-t pt-3'
            >
              <div className='flex items-center gap-2'>
                {props.pricing && (
                  <Input
                    aria-label={t('Name')}
                    placeholder={t('Name')}
                    value={rule.name ?? ''}
                    onChange={(e) => update(i, { name: e.target.value })}
                  />
                )}
                <Button
                  className='ml-auto'
                  size='sm'
                  type='button'
                  variant='ghost'
                  onClick={() => {
                    setRowKeys((keys) => keys.filter((_, j) => j !== i))
                    props.onChange({
                      ...schedule,
                      rules: rules.filter((_, j) => i !== j),
                    })
                  }}
                >
                  {t('Delete')}
                </Button>
              </div>
              <div className='flex flex-wrap gap-1'>
                {[1, 2, 3, 4, 5, 6, 0].map((day) => {
                  const selected = rule.weekdays.includes(day)
                  return (
                    <Button
                      key={day}
                      type='button'
                      size='sm'
                      variant={selected ? 'default' : 'outline'}
                      aria-pressed={selected}
                      onClick={() =>
                        update(i, {
                          weekdays: selected
                            ? rule.weekdays.filter((d) => d !== day)
                            : [...rule.weekdays, day],
                        })
                      }
                    >
                      {weekdayLabel(day, i18n.language)}
                    </Button>
                  )
                })}
              </div>
              <div className='grid grid-cols-2 gap-2 sm:grid-cols-3'>
                <label className='grid gap-1'>
                  {t('Start Time')}
                  <Input
                    placeholder='00:00'
                    maxLength={5}
                    value={rule.start}
                    onChange={(e) => update(i, { start: e.target.value })}
                  />
                </label>
                <label className='grid gap-1'>
                  {t('End Time')}
                  <Input
                    placeholder='24:00'
                    maxLength={5}
                    value={rule.end}
                    onChange={(e) => update(i, { end: e.target.value })}
                  />
                </label>
                {props.pricing && (
                  <label className='grid gap-1'>
                    {t('Multiplier')}
                    <Input
                      type='number'
                      min='0.000001'
                      max='100'
                      step='any'
                      value={rule.multiplier ?? ''}
                      onChange={(e) =>
                        update(i, {
                          multiplier: e.target.value
                            ? Number(e.target.value)
                            : undefined,
                        })
                      }
                    />
                  </label>
                )}
              </div>
            </fieldset>
          ))}
          <Button type='button' variant='outline' size='sm' onClick={append}>
            + {t('Add a time window')}
          </Button>
        </>
      )}
      {error && (
        <p role='alert' className='text-destructive text-xs'>
          {error}
        </p>
      )}
    </section>
  )
}

export function ScheduleSummary(props: {
  schedule: WeeklySchedule
  pricing?: boolean
}) {
  const { t, i18n } = useTranslation()
  const now = useCurrentMinute(true)
  const active = currentWindow(props.schedule, now)
  let label = active ? t('Available') : t('Outside availability window')
  if (props.pricing) {
    label = `${t('Time-based pricing')} ×${active?.multiplier ?? 1}`
  }
  return (
    <details className='text-xs' onClick={(e) => e.stopPropagation()}>
      <summary className='text-primary cursor-pointer'>{label}</summary>
      <div className='space-y-1 py-2 whitespace-normal'>
        <div>{props.schedule.timezone}</div>
        {props.schedule.rules.map((r) => (
          <div
            key={`${r.weekdays.join(',')}-${r.start}`}
            className={active === r ? 'text-primary font-semibold' : ''}
          >
            {r.name}{' '}
            {r.weekdays.map((d) => weekdayLabel(d, i18n.language)).join(' ')}{' '}
            {r.start}–{r.end} {props.pricing && `×${r.multiplier}`}
          </div>
        ))}
      </div>
    </details>
  )
}
