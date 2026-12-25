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
import { fireEvent, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useEffect } from 'react'
import { useForm } from 'react-hook-form'
import { expect, it, vi } from 'vitest'

import { GroupRatioForm } from '../group-ratio-form'

const initial = {
  GroupRatio: '{"studio":1,"kimi":0.8,"private":0.76}',
  TopupGroupRatio: '{"studio":1.2}',
  UserUsableGroups: '{"kimi":"Kimi","auto":"Auto"}',
  GroupGroupRatio: '{"studio":{"private":0,"kimi":0.53}}',
  GroupSpecialUsableGroup:
    '{"studio":{"private":"Private","-:kimi":"remove"},"other":{"+:legacy":"old"}}',
  AutoGroups: '["kimi","private"]',
}

function Editor({
  change,
  values = initial,
}: {
  change: (key: string, value: string) => void
  values?: typeof initial
}) {
  const form = useForm({
    defaultValues: {
      ...values,
      MaxTokenAutoGroups: 5,
      DefaultUseAutoGroup: false,
    },
  })
  useEffect(() => {
    const subscription = form.watch((next, { name }) => {
      if (name && typeof next[name] === 'string') change(name, next[name])
    })
    return () => subscription.unsubscribe()
  }, [change, form])
  return <GroupRatioForm form={form} isSaving={false} onSave={async () => {}} />
}
const tab = (name: string) => screen.getByRole('tab', { name })
it('switches management views without changing group data or requiring default', async () => {
  const change = vi.fn()
  const user = userEvent.setup()
  render(<Editor change={change} />)
  expect(tab('Resource groups')).toHaveAttribute('aria-selected', 'true')
  await user.click(tab('User groups'))
  expect(screen.getByRole('combobox', { name: 'User group' })).toHaveValue(
    'studio'
  )
  expect(screen.queryByRole('spinbutton', { name: 'Top-up ratio' })).toBeNull()
  expect(screen.getByRole('button', { name: /Top-up.*1.2/ })).toHaveAttribute(
    'aria-expanded',
    'false'
  )
  expect(
    within(screen.getByRole('group', { name: 'private' })).getByText('0×')
  ).toBeVisible()
  expect(
    within(screen.getByRole('group', { name: 'kimi' })).getByText(
      'Not selectable'
    )
  ).toBeVisible()
  expect(screen.queryByRole('group', { name: 'studio' })).toBeNull()
  await user.click(tab('Auto groups'))
  expect(screen.getByText('Maximum custom groups per token')).toBeVisible()
  await user.keyboard('{ArrowLeft}{Enter}')
  expect(tab('User groups')).toHaveAttribute('aria-selected', 'true')
  expect(change).not.toHaveBeenCalled()
})
it('filters the resource list without rewriting public-only or hidden group entries', async () => {
  const change = vi.fn()
  render(<Editor change={change} />)
  fireEvent.change(screen.getByRole('searchbox'), {
    target: { value: 'private' },
  })
  expect(screen.queryByRole('group', { name: 'kimi' })).toBeNull()
  await userEvent.click(screen.getByRole('button', { name: 'Edit' }))
  expect(change).not.toHaveBeenCalled()
  await userEvent.click(
    screen.getByRole('checkbox', { name: /Publicly selectable/ })
  )
  await userEvent.click(screen.getByRole('button', { name: 'Apply changes' }))
  expect(change).toHaveBeenCalledTimes(1)
  expect(change).toHaveBeenCalledWith('UserUsableGroups', expect.any(String))
  expect(JSON.parse(change.mock.calls[0][1])).toEqual({
    kimi: 'Kimi',
    private: '',
    auto: 'Auto',
  })
})
it('edits a resource grant independently of its price and keeps unprefixed and historical rules', async () => {
  const change = vi.fn()
  const user = userEvent.setup()
  render(<Editor change={change} />)
  await user.click(tab('User groups'))
  const kimi = within(screen.getByRole('group', { name: 'kimi' }))
  await user.selectOptions(kimi.getByRole('combobox'), 'inherit')
  expect(JSON.parse(change.mock.calls[0][1])).toEqual({
    studio: { private: 'Private' },
    other: { '+:legacy': 'old' },
  })
  expect(kimi.getByText('0.53×')).toBeVisible()
  fireEvent.change(kimi.getByRole('spinbutton'), { target: { value: '' } })
  expect(change.mock.calls[1][0]).toBe('GroupGroupRatio')
  expect(JSON.parse(change.mock.calls[1][1])).toEqual({
    studio: { private: 0 },
  })
  expect(kimi.getByRole('group', { name: 'Group rate' })).toHaveTextContent(
    '0.8×'
  )
  await user.click(tab('Resource groups'))
  await user.click(tab('User groups'))
  expect(
    within(screen.getByRole('group', { name: 'kimi' })).getByRole('group', {
      name: 'Group rate',
    })
  ).toHaveTextContent('0.8×')
})

