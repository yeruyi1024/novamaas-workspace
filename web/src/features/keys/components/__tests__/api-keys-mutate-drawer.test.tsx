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
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, test, vi } from 'vitest'

const { toast } = await import('sonner')
const { useSystemConfigStore } = await import('@/stores/system-config-store')
const { createInstance } = await import('i18next')
const { I18nextProvider, initReactI18next } = await import('react-i18next')
const { QueryClient, QueryClientProvider } =
  await import('@tanstack/react-query')
const { api } = await import('@/lib/api')
const { ApiKeysProvider } = await import('../api-keys-provider')
const { ApiKeysMutateDrawer } = await import('../api-keys-mutate-drawer')

const { apiKeySchema } = await import('../../types')
const agent = {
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
}
const i18n = createInstance()
await i18n.use(initReactI18next).init({
  lng: 'en',
  resources: { en: { translation: {} } },
})

type ApiMethod = (url: string, data?: unknown) => Promise<{ data: unknown }>
type MockableApi = {
  get: ApiMethod
  post: ApiMethod
  put: ApiMethod
}
type RenderedDrawer = {
  queryClient: InstanceType<typeof QueryClient>
}

const apiClient = api as unknown as MockableApi
const originalGet = apiClient.get
const originalPut = apiClient.put
const originalPost = apiClient.post
let renderedDrawer: RenderedDrawer | null = null

function installApiFixtures(createdPayloads: Array<Record<string, unknown>>) {
  apiClient.get = async (url) => {
    switch (url) {
      case '/api/token/42':
        return { data: { success: true, data: agent } }
      case '/api/status':
        return { data: { data: { default_use_auto_group: true } } }
      case '/api/user/models':
        return { data: { success: true, data: [] } }
      case '/api/user/self/groups':
        return {
          data: {
            success: true,
            data: {
              auto: { desc: 'Automatic routing', ratio: 'auto' },
              default: { desc: 'Standard access', ratio: 1 },
              vip: { desc: 'Priority access', ratio: 2 },
            },
          },
        }
      case '/api/token/auto-groups':
        return {
          data: {
            success: true,
            data: { groups: ['vip', 'default'], max_count: 3 },
          },
        }
      default:
        throw new Error(`Unexpected GET ${url}`)
    }
  }
  apiClient.post = async (url, data) => {
    expect(url).toBe('/api/token/')
    expect(data && typeof data === 'object').toBeTruthy()
    createdPayloads.push(data as Record<string, unknown>)
    return { data: { success: true, data: {} } }
  }
}

async function renderDrawer(
  currentRow?: ReturnType<typeof apiKeySchema.parse>
): Promise<void> {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  const freshAt = Date.now() + 60_000
  queryClient.setQueryData(
    ['status'],
    { default_use_auto_group: true },
    { updatedAt: freshAt }
  )
  queryClient.setQueryData(
    ['user-models'],
    { success: true, data: [] },
    { updatedAt: freshAt }
  )
  queryClient.setQueryData(
    ['user-groups'],
    {
      success: true,
      data: {
        auto: { desc: 'Automatic routing', ratio: 'auto' },
        default: { desc: 'Standard access', ratio: 1 },
        vip: { desc: 'Priority access', ratio: 2 },
      },
    },
    { updatedAt: freshAt }
  )
  queryClient.setQueryData(
    ['token-auto-groups'],
    {
      success: true,
      data: { groups: ['vip', 'default'], max_count: 3 },
    },
    { updatedAt: freshAt }
  )
  renderedDrawer = { queryClient }

  render(
    <QueryClientProvider client={queryClient}>
      <I18nextProvider i18n={i18n}>
        <ApiKeysProvider>
          <ApiKeysMutateDrawer
            currentRow={currentRow}
            open
            onOpenChange={() => undefined}
          />
        </ApiKeysProvider>
      </I18nextProvider>
    </QueryClientProvider>
  )
  await waitFor(
    () => {
      const saveButton = findButton('Save changes', false)
      expect(saveButton).toBeEnabled()
    },
    { timeout: 1500 }
  )
}

function findButton(text: string, required: true): HTMLButtonElement
function findButton(text: string, required: false): HTMLButtonElement | null
function findButton(text: string, required = true): HTMLButtonElement | null {
  const button = screen
    .queryAllByRole<HTMLButtonElement>('button')
    .find((candidate) => candidate.textContent?.includes(text))
  if (required && !button) {
    throw new Error(`Expected button containing "${text}"`)
  }
  return button ?? null
}

