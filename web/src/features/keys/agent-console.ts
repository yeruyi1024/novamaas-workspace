import { api } from '@/lib/api'
import { formatQuotaWithCurrency } from '@/lib/currency'
import { quotaUnitsToDollars } from '@/lib/format'

import type { AgentSettings, ApiResponse } from './types'

export type Period = '7d' | '30d' | 'month'
export type Totals = { quota: number; tokens: number; calls: number }
export type Usage = {
  start: number
  end: number
  timezone: string
  updated_at: number
  total: Totals
  days: (Totals & { date: string; available: boolean })[]
  models: Record<string, Totals>
}
export type Overview = {
  wallet: number
  preference: string
  plans: {
    id: number
    title: string
    remaining: number
    unlimited: boolean
    expires: number
  }[]
  settings: AgentSettings | null
  initialized: boolean
  has_usage: boolean
  models: string[]
}

export async function readAgent<T>(path: string) {
  const { data } = await api.get<ApiResponse<T>>(`/api/agent/${path}`)
  if (!data.success || !data.data) throw new Error(data.message)
  return data.data
}

export function money(units: number) {
  const amount = Math.abs(quotaUnitsToDollars(units))
  return formatQuotaWithCurrency(units, {
    abbreviate: false,
    digitsSmall: amount < 0.001 ? 8 : 4,
  })
}

export function logLink(usage: Usage, model?: string) {
  const params = new URLSearchParams({
    source: 'agent',
    startTime: String(usage.start * 1000),
    endTime: String(usage.end * 1000),
  })
  if (model) params.set('model', model)
  return `/usage-logs/common?${params.toString()}`
}

export function rankModels(models: Usage['models'], metric: keyof Totals) {
  const entries = Object.entries(models)
    .map(([name, data]) => ({ name, value: data[metric] }))
    .sort((a, b) => b.value - a.value || a.name.localeCompare(b.name))
  const sum = entries.reduce((total, item) => total + item.value, 0)
  return {
    entries,
    sum,
    percent: sum > 0 && entries.every((item) => item.value >= 0),
  }
}
