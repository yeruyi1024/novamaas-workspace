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
import { CircleHelp } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
  TableFooter,
} from '@/components/ui/table'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import {
  ADMIN_PERMISSION_ACTIONS,
  ADMIN_PERMISSION_RESOURCES,
  hasPermission,
} from '@/lib/admin-permissions'
import { roundCnyForDisplay } from '@/lib/currency'
import { useAuthStore } from '@/stores/auth-store'

import type { BillingCurrency, BillingRow } from '../types'

export function BillingRows(props: {
  rows: BillingRow[]
  total: BillingRow
  currency: BillingCurrency
  roundingDifference?: string
  onSelectRow?: (row: BillingRow) => void
}) {
  const { t } = useTranslation()
  const cny = props.currency.code === 'CNY'
  const amount = (value?: string) => {
    if (!value) return '—'
    const display = cny ? roundCnyForDisplay(value).toFixed(2) : value
    return (
      <span title={cny ? value : undefined}>
        {props.currency.symbol} {display}
      </span>
    )
  }
  // Reconcile the displayed rows with the independently rounded statement
  // total. Do not change any values on the statement or its export.
  let difference = props.roundingDifference
  if (cny && props.rows.length > 0) {
    const delta = props.rows.reduce((remaining, row) => {
      if (row.state === 'future' || row.state === 'outside_period') {
        return remaining
      }
      return remaining.minus(roundCnyForDisplay(row.amount))
    }, roundCnyForDisplay(props.total.amount))
    difference = delta.isZero() ? undefined : delta.toFixed(2)
  }
  const user = useAuthStore((state) => state.auth.user)
  const showFinancialAccounting =
    hasPermission(
      user,
      ADMIN_PERMISSION_RESOURCES.FINANCIAL_ACCOUNTING,
      ADMIN_PERMISSION_ACTIONS.VIEW
    ) &&
    (props.total.cost !== undefined ||
      props.rows.some((row) => row.cost !== undefined))
  const financialColumnTip = t(
    'This column is only visible to users with financial accounting access'
  )
  return (
    <Table>
      <TableHeader>
        <TableRow>
          <TableHead>{t('Date / hour')}</TableHead>
          <TableHead className='text-right'>{t('Consumption')}</TableHead>
          <TableHead className='text-right'>{t('Refund')}</TableHead>
          <TableHead className='text-right'>{t('Net amount')}</TableHead>
          {showFinancialAccounting ? (
            <>
              <TableHead className='text-right text-amber-600 dark:text-amber-400'>
                <Tooltip>
                  <TooltipTrigger
                    render={<span className='inline-flex items-center gap-1' />}
                  >
                    {t('Cost amount')}
                    <CircleHelp className='size-3.5' aria-hidden='true' />
                  </TooltipTrigger>
                  <TooltipContent>{financialColumnTip}</TooltipContent>
                </Tooltip>
              </TableHead>
              <TableHead className='text-right text-emerald-600 dark:text-emerald-400'>
                <Tooltip>
                  <TooltipTrigger
                    render={<span className='inline-flex items-center gap-1' />}
                  >
                    {t('Profit amount')}
                    <CircleHelp className='size-3.5' aria-hidden='true' />
                  </TooltipTrigger>
                  <TooltipContent>{financialColumnTip}</TooltipContent>
                </Tooltip>
              </TableHead>
            </>
          ) : null}
          <TableHead className='text-right'>{t('Records')}</TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        {props.rows.map((row) => (
          <TableRow key={row.label}>
            <TableCell>
              {props.onSelectRow &&
              row.count > 0 &&
              row.state !== 'future' &&
              row.state !== 'outside_period' ? (
                <Button
                  variant='link'
                  className='h-auto p-0'
                  onClick={() => props.onSelectRow?.(row)}
                >
                  {row.label}
                </Button>
              ) : (
                row.label
              )}
              {row.state === 'in_progress' && (
                <Badge variant='outline' className='ml-2'>
                  {t('In progress')}
                </Badge>
              )}
            </TableCell>
            {row.state === 'future' || row.state === 'outside_period' ? (
              <TableCell
                colSpan={showFinancialAccounting ? 6 : 4}
                className='text-muted-foreground text-right'
              >
                —{' '}
                {row.state === 'future'
                  ? t('Not yet occurred')
                  : t('Outside accounting period')}
              </TableCell>
            ) : (
              <>
                <TableCell className='text-right tabular-nums'>
                  {amount(row.charge)}
                </TableCell>
                <TableCell className='text-right tabular-nums'>
                  {amount(row.refund)}
                </TableCell>
                <TableCell className='text-right font-medium tabular-nums'>
                  {amount(row.amount)}
                </TableCell>
                {showFinancialAccounting ? (
                  <>
                    <TableCell className='bg-amber-500/5 text-right text-amber-700 tabular-nums dark:text-amber-300'>
                      {amount(row.cost)}
                    </TableCell>
                    <TableCell className='bg-emerald-500/5 text-right font-medium text-emerald-700 tabular-nums dark:text-emerald-300'>
                      {amount(row.profit)}
                    </TableCell>
                  </>
                ) : null}
                <TableCell className='text-right tabular-nums'>
                  {row.count}
                </TableCell>
              </>
            )}
          </TableRow>
        ))}
      </TableBody>
      <TableFooter>
        <TableRow>
          <TableCell>{t('Total')}</TableCell>
          <TableCell className='text-right tabular-nums'>
            {amount(props.total.charge)}
          </TableCell>
          <TableCell className='text-right tabular-nums'>
            {amount(props.total.refund)}
          </TableCell>
          <TableCell className='text-right tabular-nums'>
            {amount(props.total.amount)}
          </TableCell>
          {showFinancialAccounting ? (
            <>
              <TableCell className='bg-amber-500/10 text-right text-amber-700 tabular-nums dark:text-amber-300'>
                {amount(props.total.cost)}
              </TableCell>
              <TableCell className='bg-emerald-500/10 text-right font-medium text-emerald-700 tabular-nums dark:text-emerald-300'>
                {amount(props.total.profit)}
              </TableCell>
            </>
          ) : null}
          <TableCell className='text-right tabular-nums'>
            {props.total.count}
          </TableCell>
        </TableRow>
        {difference && difference !== '0.000000' && (
          <TableRow>
            <TableCell colSpan={3}>
              {t('Display rounding difference')}
            </TableCell>
            <TableCell className='text-right tabular-nums'>
              {amount(difference)}
            </TableCell>
            <TableCell colSpan={showFinancialAccounting ? 3 : 1} />
          </TableRow>
        )}
      </TableFooter>
    </Table>
  )
}
