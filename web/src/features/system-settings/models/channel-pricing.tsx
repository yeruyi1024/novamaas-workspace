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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Info, SlidersHorizontal } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from '@/components/ui/dialog'
import { api } from '@/lib/api'

import { Multiplier } from './channel-price-editor'
import {
  ChannelPriceTable,
  type ChannelPrice,
  type Draft,
  type PricePage,
} from './channel-price-table'

type Response<T> = { success: boolean; message: string; data: T }

export function ChannelPricing(props: { group: string }) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogTrigger
        render={<Button type='button' size='sm' variant='outline' />}
      >
        <SlidersHorizontal aria-hidden='true' />
        {t('Manage channels')}
      </DialogTrigger>
      {open && <ChannelList group={props.group} />}
    </Dialog>
  )
}

function ChannelList(props: { group: string }) {
  const { t } = useTranslation()
  const [page, setPage] = useState(1)
  const [draft, setDraft] = useState<Draft | null>(null)
  const client = useQueryClient()
  const key = ['group-channel-prices', props.group]
  const query = useQuery({
    queryKey: [...key, page],
    retry: false,
    refetchOnWindowFocus: false,
    queryFn: async ({ signal }) => {
      const { data } = await api.get<Response<PricePage>>(
        '/api/channel/group-ratios',
        {
          params: { group: props.group, p: page, page_size: 20 },
          signal,
          disableDuplicate: true,
        }
      )
      if (!data.success || data.data.group !== props.group) {
        throw new Error(data.message)
      }
      return data.data
    },
  })
  const save = useMutation({
    retry: false,
    mutationFn: async (input: Draft & { ratio: number | null }) => {
      const { data } = await api.put<Response<ChannelPrice>>(
        `/api/channel/${input.id}/group-ratio`,
        { group: props.group, ratio: input.ratio, version: input.version }
      )
      if (!data.success) throw new Error(data.message)
    },
    onSettled: () => client.invalidateQueries({ queryKey: key }),
  })
  function submit(input: Draft, ratio: number | null) {
    save.mutate(
      { ...input, ratio },
      {
        onSuccess: () => {
          toast.success(t('Saved successfully'))
          setDraft(null)
        },
      }
    )
  }
  const data = query.data
  const busy = save.isPending || query.isFetching
  const editingRow = data?.items.some((row) => row.channel_id === draft?.id)
  const pages = data ? Math.ceil(data.total / data.page_size) : 0
  return (
    <DialogContent className='flex max-h-[90dvh] max-w-[calc(100%-1.5rem)] flex-col gap-0 overflow-hidden p-0 shadow-xl sm:max-w-[min(56rem,calc(100%-3rem))] [&>[data-slot=button]]:top-4 [&>[data-slot=button]]:right-4'>
      <DialogHeader className='gap-3 px-4 py-5 pr-12 sm:px-6 sm:pr-14'>
        <DialogTitle className='flex flex-wrap items-center gap-3 text-lg font-semibold'>
          {t('Channel Management')}
          <span className='text-muted-foreground border-l pl-3 text-base font-normal break-all'>
            {props.group}
          </span>
        </DialogTitle>
        <DialogDescription className='flex flex-wrap items-center gap-x-4 gap-y-1'>
          {data && !query.isError && (
            <>
              <span>
                {t('Group default')}{' '}
                <strong className='text-foreground ml-1 font-semibold tabular-nums'>
                  <Multiplier value={data.group_default} />
                </strong>
              </span>
              <span>
                {t('{{count}} linked channels', { count: data.total })}
              </span>
            </>
          )}
        </DialogDescription>
      </DialogHeader>
      {query.isPending && (
        <p className='py-10 text-center' role='status'>
          {t('Loading...')}
        </p>
      )}
      {query.isError && (
        <div
          role='alert'
          className='flex items-center justify-center gap-3 py-10'
        >
          {t('Request failed')}{' '}
          <Button
            type='button'
            variant='outline'
            onClick={() => void query.refetch()}
          >
            {t('Retry')}
          </Button>
        </div>
      )}
      {data && !query.isError && (
        <>
          <ChannelPriceTable
            data={data}
            draft={draft}
            busy={busy}
            saving={save.isPending}
            onEdit={setDraft}
            onSave={submit}
          />
          <div className='text-muted-foreground flex flex-wrap items-center justify-between gap-3 px-4 py-4 sm:px-6'>
            <p className='flex items-start gap-2 text-sm' role='status'>
              <Info className='mt-0.5 size-4 shrink-0' aria-hidden='true' />
              {data.write_enabled
                ? t('Customer rates take priority over channel prices.')
                : t('Channel pricing is read-only.')}
            </p>
            {(pages > 1 || page > 1) && (
              <div className='flex items-center justify-between gap-3 max-sm:w-full'>
                <Button
                  type='button'
                  size='sm'
                  variant='outline'
                  disabled={busy || !!editingRow || page === 1}
                  onClick={() => {
                    setDraft(null)
                    setPage(page - 1)
                  }}
                >
                  {t('Previous page')}
                </Button>
                {page} / {pages}
                <Button
                  type='button'
                  size='sm'
                  variant='outline'
                  disabled={busy || !!editingRow || page >= pages}
                  onClick={() => {
                    setDraft(null)
                    setPage(page + 1)
                  }}
                >
                  {t('Next page')}
                </Button>
              </div>
            )}
          </div>
        </>
      )}
    </DialogContent>
  )
}
