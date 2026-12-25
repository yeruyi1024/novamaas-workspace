import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { AxiosError, type AxiosAdapter } from 'axios'
import { afterEach, expect, it } from 'vitest'

import { api } from '@/lib/api'

import { ChannelPricing } from '../channel-pricing'

const original = api.defaults.adapter
afterEach(() => {
  api.defaults.adapter = original
})

async function openPricing(adapter: AxiosAdapter) {
  api.defaults.adapter = adapter
  const client = new QueryClient({ defaultOptions: { queries: { gcTime: 0 } } })
  render(
    <QueryClientProvider client={client}>
      <ChannelPricing group='Agent_Path' />
    </QueryClientProvider>
  )
  const user = userEvent.setup()
  await user.click(screen.getByRole('button', { name: 'Manage channels' }))
  return user
}

it('keeps a draft through a concurrent change, saves the reviewed version and clears only on confirmation', async () => {
  let ratio: number | null = null
  let version = 0
  const writes: unknown[] = []
  const user = await openPricing(async (config) => {
    if (config.method === 'put') {
      const input = JSON.parse(config.data)
      writes.push(input)
      if (!version) {
        version = 1
        ratio = 0.9
        throw new AxiosError('conflict')
      }
      ratio = input.ratio
      version++
    }
    return {
      config,
      status: 200,
      statusText: 'OK',
      headers: {},
      data: {
        success: true,
        data: {
          group: 'Agent_Path',
          group_default: 1,
          write_enabled: true,
          total: 1,
          page_size: 20,
          items: [
            {
              channel_id: 12,
              status: 2,
              name: 'DeepSeek',
              source: ratio === null ? 'group' : 'channel',
              ratio,
              version,
            },
          ],
        },
      },
    }
  })
  const table = await screen.findByRole('table', { name: 'Channel Management' })
  const row = within(table).getByRole('row', { name: /DeepSeek/ })
  expect(
    within(table)
      .getAllByRole('columnheader')
      .map((th) => th.textContent)
  ).toEqual(['ID', 'Channel', 'Status', 'Source', 'Ratio', 'Actions'])
  expect(table).toHaveClass('max-md:block')
  expect(row).toHaveClass('max-md:grid')
  expect(within(row).getByText('Inherits group')).toBeVisible()
  expect(within(row).getByText('1.00×')).toBeVisible()
  expect(within(row).getByText('Disabled')).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Edit' }))
  const input = screen.getByRole('textbox', { name: 'Channel multiplier' })
  expect(input).toHaveFocus()
  expect(within(row).getByText('1.00×')).toBeVisible()
  for (const value of ['', '0', '-1', '0.1234567890123456789']) {
    fireEvent.change(input, { target: { value } })
    await user.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(input).toHaveAttribute('aria-invalid', 'true'))
  }
  expect(writes).toHaveLength(0)
  fireEvent.change(input, { target: { value: '0.61234567' } })
  await user.keyboard('{Enter}')
  expect(await screen.findByText('0.90×')).toBeVisible()
  expect(within(row).getByText('Channel price')).toBeVisible()
  expect(input).toHaveValue('0.61234567')
  expect(screen.getByRole('alert')).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Save' }))
  expect(await screen.findByText('0.61234567×')).toBeVisible()
  await user.click(
    await screen.findByRole('button', { name: 'Restore inheritance' })
  )
  const confirmation = screen
    .getByRole('button', { name: 'Confirm' })
    .closest('form')
  expect(confirmation).toHaveTextContent('0.61234567×')
  expect(confirmation).toHaveTextContent('1.00×')
  expect(writes).toHaveLength(2)
  await user.click(screen.getByRole('button', { name: /Confirm/ }))
  expect(await screen.findByText('Inherits group')).toBeVisible()
  expect(writes).toEqual(
    [0, 1, 2].map((v) => ({
      group: 'Agent_Path',
      version: v,
      ratio: v === 2 ? null : 0.61234567,
    }))
  )
})

it('distinguishes a failed list request from a group without channels', async () => {
  let failed = true
  const user = await openPricing(async (config) => {
    if (failed) throw new AxiosError('network')
    return {
      config,
      status: 200,
      statusText: 'OK',
      headers: {},
      data: {
        success: true,
        data: {
          group: 'Agent_Path',
          group_default: 1,
          total: 0,
          items: [],
          page_size: 20,
          write_enabled: false,
        },
      },
    }
  })
  expect(await screen.findByRole('alert')).toBeVisible()
  failed = false
  await user.click(screen.getByRole('button', { name: 'Retry' }))
  expect(await screen.findByText('No channels found')).toBeVisible()
  expect(screen.queryByRole('button', { name: 'Edit' })).toBeNull()
})
