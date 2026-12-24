import { fireEvent, render, screen } from '@testing-library/react'
import { useState } from 'react'
import { expect, it } from 'vitest'

import type { WeeklySchedule } from '@/lib/weekly-schedule'

import { ScheduleEditor } from '../weekly-schedule'

function ChannelSchedule() {
  const [schedule, setSchedule] = useState<WeeklySchedule>()
  return <ScheduleEditor value={schedule} onChange={setSchedule} />
}
it('enables channel windows without a price and identifies overlapping entries', () => {
  render(<ChannelSchedule />)
  const toggle = screen.getByRole('switch', { name: 'Channel availability' })
  expect(toggle).not.toBeChecked()
  fireEvent.click(toggle)
  expect(screen.getByLabelText('Time zone')).toHaveValue('Asia/Shanghai')
  expect(screen.queryByLabelText('Multiplier')).toBeNull()
  const monday = screen.getByRole('button', { name: 'Mon' })
  fireEvent.click(monday)
  expect(monday).toHaveAttribute('aria-pressed', 'false')
  fireEvent.click(screen.getByRole('button', { name: /Add a time window/ }))
  expect(screen.getByRole('alert')).toHaveTextContent('Time windows overlap')
  fireEvent.change(screen.getAllByLabelText('Start Time')[1], {
    target: { value: '08:00' },
  })
  fireEvent.change(screen.getAllByLabelText('End Time')[1], {
    target: { value: '24:00' },
  })
  expect(screen.queryByRole('alert')).toBeNull()
  fireEvent.click(toggle)
  expect(screen.queryByLabelText('Start Time')).toBeNull()
  fireEvent.click(toggle)
  expect(screen.getAllByLabelText('End Time')[1]).toHaveValue('24:00')
})