it('keeps the group list unchanged when an edit is cancelled and blocks duplicate names', async () => {
  const change = vi.fn()
  const user = userEvent.setup()
  render(<Editor change={change} />)
  await user.click(
    within(screen.getByRole('group', { name: 'private' })).getByRole('button', {
      name: 'Edit',
    })
  )
  const dialog = within(screen.getByRole('dialog'))
  fireEvent.change(dialog.getByLabelText('Group name'), {
    target: { value: 'kimi' },
  })
  expect(dialog.getByRole('button', { name: 'Apply changes' })).toBeDisabled()
  await user.click(dialog.getByText('Cancel'))
  expect(change).not.toHaveBeenCalled()
})

it('filters by effective access including own and legacy grants without changing Auto order', async () => {
  const change = vi.fn()
  const user = userEvent.setup()
  render(<Editor change={change} />)
  await user.click(tab('User groups'))
  await user.click(screen.getByRole('checkbox', { name: /Only selectable/ }))
  expect(screen.queryByRole('group', { name: 'kimi' })).toBeNull()
  expect(screen.queryByRole('group', { name: 'studio' })).toBeNull()
  expect(
    screen.getByRole('checkbox', { name: /Only selectable/ })
  ).toHaveAccessibleName('Only selectable (2)')
  await user.click(screen.getByRole('checkbox', { name: 'Show own group' }))
  expect(screen.getByRole('group', { name: 'studio' })).toBeVisible()
  expect(
    screen.getByRole('checkbox', { name: /Only selectable/ })
  ).toHaveAccessibleName('Only selectable (3)')
  expect(screen.getByRole('group', { name: 'private' })).toBeVisible()
  await user.click(tab('Auto groups'))
  expect(change).not.toHaveBeenCalled()
  await user.click(screen.getByRole('button', { name: /Move up.*private/ }))
  expect(JSON.parse(change.mock.calls[0][1])).toEqual(['private', 'kimi'])
})

it('shows the empty state without introducing any default group', () => {
  const change = vi.fn()
  render(
    <Editor
      change={change}
      values={{
        GroupRatio: '{}',
        UserUsableGroups: '{}',
        TopupGroupRatio: '{}',
        GroupGroupRatio: '{}',
        GroupSpecialUsableGroup: '{}',
        AutoGroups: '[]',
      }}
    />
  )
  expect(
    within(screen.getByRole('tabpanel')).getByText(/No groups yet/)
  ).toBeVisible()
  expect(change).not.toHaveBeenCalled()
})

it('preserves the selected user group and unrelated rules when a rate is cleared', async () => {
  const change = vi.fn()
  const user = userEvent.setup()
  render(<Editor change={change} />)
  await user.click(tab('User groups'))
  const select = screen.getByRole('combobox', { name: 'User group' })
  await user.selectOptions(select, 'other')
  const rate = within(screen.getByRole('group', { name: 'kimi' })).getByRole(
    'spinbutton'
  )
  fireEvent.change(rate, { target: { value: '0.735' } })
  expect(change.mock.calls[0][0]).toBe('GroupGroupRatio')
  expect(JSON.parse(change.mock.calls[0][1])).toEqual({
    studio: { private: 0, kimi: 0.53 },
    other: { kimi: 0.735 },
  })
  fireEvent.change(rate, { target: { value: '' } })
  expect(select).toHaveValue('other')
  expect(JSON.parse(change.mock.calls[1][1])).toEqual(
    JSON.parse(initial.GroupGroupRatio)
  )
})

