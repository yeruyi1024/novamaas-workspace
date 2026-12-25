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
import { Plus, Search, Trash2 } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Dialog } from '@/components/dialog'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from '@/components/ui/card'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'

import { RatioText } from './group-special-usable-editor'

type Props = {
  names: string[]
  ratios: Record<string, number>
  publicGroups: Record<string, string>
  topups: Record<string, number>
  onChange: (field: string, value: string) => void
  onShowDetail: (name: string) => void
}

type Draft = {
  original?: string
  name: string
  ratio: string
  selectable: boolean
  description: string
}

export function GroupPricingTable(props: Props) {
  const { t } = useTranslation()
  const [scope, setScope] = useState('all')
  const [search, setSearch] = useState('')
  const [draft, setDraft] = useState<Draft | null>(null)
  const [pendingDelete, setPendingDelete] = useState<string | null>(null)
  const query = search.trim().toLowerCase()
  const names = props.names.filter((name) => {
    const selectable = Object.hasOwn(props.publicGroups, name)
    if (scope !== 'all' && selectable !== (scope === 'public')) return false
    return (
      !query ||
      name.toLowerCase().includes(query) ||
      (selectable && props.publicGroups[name].toLowerCase().includes(query))
    )
  })
  const name = draft?.name.trim() ?? ''
  const duplicate = draft?.original !== name && props.names.includes(name)
  const hasBase =
    !!draft?.original && Object.hasOwn(props.ratios, draft.original)
  const invalid =
    draft?.ratio === ''
      ? !draft?.original || hasBase
      : !Number.isFinite(Number(draft?.ratio)) || Number(draft?.ratio) < 0

  // Change only the selected name. Other settings can contain names absent from GroupRatio.
  function apply(previous: string | undefined, item?: Draft) {
    function patch<T extends number | string>(
      field: string,
      source: Record<string, T>,
      value: T | undefined
    ) {
      if (
        previous === name &&
        item &&
        Object.hasOwn(source, name) &&
        source[name] === value
      ) {
        return
      }
      if (
        value === undefined &&
        (!previous || !Object.hasOwn(source, previous))
      ) {
        return
      }
      const next = { ...source }
      if (previous && (previous !== name || value === undefined)) {
        delete next[previous]
      }
      const result = value === undefined ? next : { ...next, [name]: value }
      props.onChange(field, JSON.stringify(result, null, 2))
    }
    patch(
      'GroupRatio',
      props.ratios,
      item?.ratio ? Number(item.ratio) : undefined
    )
    patch(
      'UserUsableGroups',
      props.publicGroups,
      item?.selectable ? item.description : undefined
    )
    if (
      previous &&
      (!item || previous !== name) &&
      Object.hasOwn(props.topups, previous)
    ) {
      patch(
        'TopupGroupRatio',
        props.topups,
        item ? props.topups[previous] : undefined
      )
    }
    if (item && !previous) {
      setSearch('')
      setScope('all')
    }
    setDraft(null)
    setPendingDelete(null)
  }
  const columns =
    'grid grid-cols-2 gap-x-4 gap-y-2 items-center @3xl:grid-cols-[minmax(0,1.05fr)_minmax(7rem,.6fr)_minmax(6.5rem,.55fr)_minmax(0,1fr)_auto]'
  return (
    <Card className='@container min-w-0 shadow-sm'>
      <CardHeader className='bg-muted/20 border-b'>
        <CardTitle>{t('Resource groups')}</CardTitle>
        <CardDescription>
          {t(
            'Set the default rate for API keys. A group can also be assigned to user accounts.'
          )}
        </CardDescription>
        <CardDescription>
          {t(
            'Public groups are offered by default. Adjust access for individual user groups under User groups.'
          )}
        </CardDescription>
      </CardHeader>
      <CardContent className='space-y-3'>
        <div className='flex flex-wrap items-center gap-2'>
          <div className='relative w-full min-w-0 @xl:w-64'>
            <Search className='text-muted-foreground absolute start-2.5 top-2 size-4' />
            <Input
              className='ps-8'
              type='search'
              aria-label={t('Search groups')}
              placeholder={t('Search groups')}
              value={search}
              onChange={(e) => setSearch(e.target.value)}
            />
          </div>
          <NativeSelect
            aria-label={t('Publicly selectable')}
            value={scope}
            onChange={(e) => setScope(e.target.value)}
          >
            <NativeSelectOption value='all'>
              {t('All')} ({props.names.length})
            </NativeSelectOption>
            <NativeSelectOption value='public'>
              {t('Publicly selectable')}
            </NativeSelectOption>
            <NativeSelectOption value='private'>
              {t('Not public')}
            </NativeSelectOption>
          </NativeSelect>
          <Button
            size='sm'
            className='ms-auto'
            onClick={() =>
              setDraft({
                name: '',
                ratio: '1',
                selectable: true,
                description: '',
              })
            }
          >
            <Plus className='size-4' />
            {t('Add group')}
          </Button>
        </div>
        <div className='divide-y rounded-lg border'>
          <div
            className={`${
              columns
            } bg-muted/30 text-muted-foreground hidden px-4 py-3 text-xs font-medium @3xl:grid`}
            aria-hidden='true'
          >
            <span>{t('Group name')}</span>
            <span>{t('Base multiplier')}</span>
            <span>{t('Publicly selectable')}</span>
            <span>{t('Description')}</span>
            <span className='w-36 text-end'>{t('Actions')}</span>
          </div>
          {names.length === 0 && (
            <p className='text-muted-foreground p-6 text-center text-sm'>
              {props.names.length
                ? t('No results found')
                : t('No groups yet. Add a group to get started.')}
            </p>
          )}
          {names.map((group) => {
            const isPublic = Object.hasOwn(props.publicGroups, group)
            const description = isPublic ? props.publicGroups[group] : ''
            const base = Object.hasOwn(props.ratios, group)
              ? props.ratios[group]
              : undefined
            return (
              <div
                key={group}
                role='group'
                aria-label={group}
                className={`${columns} hover:bg-muted/15 px-4 py-2.5 text-sm`}
              >
                <div className='col-span-2 font-medium break-all @3xl:col-span-1'>
                  {group}
                </div>
                <div>
                  {base === undefined ? (
                    t('Not set')
                  ) : (
                    <RatioText value={base} />
                  )}
                </div>
                <Badge
                  variant={isPublic ? 'secondary' : 'outline'}
                  className={
                    isPublic
                      ? 'bg-primary/10 text-primary'
                      : 'text-muted-foreground'
                  }
                >
                  {isPublic ? t('Publicly selectable') : t('Not public')}
                </Badge>
                <span className='text-muted-foreground col-span-2 break-words @3xl:col-span-1'>
                  {description || '—'}
                </span>
                <div className='col-span-2 flex min-w-36 justify-end gap-1 @3xl:col-span-1'>
                  <Button
                    variant='ghost'
                    size='sm'
                    onClick={() => props.onShowDetail(group)}
                  >
                    {t('Details')}
                  </Button>
                  <Button
                    variant='ghost'
                    size='sm'
                    onClick={() =>
                      setDraft({
                        original: group,
                        name: group,
                        ratio: base?.toString() ?? '',
                        selectable: isPublic,
                        description,
                      })
                    }
                  >
                    {t('Edit')}
                  </Button>
                  <Button
                    variant='ghost'
                    size='sm'
                    aria-label={`${t('Delete')} · ${group}`}
                    onClick={() => setPendingDelete(group)}
                  >
                    <Trash2 className='size-4' />
                  </Button>
                </div>
              </div>
            )
          })}
        </div>
      </CardContent>
      {draft && (
        <Dialog
          open
          onOpenChange={(open) => {
            if (!open) setDraft(null)
          }}
          title={draft.original ? t('Edit group') : t('Add group')}
          description={t(
            'Apply changes here, then save the page to update group settings.'
          )}
          bodyClassName='space-y-4'
          contentClassName='sm:max-w-md'
          footer={
            <>
              <Button variant='outline' onClick={() => setDraft(null)}>
                {t('Cancel')}
              </Button>
              <Button
                disabled={!name || duplicate || invalid}
                onClick={() => apply(draft.original, draft)}
              >
                {t('Apply changes')}
              </Button>
            </>
          }
        >
          <label className='grid gap-1.5 text-sm'>
            {t('Group name')}
            <Input
              value={draft.name}
              onChange={(e) => setDraft({ ...draft, name: e.target.value })}
              aria-invalid={duplicate}
            />
          </label>
          {duplicate && (
            <p role='alert' className='text-destructive text-sm'>
              {t('Duplicate group names: {{names}}', { names: name })}
            </p>
          )}
          <label className='grid gap-1.5 text-sm'>
            {t('Base multiplier')}
            <Input
              type='number'
              min={0}
              step='any'
              value={draft.ratio}
              aria-invalid={invalid}
              placeholder={t('Not set')}
              onChange={(e) => setDraft({ ...draft, ratio: e.target.value })}
            />
          </label>
          <label className='flex items-center gap-2 text-sm'>
            <Checkbox
              checked={draft.selectable}
              aria-label={t('Publicly selectable')}
              onCheckedChange={(v) =>
                setDraft({ ...draft, selectable: v === true })
              }
            />
            {t('Publicly selectable')}
          </label>
          {draft.selectable && (
            <label className='grid gap-1.5 text-sm'>
              {t('Group description')}
              <Input
                value={draft.description}
                onChange={(e) =>
                  setDraft({ ...draft, description: e.target.value })
                }
              />
            </label>
          )}
        </Dialog>
      )}
      <ConfirmDialog
        open={pendingDelete !== null}
        destructive
        onOpenChange={(v) => {
          if (!v) setPendingDelete(null)
        }}
        title={`${t('Delete group')} · ${pendingDelete ?? ''}`}
        desc={t(
          'Check account and API key references before deleting this group.'
        )}
        confirmText={t('Delete')}
        handleConfirm={() => {
          if (pendingDelete) apply(pendingDelete)
        }}
      />
    </Card>
  )
}
