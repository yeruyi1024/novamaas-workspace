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
import { useTranslation } from 'react-i18next'

import {
  InputGroup,
  InputGroupAddon,
  InputGroupInput,
} from '@/components/ui/input-group'
import { cn } from '@/lib/utils'

import {
  SettingsControlGroup,
  SettingsSwitchField,
} from '../components/settings-form-layout'
import type { PriceCurrency } from './model-currency'

export function ModelCurrencySelect(props: {
  currency: PriceCurrency
  onChange: (value: PriceCurrency) => void
}) {
  const { t } = useTranslation()
  return (
    <div className='space-y-1.5'>
      <label className='flex items-center gap-3 text-sm font-medium'>
        {t('Currency')}
        <select
          aria-label={t('Currency')}
          className='bg-background rounded-md border px-2 py-1'
          value={props.currency}
          onChange={(e) =>
            props.onChange(e.target.value === 'CNY' ? 'CNY' : 'USD')
          }
        >
          <option value='USD'>USD ($)</option>
          <option value='CNY'>CNY (¥)</option>
        </select>
      </label>
      <p className='text-muted-foreground text-xs'>
        {t(
          'Changing currency clears draft prices. CNY prices use the platform exchange rate.'
        )}
      </p>
    </div>
  )
}

export function PriceInput(props: {
  currency: PriceCurrency
  value: string
  placeholder?: string
  disabled?: boolean
  onChange: (value: string) => void
}) {
  return (
    <InputGroup>
      <InputGroupAddon>{props.currency === 'CNY' ? '¥' : '$'}</InputGroupAddon>
      <InputGroupInput
        inputMode='decimal'
        value={props.value}
        placeholder={props.placeholder}
        disabled={props.disabled}
        onChange={(event) => props.onChange(event.target.value)}
      />
      <InputGroupAddon align='inline-end'>/1M</InputGroupAddon>
    </InputGroup>
  )
}

export function PriceLane(props: {
  currency: PriceCurrency
  title: string
  description: string
  placeholder: string
  value: string
  enabled: boolean
  disabled?: boolean
  onEnabledChange: (checked: boolean) => void
  onChange: (value: string) => void
}) {
  const { t } = useTranslation()
  const effectiveDisabled = props.disabled || !props.enabled

  return (
    <SettingsControlGroup
      className={cn('space-y-3', effectiveDisabled && 'opacity-75')}
      data-disabled={effectiveDisabled || undefined}
    >
      <SettingsSwitchField
        checked={props.enabled}
        disabled={props.disabled}
        onCheckedChange={props.onEnabledChange}
        label={props.title}
        description={props.description}
        aria-label={props.title}
      />
      <PriceInput
        currency={props.currency}
        value={props.value}
        placeholder={props.placeholder}
        disabled={effectiveDisabled}
        onChange={props.onChange}
      />
      <p className='text-muted-foreground text-xs'>
        {props.enabled
          ? t('{{currency}} per 1M tokens', { currency: props.currency })
          : t('Disabled lanes are omitted on save.')}
      </p>
    </SettingsControlGroup>
  )
}
