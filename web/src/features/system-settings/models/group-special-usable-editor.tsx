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
import { CheckCircle2, ChevronDown, MinusCircle, Search } from 'lucide-react'
import { useId, useState } from 'react'
import { useTranslation } from 'react-i18next'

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
import {
  NativeSelect,
  NativeSelectOptGroup,
  NativeSelectOption,
} from '@/components/ui/native-select'

type Rules<T> = Record<string, Record<string, T>>
type UserGroupAccessProps = {
  groupNames: string[]
  ratios: Record<string, number>
  topups: Record<string, number>
  publicGroups: Record<string, string>
  prices: Rules<number>
  access: Rules<string>
  onChange: (field: string, value: string) => void
}

export function RatioText(props: { value: number }) {
  const { t } = useTranslation()
  const value = props.value
  return (
    <span className='inline-flex flex-wrap items-baseline gap-x-2 whitespace-nowrap tabular-nums'>
      <span className='font-medium'>{value}×</span>
      {value > 0 && value < 1 && (
        <span className='text-xs font-medium text-emerald-700 dark:text-emerald-400'>
          {t('{{percent}}% off', {
            percent: Number(((1 - value) * 100).toFixed(8)),
            tenths: Number((value * 10).toFixed(9)),
          })}
        </span>
      )}
    </span>
  )
}

function readRules<T>(map: Rules<T>, name: string) {
  return Object.hasOwn(map, name) ? map[name] : {}
}

function updateRules<T>(
  rules: Rules<T>,
  group: string,
  items: Record<string, T>
) {
  const next = { ...rules, [group]: items }
  if (!Object.keys(items).length) delete next[group]
  return JSON.stringify(next, null, 2)
}

function ratioInput(
  value: number | undefined,
  change: (value: number | undefined) => void,
  label: string,
  placeholder: string
) {
  return (
    <Input
      type='number'
      min={0}
      step='any'
      className='tabular-nums'
      value={value ?? ''}
      placeholder={placeholder}
      aria-label={label}
      onChange={(event) => {
        const field = event.currentTarget
        if (!field.validity.valid) return
        change(field.value === '' ? undefined : field.valueAsNumber)
      }}
    />
  )
}

export function AccessGuide() {
  const { t } = useTranslation()
  const rules = [
    [
      t('Use public settings'),
      t('Public resources are selectable. Private ones stay hidden.'),
    ],
    [
      t('Allow for this group'),
      t('This group can select the resource even when it is private.'),
    ],
    [
      t('Hide from this group'),
      t('Even public resources are hidden from this group.'),
    ],
  ]
  return (
    <dl className='grid gap-2 text-xs leading-5 @3xl:grid-cols-3 @3xl:gap-5'>
      {rules.map(([label, help]) => (
        <div key={label} className='flex gap-2 @3xl:block'>
          <dt className='text-foreground shrink-0 font-medium'>{label}</dt>
          <dd className='text-muted-foreground'>{help}</dd>
        </div>
      ))}
    </dl>
  )
}

export function TopUpSummary(props: { ratio?: number }) {
  const { t } = useTranslation()
  if (props.ratio === undefined || props.ratio === 1 || props.ratio === 0) {
    return <>{t('Standard top-up')}</>
  }
  return (
    <span className='text-amber-700 dark:text-amber-300'>
      {t('Top-up')} · {props.ratio}×
    </span>
  )
}