function getControlByLabel(labelText: 'Name' | 'Quantity'): HTMLInputElement
function getControlByLabel(labelText: 'Group'): HTMLButtonElement
function getControlByLabel(labelText: 'Auto group order'): HTMLElement
function getControlByLabel(labelText: string): HTMLElement {
  const label = [...document.querySelectorAll<HTMLLabelElement>('label')].find(
    (candidate) => candidate.textContent?.trim() === labelText
  )
  if (!label) {
    throw new Error(`Expected label "${labelText}"`)
  }

  const control =
    label.control ??
    label
      .closest('[data-slot="form-item"]')
      ?.querySelector<HTMLElement>(
        '[data-slot="form-control"], input, textarea, button[role="combobox"], [role="group"]'
      )
  if (!control) {
    throw new Error(`Expected control for label "${labelText}"`)
  }
  return control
}

function changeInput(input: HTMLInputElement, value: string): void {
  fireEvent.input(input, { target: { value } })
}

function selectComboboxOption(
  trigger: HTMLButtonElement,
  optionDescription: string
): void {
  fireEvent.click(trigger)
  const option = [
    ...document.querySelectorAll<HTMLElement>('[data-slot="command-item"]'),
  ].find((candidate) => candidate.textContent?.includes(optionDescription))
  if (!option) {
    throw new Error(`Expected option containing "${optionDescription}"`)
  }
  fireEvent.click(option)
}

afterEach(() => {
  vi.restoreAllMocks()
  apiClient.get = originalGet
  apiClient.put = originalPut
  apiClient.post = originalPost
  localStorage.clear()
  if (renderedDrawer) {
    renderedDrawer.queryClient.clear()
    renderedDrawer = null
  }
})

describe('API keys mutate drawer Auto group integration', () => {
  test('inherits the root Auto order and sends an empty override for every batch-created key', async () => {
    const createdPayloads: Array<Record<string, unknown>> = []
    installApiFixtures(createdPayloads)
    await renderDrawer()

    const groupTrigger = getControlByLabel('Group')
    expect(groupTrigger.textContent?.includes('auto')).toBe(true)
    expect(
      document.body.textContent?.includes(
        'Using the complete global Auto order (2 groups)'
      )
    ).toBe(true)
    expect(
      [
        ...document.querySelectorAll('[data-slot="global-auto-order-name"]'),
      ].map((item) => item.textContent)
    ).toEqual(['vip', 'default'])
    expect(findButton('Restore global Auto', true).disabled).toBe(true)

    changeInput(getControlByLabel('Name'), 'batch')
    changeInput(getControlByLabel('Quantity'), '2')
    fireEvent.click(findButton('Save changes', true))
    await waitFor(() => expect(createdPayloads).toHaveLength(2))

    expect(createdPayloads.length).toBe(2)
    expect(createdPayloads[0]?.name).toBe('batch')
    for (const payload of createdPayloads) {
      expect(payload.group).toBe('auto')
      expect(payload.auto_groups).toEqual([])
      expect(payload.cross_group_retry).toBe(true)
    }
  })

  test('preserves an unsaved custom order and mode after Auto to ordinary to Auto changes', async () => {
    const createdPayloads: Array<Record<string, unknown>> = []
    installApiFixtures(createdPayloads)
    await renderDrawer()

    const autoOrderControl = getControlByLabel('Auto group order')
    const addGroupTrigger = autoOrderControl.querySelector<HTMLButtonElement>(
      'button[role="combobox"]'
    )
    if (!addGroupTrigger) {
      throw new Error('Expected Auto group order combobox')
    }
    selectComboboxOption(addGroupTrigger, 'Priority access')

    expect(
      document.querySelector('button[aria-label="Remove vip"]')
    ).toBeTruthy()
    expect(document.body.textContent?.includes('1 / 3 groups selected')).toBe(
      true
    )
    expect(findButton('Restore global Auto', true).disabled).toBe(false)

    const groupTrigger = getControlByLabel('Group')
    selectComboboxOption(groupTrigger, 'Standard access')
    expect(document.querySelector('button[aria-label="Remove vip"]')).toBe(null)
    selectComboboxOption(groupTrigger, 'Automatic routing')

    expect(
      document.querySelector('button[aria-label="Remove vip"]')
    ).toBeTruthy()
    expect(document.body.textContent?.includes('1 / 3 groups selected')).toBe(
      true
    )
    expect(findButton('Restore global Auto', true).disabled).toBe(false)

    changeInput(getControlByLabel('Name'), 'custom')
    fireEvent.click(findButton('Save changes', true))
    await waitFor(() => expect(createdPayloads).toHaveLength(1))
    expect(createdPayloads[0]?.auto_groups).toEqual(['vip'])
  })
})