it('explains what users can select and lets an admin return to public settings', async () => {
  const change = vi.fn()
  const user = userEvent.setup()
  render(<Editor change={change} />)
  await user.click(tab('User groups'))
  const kimi = within(screen.getByRole('group', { name: 'kimi' }))
  const rule = kimi.getByRole('combobox')
  expect(rule).toHaveDisplayValue('Hide from this group')
  expect(kimi.getByText('Not selectable')).toBeVisible()
  expect(
    screen.getByText('Even public resources are hidden from this group.')
  ).toBeVisible()
  await user.selectOptions(rule, 'inherit')
  expect(rule).toHaveDisplayValue('Use public settings')
  expect(kimi.getByText('Selectable')).toBeVisible()
  const hidden = within(screen.getByRole('group', { name: 'private' }))
  expect(hidden.getByRole('combobox')).toHaveDisplayValue(
    'Allow for this group'
  )
  await user.selectOptions(hidden.getByRole('combobox'), 'inherit')
  expect(hidden.getByText('Not selectable')).toBeVisible()
  await user.click(screen.getByRole('checkbox', { name: 'Show own group' }))
  expect(
    within(screen.getByRole('group', { name: 'studio' })).getByRole('option', {
      name: 'Hide from this group',
    })
  ).toBeDisabled()
  expect(change.mock.calls.map((call) => call[0])).toEqual([
    'GroupSpecialUsableGroup',
    'GroupSpecialUsableGroup',
  ])
})
it('leaves standard top-ups untouched when viewing settings or switching groups', async () => {
  const change = vi.fn()
  const user = userEvent.setup()
  render(<Editor change={change} />)
  await user.click(tab('User groups'))
  const group = screen.getByRole('combobox', { name: 'User group' })
  await user.click(screen.getByRole('button', { name: /Top-up.*1.2/ }))
  expect(screen.getByRole('spinbutton', { name: 'Top-up ratio' })).toHaveValue(
    1.2
  )
  await user.selectOptions(group, 'kimi')
  const button = screen.getByRole('button', { name: 'Standard top-up' })
  expect(button).toHaveAttribute('aria-expanded', 'false')
  await user.click(button)
  expect(screen.getByRole('spinbutton', { name: 'Top-up ratio' })).toHaveValue(
    null
  )
  expect(change).not.toHaveBeenCalled()
  await user.selectOptions(group, 'studio')
  expect(screen.getByRole('button', { name: /Top-up.*1.2/ })).toBeVisible()
  expect(change).not.toHaveBeenCalled()
})

it('keeps a same-name price and other groups intact when toggling the view', async () => {
  const change = vi.fn()
  const user = userEvent.setup()
  render(
    <Editor
      change={change}
      values={{ ...initial, GroupGroupRatio: '{"studio":{"studio":0.7}}' }}
    />
  )
  await user.click(tab('User groups'))
  const toggle = screen.getByRole('checkbox', { name: 'Show own group' })
  expect(toggle).not.toBeChecked()
  expect(screen.queryByRole('group', { name: 'studio' })).toBeNull()
  await user.click(toggle)
  expect(
    within(screen.getByRole('group', { name: 'studio' })).getByRole(
      'spinbutton'
    )
  ).toHaveValue(0.7)
  await user.click(toggle)
  await user.selectOptions(
    screen.getByRole('combobox', { name: 'User group' }),
    'kimi'
  )
  expect(screen.queryByRole('group', { name: 'kimi' })).toBeNull()
  expect(screen.getByRole('group', { name: 'studio' })).toBeVisible()
  expect(change).not.toHaveBeenCalled()
})
