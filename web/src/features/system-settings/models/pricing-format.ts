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
import Decimal from 'decimal.js'

// The wire format uses JSON numbers. Avoid arithmetic on rounded display
// strings, including when a price is too small for a fixed number of decimals.
export function formatPricingNumber(value: unknown): string {
  if (
    (typeof value !== 'string' && typeof value !== 'number') ||
    !String(value).trim() ||
    !Number.isFinite(Number(value))
  ) {
    return ''
  }
  return new Decimal(value).toFixed()
}

export function multiplyPrice(
  value: string | number,
  factor: string | number
): string {
  return new Decimal(value).times(factor).toFixed()
}

export function dividePrice(
  value: string | number,
  divisor: string | number
): string {
  return new Decimal(value).div(divisor).toSignificantDigits(17).toFixed()
}
