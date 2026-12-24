import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Switch } from '@/components/ui/switch'
import {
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
              <div className='flex flex-wrap items-center gap-1'>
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
              <div className='grid grid-cols-2 gap-2 sm:grid-cols-3'>
                {(['start', 'end'] as const).map((key) => (
                  <label key={key} className='grid gap-1'>
                    {key === 'start' ? t('Start Time') : t('End Time')}
                    <Input
                      placeholder={key === 'start' ? '00:00' : '24:00'}
                      maxLength={5}
                      value={rule[key]}
                      onChange={(e) => update(i, { [key]: e.target.value })}
                    />
                  </label>
                ))}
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
