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
import { useContext, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'

import type { PriceCurrency } from './model-currency'
import { PricingCurrencyContext } from './pricing-currency-context'

export function PricingCurrencyProvider(props: {
  platform: string
  rate: number
  children: ReactNode
}) {
  const [manual, setManual] = useState<PriceCurrency>()
  const currency = manual ?? (props.platform === 'CNY' ? 'CNY' : 'USD')
  const view =
    Number.isFinite(props.rate) && props.rate > 0
      ? { currency, rate: props.rate }
      : undefined
  return (
    <PricingCurrencyContext.Provider value={{ view, select: setManual }}>
      {props.children}
    </PricingCurrencyContext.Provider>
  )
}

export function PricingCurrencySwitch() {
  const { t } = useTranslation()
  const selection = useContext(PricingCurrencyContext)
  if (!selection) return null
  const { view, select } = selection
  if (!view) {
    return (
      <p role='alert' className='text-destructive text-sm'>
        {t(
          'Invalid exchange rate. Showing original prices. Check Currency & Display.'
        )}
      </p>
    )
  }
  return (
    <div className='flex flex-wrap items-center gap-x-3 gap-y-1 text-sm'>
      <span className='font-medium'>{t('Pricing currency')}</span>
      <div
        role='group'
        aria-label={t('Pricing currency')}
        className='bg-muted inline-flex gap-1 rounded-lg p-0.5'
      >
        {(['CNY', 'USD'] as const).map((unit) => (
          <Button
            key={unit}
            type='button'
            variant='ghost'
            size='sm'
            aria-label={unit}
            aria-pressed={view.currency === unit}
            onClick={() => select(unit)}
            className='text-muted-foreground aria-pressed:bg-background aria-pressed:text-foreground h-7 px-3 tabular-nums aria-pressed:shadow-sm'
          >
            {unit === 'CNY' ? '¥ CNY' : '$ USD'}
          </Button>
        ))}
      </div>
      <span className='text-muted-foreground text-xs tabular-nums'>
        1 USD = {view.rate} CNY
      </span>
      <span className='text-muted-foreground text-xs'>
        {t('Switching currencies does not change saved prices.')}
      </span>
    </div>
  )
}
