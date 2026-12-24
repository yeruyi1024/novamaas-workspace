import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { useReactTable, getCoreRowModel } from '@tanstack/react-table'
import { render, screen } from '@testing-library/react'
import { it, expect } from 'vitest'

import { channelSchema, type Channel } from '../../types'
import { ChannelCard } from '../channel-card'
import { ChannelsProvider } from '../channels-provider'

function Card({ channel }: { channel: Channel }) {
  const table = useReactTable({
    data: [channel],
    columns: [],
    getCoreRowModel: getCoreRowModel(),
  })
  return <ChannelCard row={table.getRowModel().rows[0]} isSelected={false} />
}
it('shows the availability window on enabled cards even when the normal status badge is hidden', () => {
  const channel = channelSchema.parse({
    id: 1,
    type: 1,
    key: '',
    name: 'Kimi',
    status: 1,
    created_time: 0,
    test_time: 0,
    response_time: 0,
    balance_updated_time: 0,
    availability: {
      enabled: true,
      timezone: 'Asia/Shanghai',
      rules: [
        { start: '00:00', end: '24:00', weekdays: [0, 1, 2, 3, 4, 5, 6] },
      ],
    },
  })
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <Card channel={channel} />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  expect(screen.getByText('Available')).toBeVisible()
})