export function UserGroupAccess(props: UserGroupAccessProps) {
  const { t } = useTranslation()
  const [topupOpen, setTopupOpen] = useState(false)
  const topupId = useId()
  const [showOwnGroup, setShowOwnGroup] = useState(false)
  const [onlyAvailable, setOnlyAvailable] = useState(false)
  const [search, setSearch] = useState('')
  // A name can be used both ways. Keep orphaned rule sources editable.
  const users = [
    ...new Set([
      ...Object.keys(props.prices),
      ...Object.keys(props.access),
      ...props.groupNames,
    ]),
  ].filter((name) => name !== 'auto')
  const [selection, setSelection] = useState(users[0])
  const configured = users.filter(
    (name) =>
      Object.hasOwn(props.prices, name) || Object.hasOwn(props.access, name)
  )
  const other = users.filter(
    (name) =>
      !Object.hasOwn(props.prices, name) && !Object.hasOwn(props.access, name)
  )
  const user = users.includes(selection) ? selection : users[0]
  const topup = Object.hasOwn(props.topups, user)
    ? props.topups[user]
    : undefined
  const prices = readRules(props.prices, user)
  const grants = readRules(props.access, user)
  const names = new Set([...props.groupNames, ...Object.keys(prices)])
  const rules = new Map<string, string[]>()
  for (const key of Object.keys(grants)) {
    const target = key.replace(/^[+-]:/, '')
    names.add(target)
    rules.set(target, [...(rules.get(target) ?? []), key])
  }
  const query = search.trim().toLowerCase()
  function resource(name: string) {
    const keys = rules.get(name) ?? []
    const key = keys[0]
    const conflict = keys.length > 1
    const own = user === name
    const isPublic = Object.hasOwn(props.publicGroups, name)
    const priced = Object.hasOwn(props.ratios, name)
    const auto = name === 'auto'
    let mode = 'inherit'
    if (key) mode = key.startsWith('-:') ? 'deny' : 'allow'
    const allowed = own || mode === 'allow' || (mode === 'inherit' && isPublic)
    const available = (auto || priced) && allowed && !conflict
    let status = available ? t('Selectable') : t('Not selectable')
    if (own) status = t('Own group')
    if (!priced && !auto) status = t('Not in pricing table')
    if (conflict) status = t('Conflict')
    return {
      name,
      key,
      conflict,
      own,
      auto,
      mode,
      available,
      status,
      base: priced && !auto ? props.ratios[name] : undefined,
    }
  }
  // Filter the management view only. The server still grants the user's own group.
  const resources = [...names]
    .filter((name) => showOwnGroup || name !== user)
    .map(resource)
  const availableCount = resources.filter((r) => r.available).length
  const visible = resources.filter(
    (r) =>
      (!onlyAvailable || r.available) && r.name.toLowerCase().includes(query)
  )
  const updateGrant = (target: string, mode: string, desc: string) => {
    const next = { ...grants }
    for (const key of rules.get(target) ?? []) delete next[key]
    if (mode === 'deny') next[`-:${target}`] = 'remove'
    if (mode === 'allow') next[`+:${target}`] = desc
    props.onChange(
      'GroupSpecialUsableGroup',
      updateRules(props.access, user, next)
    )
  }
  const updatePrice = (target: string, value?: number) => {
    const next = { ...prices, [target]: value ?? 0 }
    if (value === undefined) delete next[target]
    props.onChange('GroupGroupRatio', updateRules(props.prices, user, next))
  }
  const updateTopup = (value?: number) => {
    const next = { ...props.topups, [user]: value ?? 0 }
    if (value === undefined) delete next[user]
    props.onChange('TopupGroupRatio', JSON.stringify(next, null, 2))
  }
  const columns =
    'grid grid-cols-2 items-center gap-3 @3xl:grid-cols-[minmax(0,1.3fr)_minmax(11rem,1fr)_minmax(6rem,0.8fr)_minmax(7rem,0.8fr)_minmax(8rem,1fr)]'
  return (
    <Card className='@container min-w-0 shadow-sm'>
      <CardHeader className='bg-muted/20 border-b'>
        <CardTitle>
          {t('Resource access')} · {t('Custom pricing')}
        </CardTitle>
        <CardDescription>
          {t(
            'Choose an account group to manage API key choices. Setting a rate does not grant access.'
          )}
        </CardDescription>
        {user && (
          <>
            <div className='my-2 grid min-w-0 grid-cols-[minmax(0,1fr)_auto] items-end gap-3 @3xl:grid-cols-[minmax(9rem,1fr)_auto_minmax(0,auto)_minmax(9rem,15rem)]'>
              <label className='grid min-w-0 grid-cols-1 gap-1.5 text-sm font-medium'>
                {t('User group')}
                <NativeSelect
                  className='w-full min-w-0'
                  aria-label={t('User group')}
                  value={user}
                  onChange={(e) => {
                    setTopupOpen(false)
                    setSelection(e.target.value)
                    setSearch('')
                  }}
                >
                  {configured.length > 0 && (
                    <NativeSelectOptGroup
                      label={t('Groups with access or pricing rules')}
                    >
                      {configured.map((name) => (
                        <NativeSelectOption key={name} value={name}>
                          {name}
                        </NativeSelectOption>
                      ))}
                    </NativeSelectOptGroup>
                  )}
                  {other.length > 0 && (
                    <NativeSelectOptGroup label={t('Other group names')}>
                      {other.map((name) => (
                        <NativeSelectOption key={name} value={name}>
                          {name}
                        </NativeSelectOption>
                      ))}
                    </NativeSelectOptGroup>
                  )}
                </NativeSelect>
              </label>
              <Button
                variant='outline'
                size='sm'
                type='button'
                aria-expanded={topupOpen}
                aria-controls={topupId}
                onClick={() => setTopupOpen((prev) => !prev)}
              >
                <TopUpSummary ratio={topup} />
                <ChevronDown className={topupOpen ? 'rotate-180' : ''} />
              </Button>
              <div className='col-span-2 flex flex-wrap gap-x-4 gap-y-1 @3xl:col-span-1'>
                <label className='flex min-h-8 items-center gap-2 text-sm'>
                  <Checkbox
                    checked={onlyAvailable}
                    onCheckedChange={(v) => setOnlyAvailable(v === true)}
                  />
                  {t('Only selectable')} ({availableCount})
                </label>
                {names.has(user) && (
                  <label className='flex min-h-8 items-center gap-2 text-sm'>
                    <Checkbox
                      checked={showOwnGroup}
                      onCheckedChange={(v) => setShowOwnGroup(v === true)}
                    />
                    {t('Show own group')}
                  </label>
                )}
              </div>
              <div className='relative col-span-2 row-start-2 min-w-0 @3xl:col-span-1 @3xl:row-auto'>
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
            </div>
            <div id={topupId} hidden={!topupOpen}>
              {topupOpen && (
                <div className='bg-background/50 flex flex-wrap items-center gap-3 rounded-lg border p-3'>
                  <label className='flex items-center gap-2 text-sm font-medium'>
                    {t('Top-up ratio')}
                    <span className='w-24'>
                      {ratioInput(topup, updateTopup, t('Top-up ratio'), '1')}
                    </span>
                  </label>
                  <p className='text-muted-foreground min-w-[12rem] flex-1 text-xs leading-5'>
                    {t(
                      'Leave blank or enter 1 for standard top-ups. Other values may change the payment or credit amount, depending on the payment method. Model usage prices do not change.'
                    )}
                  </p>
                </div>
              )}
            </div>
            <AccessGuide />
          </>
        )}
      </CardHeader>
      <CardContent>
        {!user && <p>{t('No groups yet. Add a group to get started.')}</p>}
        {user && (
          <div className='divide-y rounded-lg border'>
            <div
              className={`${
                columns
              } bg-muted/30 text-muted-foreground hidden px-4 py-3 text-xs font-medium @3xl:grid`}
              aria-hidden='true'
            >
              <span>{t('Resource group')}</span>
              <span>{t('Resource access')}</span>
              <span>{t('Base multiplier')}</span>
              <span>{t('Custom pricing')}</span>
              <span>{t('Group rate')}</span>
            </div>
            {visible.length === 0 && (
              <p className='text-muted-foreground p-4 text-sm'>
                {t('No results found')}
              </p>
            )}
            {visible.map(
              ({
                name,
                key,
                conflict,
                own,
                auto,
                mode,
                available,
                status,
                base,
              }) => {
                const custom = Object.hasOwn(prices, name)
                  ? prices[name]
                  : undefined
                let effective = <span className='text-muted-foreground'>—</span>
                if (available && auto) effective = <span>{t('Auto')}</span>
                if (available && base !== undefined) {
                  effective = <RatioText value={custom ?? base} />
                }
                const description = key && mode === 'allow' ? grants[key] : ''
                return (
                  <div
                    role='group'
                    aria-label={name}
                    key={name}
                    className={`${columns} hover:bg-muted/15 px-4 py-3 text-sm`}
                  >
                    <div className='min-w-0'>
                      <div className='font-medium break-all'>{name}</div>
                      <div className='text-muted-foreground mt-1 flex items-center gap-1 text-xs'>
                        {available ? (
                          <CheckCircle2 className='size-3.5 shrink-0 text-emerald-600 dark:text-emerald-400' />
                        ) : (
                          <MinusCircle className='size-3.5 shrink-0' />
                        )}
                        {status}
                      </div>
                    </div>
                    <div className='min-w-0 space-y-1.5'>
                      <NativeSelect
                        className='w-full'
                        aria-label={`${t('Resource access')} · ${name}`}
                        value={conflict ? 'conflict' : mode}
                        onChange={(e) =>
                          updateGrant(name, e.target.value, description)
                        }
                      >
                        {conflict && (
                          <NativeSelectOption disabled value='conflict'>
                            {t('Conflict')}
                          </NativeSelectOption>
                        )}
                        <NativeSelectOption value='inherit'>
                          {own
                            ? t('Own group is always selectable')
                            : t('Use public settings')}
                        </NativeSelectOption>
                        <NativeSelectOption value='allow'>
                          {t('Allow for this group')}
                        </NativeSelectOption>
                        <NativeSelectOption value='deny' disabled={own}>
                          {t('Hide from this group')}
                        </NativeSelectOption>
                      </NativeSelect>
                      {mode === 'allow' && !conflict && (
                        <Input
                          value={description}
                          aria-label={`${t('Description')} · ${name}`}
                          placeholder={t('Description')}
                          onChange={(e) =>
                            props.onChange(
                              'GroupSpecialUsableGroup',
                              updateRules(props.access, user, {
                                ...grants,
                                [key]: e.target.value,
                              })
                            )
                          }
                        />
                      )}
                    </div>
                    <div className='text-muted-foreground tabular-nums'>
                      <span className='block text-xs @3xl:hidden'>
                        {t('Base multiplier')}
                      </span>
                      {base === undefined ? '—' : `${base}×`}
                    </div>
                    <div>
                      <span className='text-muted-foreground block text-xs @3xl:hidden'>
                        {t('Custom pricing')}
                      </span>
                      {auto && custom === undefined
                        ? '—'
                        : ratioInput(
                            custom,
                            (value) => updatePrice(name, value),
                            `${t('Custom pricing')} · ${name}`,
                            t('No custom rate')
                          )}
                    </div>
                    <div
                      role='group'
                      aria-label={t('Group rate')}
                      className='col-span-2 flex justify-between gap-2 @3xl:col-span-1'
                    >
                      <span className='text-muted-foreground @3xl:hidden'>
                        {t('Group rate')}
                      </span>
                      {effective}
                    </div>
                  </div>
                )
              }
            )}
          </div>
        )}
        <p className='text-muted-foreground mt-3 text-xs leading-5'>
          {t(
            'An empty rate inherits pricing. The group rate excludes channel and time-based adjustments.'
          )}
        </p>
      </CardContent>
    </Card>
  )
}
