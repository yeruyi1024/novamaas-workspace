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
