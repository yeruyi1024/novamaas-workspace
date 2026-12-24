import { expect, it } from 'vitest'

import { getDisplayGroupRatio } from '../model-helpers'
import { formatGroupPrice, formatPrice } from '../price'

it('uses the same scheduled price for the group and the square without changing the configured ratio', () => {
  const group = { vip: 0.8, free: 0 }
  const base = {
    id: 1,
    model_name: 'kimi',
    quota_type: 0,
    model_ratio: 5,
    completion_ratio: 2,
    enable_groups: ['vip', 'free'],
    group_ratio: group,
  }
  const model = { ...base, timeMultiplier: 0.5 }
  expect(getDisplayGroupRatio(model, 'vip')).toBe(0.4)
  expect(getDisplayGroupRatio(model, 'free')).toBe(0)
  const expected = formatGroupPrice(base, 'vip', 'input', 'M', false, 1, 1, {
    vip: 0.4,
  })
  expect(formatPrice(model, 'input', 'M', false, 1, 1, 'vip')).toBe(expected)
  expect(formatGroupPrice(model, 'vip', 'input', 'M', false, 1, 1, group)).toBe(
    expected
  )
  expect(group.vip).toBe(0.8)
})
