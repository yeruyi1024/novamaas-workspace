import { dividePrice, multiplyPrice } from './pricing-format'

export type PriceCurrency = 'USD' | 'CNY'
export type CNYPriceMap = Record<
  string,
  | { input_per_million: number; per_request?: never }
  | { per_request: number; input_per_million?: never }
>

export function validBasePrice(value?: string) {
  return (
    !!value?.trim() &&
    Number.isFinite(Number(value)) &&
    Number(value) >= 0 &&
    Number(value) <= 2147483647
  )
}

export type PriceView = { currency: PriceCurrency; rate: number }

// Projection only. Always start from the draft's denomination, never from
// a previously converted value. Empty fields and explicit zero stay distinct.
export function displayPrice(
  value: string,
  source: PriceCurrency,
  view?: PriceView
): string {
  if (!view || view.currency === source || value === '' || value === '.') {
    return value
  }
  if (!Number.isFinite(Number(value))) return ''
  return source === 'USD'
    ? multiplyPrice(value, view.rate)
    : dividePrice(value, view.rate)
}
