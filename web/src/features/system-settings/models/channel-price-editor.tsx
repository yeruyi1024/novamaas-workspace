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
import { ArrowRight } from 'lucide-react'
import { useEffect, useId } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'

import { Button } from '@/components/ui/button'
import {
  InputGroup,
  InputGroupAddon,
  InputGroupInput,
} from '@/components/ui/input-group'
import { Label } from '@/components/ui/label'

const schema = z.object({
  value: z
    .string()
    .trim()
    .refine((raw) => {
      const value = Number(raw)
      if (
        !/^\d*\.?\d+(e[+-]?\d+)?$/i.test(raw) ||
        !Number.isFinite(value) ||
        value <= 0
      ) {
        return false
      }
      // Match the significant digits before JSON serialization can round them.
      const digits = (s: string) =>
        s
          .split(/e/i)[0]
          .replace('.', '')
          .replaceAll(/^0+|0+$/g, '')
      return digits(raw) === digits(String(value))
    }),
})

export function Multiplier(props: { value: number }) {
  const text = String(props.value)
  const [whole, fraction = ''] = text.split('.')
  if (text.includes('e')) return `${text}×`
  return `${whole}.${fraction.padEnd(2, '0')}×`
}

type EditorProps = {
  current: number
  groupDefault: number
  clear: boolean
  changed: boolean
  busy: boolean
  saving: boolean
  onCancel: () => void
  onSave: (ratio: number | null) => void
}

export function ChannelPriceEditor(props: EditorProps) {
  const { t } = useTranslation()
  const id = useId()
  const form = useForm<z.infer<typeof schema>>({
    resolver: zodResolver(schema),
    defaultValues: { value: String(props.current) },
  })
  const setFocus = form.setFocus
  useEffect(() => {
    if (!props.clear) setFocus('value', { shouldSelect: true })
  }, [setFocus, props.clear])
  const invalid = !!form.formState.errors.value
  return (
    <form
      className='space-y-2'
      onSubmit={(e) => {
        e.stopPropagation()
        e.preventDefault()
        if (props.busy) return
        if (props.clear) {
          props.onSave(null)
          return
        }
        void form.handleSubmit((values) => props.onSave(Number(values.value)))(
          e
        )
      }}
    >
      {props.changed && (
        <p role='alert' className='text-destructive whitespace-normal'>
          {t('Price changed. Review the latest value before saving again.')}
        </p>
      )}
      <div className='flex flex-wrap items-center justify-between gap-3'>
        {props.clear ? (
          <div className='flex flex-wrap items-center gap-2'>
            <span className='font-medium'>{t('Restore inheritance')}</span>
            <span className='text-muted-foreground'>
              <Multiplier value={props.current} />
            </span>
            <ArrowRight
              className='text-muted-foreground size-4'
              aria-hidden='true'
            />
            <strong>
              <Multiplier value={props.groupDefault} />
            </strong>
          </div>
        ) : (
          <div className='flex min-w-0 flex-1 flex-wrap items-center gap-3 max-md:basis-full'>
            <Label htmlFor={id}>{t('Channel multiplier')}</Label>
            <InputGroup className='bg-background min-w-28 flex-1 md:max-w-52'>
              <InputGroupInput
                id={id}
                inputMode='decimal'
                autoComplete='off'
                className='tabular-nums'
                aria-invalid={invalid}
                aria-describedby={invalid ? `${id}-error` : undefined}
                disabled={props.saving}
                {...form.register('value')}
              />
              <InputGroupAddon align='inline-end' aria-hidden='true'>
                ×
              </InputGroupAddon>
            </InputGroup>
          </div>
        )}
        <div className='ml-auto flex items-center gap-2'>
          <Button
            type='button'
            variant='outline'
            disabled={props.saving}
            onClick={props.onCancel}
          >
            {t('Cancel')}
          </Button>
          <Button type='submit' disabled={props.busy}>
            {props.clear ? t('Confirm') : t('Save')}
          </Button>
        </div>
      </div>
      {invalid && (
        <p
          id={`${id}-error`}
          role='alert'
          className='text-destructive whitespace-normal'
        >
          {t('Enter a positive number without rounding.')}
        </p>
      )}
    </form>
  )
}
