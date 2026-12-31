import { useTranslation } from 'react-i18next'

import { formatCnyPrice } from '@/lib/currency'

import { useMediaUnits } from '../lib/use-media-units'
import type { MediaPricing } from '../types'

export function MediaRates(props: { pricing: MediaPricing; exact?: boolean }) {
  const { t } = useTranslation()
  const units = useMediaUnits()
  const p = props.pricing
  const price = (raw: string) =>
    p.currency === 'CNY' && !props.exact ? formatCnyPrice(raw) : raw
  return (
    <div className='space-y-1 text-sm whitespace-normal tabular-nums'>
      <strong>
        {p.currency} · {units[p.mode]}
      </strong>
      {p.input != null && (
        <p>
          {t('Input')} {price(p.input)} · {t('Free inputs per request')}{' '}
          {p.free_inputs ?? 0}
        </p>
      )}
      {p.rates?.map((r) => {
        const flags = [
          r.resolution,
          r.layer && t('Layer'),
          r.hdr != null && (r.hdr ? 'HDR' : 'SDR'),
        ]
        if (r.audio != null) {
          flags.push(`${t('Audio')} ${r.audio ? t('Yes') : t('No')}`)
        }
        if (r.reference != null) {
          flags.push(
            `${t('Reference video')} ${r.reference ? t('Yes') : t('No')}`
          )
        }
        if (r.input != null) flags.push(`${t('Input')} ${price(r.input)}`)
        flags.push(
          (p.mode === 'io_seconds' ? t('Output') + ' ' : '') + price(r.price)
        )
        if (r.hdr_extra != null) {
          flags.push(
            `${t('HDR surcharge per output second')} ${price(r.hdr_extra)}`
          )
        }
        return (
          <p key={JSON.stringify(r)}>{flags.filter(Boolean).join(' · ')}</p>
        )
      })}
    </div>
  )
}