test('reserves the Agent name regardless of case and surrounding spaces', async () => {
  const created: Record<string, unknown>[] = []
  installApiFixtures(created)
  await renderDrawer()
  changeInput(getControlByLabel('Name'), ' NovaPath ')
  fireEvent.click(findButton('Save changes', true))
  expect(
    await screen.findByText('This name is reserved for novapath.')
  ).toBeVisible()
  expect(created).toHaveLength(0)
})
test('keeps the Agent name read-only when saving settings', async () => {
  installApiFixtures([])
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  await renderDrawer(apiKeySchema.parse(agent))
  expect(getControlByLabel('Name')).toHaveAttribute('readonly')
  expect(screen.getByText('Agent')).toBeVisible()
  fireEvent.click(findButton('Save changes', true))
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith(
      '/api/token/',
      expect.objectContaining({ id: 42, name: 'novapath' })
    )
  )
  expect(put.mock.calls[0][1]).not.toHaveProperty('system_type')
})

async function renderAgentPage(openEditor = true) {
  const requests: string[] = []
  const get = apiClient.get
  apiClient.get = async (url) => {
    requests.push(url)
    if (url === '/api/agent/overview') {
      return {
        data: {
          success: true,
          data: {
            wallet: 500000,
            plans: [],
            initialized: false,
            models: [],
            settings: null,
          },
        },
      }
    }
    if (url.startsWith('/api/agent/usage')) {
      return {
        data: {
          success: true,
          data: {
            days: [
              {
                date: '2026-12-20',
                available: true,
                quota: 0,
                calls: 0,
                tokens: 0,
              },
            ],
            total: { quota: 0, tokens: 0, calls: 0 },
            models: {},
          },
        },
      }
    }
    return get(url)
  }
  vi.spyOn(window, 'confirm').mockReturnValue(true)
  const { AgentSettingsPage } = await import('../../agent-settings')
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  renderedDrawer = { queryClient }
  render(
    <QueryClientProvider client={queryClient}>
      <I18nextProvider i18n={i18n}>
        <AgentSettingsPage />
      </I18nextProvider>
    </QueryClientProvider>
  )
  expect(
    await screen.findByText('Get started with NovaPath Agent')
  ).toBeVisible()
  expect(screen.queryByRole('button', { name: 'Save changes' })).toBeNull()
  expect(document.title).toBe('My Agent · NovaPath')
  if (openEditor) {
    fireEvent.click(screen.getByRole('button', { name: 'Usage settings' }))
  }
  return requests
}

test('the device placeholder neither loads sessions nor offers sign-out actions', async () => {
  installApiFixtures([])
  const requests = await renderAgentPage(false)
  const devices = screen.getByRole('region', { name: 'Login devices' })
  expect(devices).toHaveTextContent('Device management is not available yet.')
  expect(devices.querySelector('button, a')).toBeNull()
  expect(requests).not.toContain('/api/user/sessions')
})

test('Agent settings saves a disabled key without resending the live balance or identity', async () => {
  installApiFixtures([])
  const success = vi.spyOn(toast, 'success')
  const saved: unknown[] = []
  apiClient.post = async (url) => {
    expect(url).toBe('/api/agent/settings/ensure')
    return {
      data: {
        success: true,
        data: {
          ...agent,
          group: '',
          unlimited_quota: false,
          remain_quota: 500000,
        },
      },
    }
  }
  apiClient.put = async (url, data) => {
    expect(url).toBe('/api/agent/settings')
    saved.push(data)
    return { data: { success: true, data: { ...agent, status: 2 } } }
  }
  await renderAgentPage()
  const button = await screen.findByRole('button', { name: 'Save changes' })
  await waitFor(() => expect(button).toBeEnabled())
  expect(
    screen.getByRole('heading', { name: /Basic Information.*novapath/ })
  ).toBeVisible()
  expect(screen.queryByRole('textbox', { name: 'Name' })).toBeNull()
  fireEvent.click(screen.getByRole('switch', { name: 'Agent access' }))
  fireEvent.click(button)
  await waitFor(() => expect(saved).toHaveLength(1))
  await waitFor(() =>
    expect(success).toHaveBeenCalledWith('Agent settings saved')
  )
  expect(saved[0]).toEqual({
    status: 2,
    group: '',
    expired_time: -1,
    unlimited_quota: false,
    auto_groups: [],
    cross_group_retry: false,
    allow_ips: '',
    model_limits: '',
  })
})

