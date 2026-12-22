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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { useReactTable, getCoreRowModel } from '@tanstack/react-table'
import { render, screen, fireEvent, waitFor } from '@testing-library/react'
import { createInstance } from 'i18next'
import { I18nextProvider, initReactI18next } from 'react-i18next'
import { afterEach, test, expect, vi } from 'vitest'

import { fetchActiveChatKey } from '@/features/chat/hooks/use-active-chat-key'
import { api } from '@/lib/api'

import { apiKeySchema, type ApiKey } from '../../types'
import { ApiKeyCell, ApiKeyName } from '../api-keys-cells'
import { ApiKeysProvider } from '../api-keys-provider'
import { DataTableBulkActions } from '../data-table-bulk-actions'
import { DataTableRowActions } from '../data-table-row-actions'

const i18n = createInstance()
await i18n
  .use(initReactI18next)
  .init({ lng: 'en', resources: { en: { translation: {} } } })
const agent = apiKeySchema.parse({
  id: 42,
  name: 'novapath',
  key: '',
  status: 1,
  remain_quota: 0,
  used_quota: 0,
  unlimited_quota: true,
  expired_time: -1,
  created_time: 1,
  accessed_time: 1,
  group: 'default',
  model_limits_enabled: false,
  system_type: 'agnet',
})
const ordinary = { ...agent, id: 43, system_type: null, key: 'masked' }

function Selection({ data }: { data: ApiKey[] }) {
  const table = useReactTable({
    data,
    columns: [],
    getCoreRowModel: getCoreRowModel(),
    initialState: { rowSelection: { 0: true, 1: true } },
  })
  const row = table.getRowModel().rows[0]
  return (
    <>
      <ApiKeyName apiKey={row.original} />
      <ApiKeyCell apiKey={row.original} />
      <DataTableRowActions row={row} />
      <DataTableBulkActions table={table} />
    </>
  )
}
function renderKeys(data: ApiKey[]) {
  vi.spyOn(api, 'get').mockResolvedValue({ data: { success: true, data: {} } })
  render(
    <QueryClientProvider client={new QueryClient()}>
      <I18nextProvider i18n={i18n}>
        <ApiKeysProvider>
          <Selection data={data} />
        </ApiKeysProvider>
      </I18nextProvider>
    </QueryClientProvider>
  )
}
afterEach(() => {
  vi.restoreAllMocks()
})
test.each([
  [1, 'Disable', 2],
  [2, 'Enable', 1],
] as const)(
  'Agent status %i remains editable with secret and mixed bulk actions hidden',
  async (status, label, next) => {
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    const post = vi.spyOn(api, 'post')
    renderKeys([{ ...agent, status }, ordinary])
    expect(screen.getByText('Agent')).toBeVisible()
    expect(screen.getByText('Only available in novapath')).toBeVisible()
    expect(
      screen.getByText('Deselect Agent keys to copy or delete keys.')
    ).toBeVisible()
    for (const name of [
      'Open menu',
      'Copy selected keys',
      'Delete selected API keys',
    ]) {
      expect(screen.queryByRole('button', { name })).toBeNull()
    }
    expect(screen.getByRole('button', { name: 'Edit' })).toBeEnabled()
    fireEvent.click(screen.getByRole('button', { name: label }))
    await waitFor(() =>
      expect(put).toHaveBeenCalledWith('/api/token/?status_only=true', {
        id: 42,
        status: next,
      })
    )
    expect(post).not.toHaveBeenCalled()
  }
)
test('a historical same-name key keeps ordinary actions', () => {
  renderKeys([ordinary])
  expect(screen.queryByText('Agent')).toBeNull()
  for (const name of [
    'Open menu',
    'Copy selected keys',
    'Delete selected API keys',
  ]) {
    expect(screen.getByRole('button', { name })).toBeEnabled()
  }
})
test('chat skips the Agent key and fetches the ordinary key', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: { items: [agent, ordinary] } },
  })
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true, data: { key: 'example' } } })
  expect(await fetchActiveChatKey()).toBe('sk-example')
  expect(post).toHaveBeenCalledExactlyOnceWith('/api/token/43/key')
})
