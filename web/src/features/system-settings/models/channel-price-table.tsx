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
import { Pencil, RotateCcw } from 'lucide-react'
import { Fragment } from 'react'
import { useTranslation } from 'react-i18next'

import { TruncatedCell } from '@/components/data-table/core/truncated-cell'
import { StaticDataTable } from '@/components/data-table/static/static-data-table'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import {
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { getChannelStatusBadge } from '@/features/channels/lib/channel-utils'
import { cn } from '@/lib/utils'

import { ChannelPriceEditor, Multiplier } from './channel-price-editor'

export type ChannelPrice = {
  channel_id: number
  name: string
  status: number
  ratio: number | null
  source: 'channel' | 'group'
  version: number
}

export type PricePage = {
  group: string
  group_default: number
  items: ChannelPrice[]
  total: number
  page_size: number
  write_enabled: boolean
}

export type Draft = { id: number; version: number; clear: boolean }
type TableProps = {
  data: PricePage
  busy: boolean
  saving: boolean
  draft: Draft | null
  onEdit: (draft: Draft | null) => void
  onSave: (draft: Draft, ratio: number | null) => void
}
export function ChannelPriceTable(props: TableProps) {
  const { t } = useTranslation()
  const data = props.data
  const draft = props.draft
  const editingRow = data.items.some((row) => row.channel_id === draft?.id)
  return (
    <StaticDataTable
      className='mx-3 min-h-0 rounded-lg sm:mx-6 [&_[data-slot=table-container]]:h-full [&_[data-slot=table-container]]:max-h-[min(62dvh,36rem)] [&_[data-slot=table-container]]:overflow-y-auto [&_[data-slot=table-container]]:overscroll-contain'
      tableClassName='table-fixed max-md:block'
      tableProps={{ 'aria-label': t('Channel Management') }}
    >
      <TableHeader className='bg-muted sticky top-0 z-10 max-md:block'>
        <TableRow className='[&_th]:text-muted-foreground max-md:grid max-md:grid-cols-[minmax(0,1fr)_6.25rem_4.75rem] [&_th]:font-medium [&_th]:max-md:flex [&_th]:max-md:items-center'>
          <TableHead className='w-16 pl-4 max-md:hidden!'>{t('ID')}</TableHead>
          <TableHead className='max-md:pl-3'>{t('Channel')}</TableHead>
          <TableHead className='w-28 max-md:hidden!'>{t('Status')}</TableHead>
          <TableHead className='w-28 whitespace-normal max-md:hidden!'>
            {t('Source')}
          </TableHead>
          <TableHead className='justify-end text-right md:w-32'>
            {t('Ratio')}
          </TableHead>
          {data.write_enabled && (
            <TableHead className='justify-end pr-3 text-right md:w-48 md:pr-5'>
              {t('Actions')}
            </TableHead>
          )}
        </TableRow>
      </TableHeader>
      <TableBody className='max-md:block [&>tr]:h-auto md:[&>tr]:h-14'>
        {!data.items.length && (
          <TableRow className='max-md:block'>
            <TableCell
              colSpan={6}
              className='text-muted-foreground py-10 text-center max-md:block'
            >
              {t('No channels found')}
            </TableCell>
          </TableRow>
        )}
        {data.items.map((row) => {
          const active = draft?.id === row.channel_id
          const status = getChannelStatusBadge(row.status)
          const current = row.ratio ?? data.group_default
          const disabled = props.busy || !!editingRow
          return (
            <Fragment key={row.channel_id}>
              <TableRow
                className={cn(
                  'max-md:grid max-md:grid-cols-[minmax(0,1fr)_6.25rem_4.75rem] max-md:items-center max-md:py-2',
                  active && 'bg-primary/5 border-b-0'
                )}
              >
                <TableCell className='text-muted-foreground pl-4 max-md:hidden'>
                  {row.channel_id}
                </TableCell>
                <TableCell className='min-w-0 font-medium max-md:py-0 max-md:pl-3'>
                  <TruncatedCell>{row.name}</TruncatedCell>
                </TableCell>
                <TableCell className='max-md:col-start-1 max-md:row-start-2 max-md:flex max-md:flex-wrap max-md:items-center max-md:py-0 max-md:pl-3'>
                  <span className='text-muted-foreground mr-2 md:hidden'>
                    #{row.channel_id}
                  </span>
                  <StatusBadge
                    type='text'
                    showDot
                    variant={status.variant}
                    copyable={false}
                  >
                    {t(status.label)}
                  </StatusBadge>
                </TableCell>
                <TableCell
                  className={cn(
                    'whitespace-normal max-md:col-start-2 max-md:row-start-2 max-md:py-0 max-md:text-right [overflow-wrap:anywhere]',
                    row.source === 'group'
                      ? 'text-muted-foreground'
                      : 'text-primary font-medium'
                  )}
                >
                  {row.source === 'group'
                    ? t('Inherits group')
                    : t('Channel price')}
                </TableCell>
                <TableCell className='text-right font-semibold [overflow-wrap:anywhere] whitespace-normal tabular-nums max-md:col-start-2 max-md:row-start-1 max-md:py-0'>
                  <Multiplier value={current} />
                </TableCell>
                {data.write_enabled && (
                  <TableCell className='pr-2 max-md:col-start-3 max-md:row-span-2 max-md:row-start-1 max-md:py-0 md:pr-3'>
                    <div className='flex flex-wrap items-center justify-end gap-1'>
                      {row.ratio !== null && (
                        <Button
                          type='button'
                          size='sm'
                          variant='ghost'
                          aria-label={t('Restore inheritance')}
                          title={t('Restore inheritance')}
                          className='text-muted-foreground max-md:size-7 max-md:p-0'
                          disabled={disabled}
                          onClick={() =>
                            props.onEdit({
                              id: row.channel_id,
                              version: row.version,
                              clear: true,
                            })
                          }
                        >
                          <RotateCcw aria-hidden='true' />
                          <span className='hidden md:inline'>
                            {t('Restore inheritance')}
                          </span>
                        </Button>
                      )}
                      <Button
                        type='button'
                        size='sm'
                        variant='ghost'
                        aria-label={t('Edit')}
                        title={t('Edit')}
                        className='text-primary max-md:size-7 max-md:p-0'
                        disabled={disabled}
                        onClick={() =>
                          props.onEdit({
                            id: row.channel_id,
                            version: row.version,
                            clear: false,
                          })
                        }
                      >
                        <Pencil aria-hidden='true' />
                        <span className='hidden md:inline'>{t('Edit')}</span>
                      </Button>
                    </div>
                  </TableCell>
                )}
              </TableRow>
              {active && data.write_enabled && (
                <TableRow className='bg-primary/5 hover:bg-primary/5 max-md:block'>
                  <TableCell
                    colSpan={6}
                    className='px-3 pt-1 pb-4 max-md:block sm:px-4'
                  >
                    <ChannelPriceEditor
                      current={current}
                      groupDefault={data.group_default}
                      clear={draft.clear}
                      changed={draft.version !== row.version}
                      busy={props.busy}
                      saving={props.saving}
                      onCancel={() => props.onEdit(null)}
                      onSave={(ratio) =>
                        props.onSave({ ...draft, version: row.version }, ratio)
                      }
                    />
                  </TableCell>
                </TableRow>
              )}
            </Fragment>
          )
        })}
      </TableBody>
    </StaticDataTable>
  )
}