test('Agent settings offers retry after a failed first load and preserves a disabled key', async () => {
  installApiFixtures([])
  apiClient.post = async () => ({ data: { success: false } })
  await renderAgentPage()
  const retry = await screen.findByRole('button', { name: 'Retry' })
  expect(screen.queryByRole('button', { name: 'Save changes' })).toBeNull()
  apiClient.post = async () => ({
    data: { success: true, data: { ...agent, status: 2 } },
  })
  fireEvent.click(retry)
  expect(
    await screen.findByRole('switch', { name: 'Agent access' })
  ).not.toBeChecked()
})

test('editing a finite Agent quota sends the new balance in internal units', async () => {
  installApiFixtures([])
  const saved: unknown[] = []
  apiClient.post = async () => ({
    data: {
      success: true,
      data: { ...agent, unlimited_quota: false, remain_quota: 500000 },
    },
  })
  apiClient.put = async (_url, data) => {
    saved.push(data)
    return {
      data: {
        success: true,
        data: { ...agent, unlimited_quota: false, remain_quota: 1000000 },
      },
    }
  }
  await renderAgentPage()
  const quota = await screen.findByRole('spinbutton', { name: /Quota/ })
  fireEvent.change(quota, { target: { value: '2' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save changes' }))
  await waitFor(() =>
    expect(saved).toEqual([expect.objectContaining({ remain_quota: 1000000 })])
  )
})

test('Agent settings shows model and IP restrictions in the settings sheet', async () => {
  installApiFixtures([])
  apiClient.post = async () => ({ data: { success: true, data: agent } })
  await renderAgentPage()
  expect(
    await screen.findByRole('heading', { name: 'Access control' })
  ).toBeVisible()
  expect(screen.getByText('Model Limits')).toBeVisible()
  expect(screen.getByRole('textbox', { name: /IP Whitelist/ })).toBeVisible()
  expect(screen.queryByRole('button', { name: /Advanced Settings/ })).toBeNull()
})

test('ordinary key drawer keeps access restrictions collapsed until expanded', async () => {
  installApiFixtures([])
  await renderDrawer()
  const toggle = screen.getByRole('button', { name: /Advanced Settings/ })
  expect(toggle).toHaveAttribute('aria-expanded', 'false')
  fireEvent.click(toggle)
  expect(toggle).toHaveAttribute('aria-expanded', 'true')
  expect(
    await screen.findByRole('textbox', { name: /IP Whitelist/ })
  ).toBeVisible()
})

test('Agent settings rounds CNY on load and after saving without overwriting unedited quota', async (context) => {
  const original = useSystemConfigStore.getState().config
  context.onTestFinished(() =>
    useSystemConfigStore.getState().setConfig(original)
  )
  installApiFixtures([])
  const get = apiClient.get
  apiClient.get = async (url) =>
    url === '/api/status'
      ? {
          data: {
            data: {
              quota_display_type: 'CNY',
              quota_per_unit: 500000,
              usd_exchange_rate: 7,
            },
          },
        }
      : get(url)
  const settings = { ...agent, unlimited_quota: false, remain_quota: 71429 }
  apiClient.post = async () => ({ data: { success: true, data: settings } })
  const updates: unknown[] = []
  apiClient.put = async (_url, data) => {
    updates.push(data)
    return {
      data: { success: true, data: { ...settings, remain_quota: 35714 } },
    }
  }
  await renderAgentPage()
  const input = await screen.findByRole('spinbutton', { name: 'Quota (CNY)' })
  await waitFor(() => expect(input).toHaveValue(1))
  fireEvent.click(screen.getByRole('switch', { name: 'Agent access' }))
  fireEvent.click(screen.getByRole('button', { name: 'Save changes' }))
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  apiClient.post = async () => ({
    data: { success: true, data: { ...settings, remain_quota: 35714 } },
  })
  fireEvent.click(screen.getByRole('button', { name: 'Usage settings' }))
  await waitFor(() =>
    expect(screen.getByRole('spinbutton', { name: 'Quota (CNY)' })).toHaveValue(
      0.5
    )
  )
  expect(updates).toHaveLength(1)
  expect(updates[0]).not.toHaveProperty('remain_quota')
})
