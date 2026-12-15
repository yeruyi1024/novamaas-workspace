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
import { useTranslation } from 'react-i18next'

import {
  Field,
  FieldDescription,
  FieldGroup,
  FieldLabel,
} from '@/components/ui/field'
import {
  InputGroup,
  InputGroupAddon,
  InputGroupInput,
} from '@/components/ui/input-group'
import { Switch } from '@/components/ui/switch'
import {
  inferVideoResolutionTierFromModelName,
  VIDEO_RESOLUTION_TIERS,
  type VideoResolutionTier,
} from '@/features/pricing/lib/video-price'

import {
  getEffectiveAliasVideoRateDraft,
  numericDraftRegex,
  type VideoPricingDraft,
} from './model-pricing-core'

type VideoPricingEditorProps = {
  modelName: string
  draft: VideoPricingDraft
  errorMessage?: string
  onChange: (next: VideoPricingDraft) => void
}

function VideoRateRow(props: {
  symbol: string
  title: string
  description: string
  enabled: boolean
  showToggle?: boolean
  outputPrice: string
  inputVideoPrice: string
  onEnabledChange?: (checked: boolean) => void
  onOutputPriceChange: (value: string) => void
  onInputVideoPriceChange: (value: string) => void
}) {
  const { t } = useTranslation()
  const showToggle = props.showToggle ?? true

  return (
    <div className='bg-card flex flex-col gap-3 rounded-lg border p-3.5'>
      <div className='flex items-start justify-between gap-3'>
        <div className='min-w-0'>
          <div className='text-sm font-medium'>{props.title}</div>
          <p className='text-muted-foreground text-xs leading-5'>
            {props.description}
          </p>
        </div>
        {showToggle && props.onEnabledChange && (
          <Switch
            checked={props.enabled}
            onCheckedChange={props.onEnabledChange}
            aria-label={props.title}
          />
        )}
      </div>

      {props.enabled && (
        <div className='grid gap-3 sm:grid-cols-2'>
          <Field>
            <FieldLabel>{t('Output video price')}</FieldLabel>
            <InputGroup>
              <InputGroupAddon>{props.symbol}</InputGroupAddon>
              <InputGroupInput
                inputMode='decimal'
                placeholder='0.10'
                value={props.outputPrice}
                onChange={(event) => {
                  const value = event.target.value
                  if (numericDraftRegex.test(value)) {
                    props.onOutputPriceChange(value)
                  }
                }}
              />
              <InputGroupAddon align='inline-end'>
                / {t('sec')}
              </InputGroupAddon>
            </InputGroup>
          </Field>

          <Field>
            <FieldLabel>{t('Input reference video price')}</FieldLabel>
            <InputGroup>
              <InputGroupAddon>{props.symbol}</InputGroupAddon>
              <InputGroupInput
                inputMode='decimal'
                placeholder='0.04'
                value={props.inputVideoPrice}
                onChange={(event) => {
                  const value = event.target.value
                  if (numericDraftRegex.test(value)) {
                    props.onInputVideoPriceChange(value)
                  }
                }}
              />
              <InputGroupAddon align='inline-end'>
                / {t('sec')}
              </InputGroupAddon>
            </InputGroup>
          </Field>
        </div>
      )}
    </div>
  )
}

export function VideoPricingEditor(props: VideoPricingEditorProps) {
  const { t } = useTranslation()
  const aliasTier = inferVideoResolutionTierFromModelName(props.modelName)

  const handleResolutionToggle = (
    tier: VideoResolutionTier,
    checked: boolean
  ) => {
    const current = props.draft.resolutions[tier]
    props.onChange({
      ...props.draft,
      resolutions: {
        ...props.draft.resolutions,
        [tier]: {
          enabled: checked,
          outputPrice: checked ? current.outputPrice : '',
          inputVideoPrice: checked ? current.inputVideoPrice : '',
        },
      },
    })
  }

  const handleResolutionFieldChange = (
    tier: VideoResolutionTier,
    field: 'outputPrice' | 'inputVideoPrice',
    value: string
  ) => {
    const current = props.draft.resolutions[tier]
    props.onChange({
      ...props.draft,
      resolutions: {
        ...props.draft.resolutions,
        [tier]: {
          ...current,
          [field]: value,
        },
      },
    })
  }

  const handleAliasFieldChange = (
    tier: VideoResolutionTier,
    field: 'outputPrice' | 'inputVideoPrice',
    value: string
  ) => {
    const active = getEffectiveAliasVideoRateDraft(props.draft, tier)
    props.onChange({
      ...props.draft,
      useDefaultRate: false,
      defaultOutputPrice: '',
      defaultInputVideoPrice: '',
      resolutions: {
        ...props.draft.resolutions,
        [tier]: {
          enabled: true,
          outputPrice: field === 'outputPrice' ? value : active.outputPrice,
          inputVideoPrice:
            field === 'inputVideoPrice' ? value : active.inputVideoPrice,
        },
      },
    })
  }

  const handleDefaultToggle = (checked: boolean) => {
    props.onChange({
      ...props.draft,
      useDefaultRate: checked,
      defaultOutputPrice: checked ? props.draft.defaultOutputPrice : '',
      defaultInputVideoPrice: checked ? props.draft.defaultInputVideoPrice : '',
    })
  }

  const activeAliasRate = aliasTier
    ? getEffectiveAliasVideoRateDraft(props.draft, aliasTier)
    : null
  const hiddenLegacyTiers = aliasTier
    ? VIDEO_RESOLUTION_TIERS.filter(
        (tier) => tier !== aliasTier && props.draft.resolutions[tier].enabled
      )
    : []

  return (
    <FieldGroup className='gap-4'>
      <div className='bg-muted/20 rounded-lg border px-3.5 py-2.5'>
        <div className='text-sm font-medium'>
          {t('Per-second video pricing (output + input reference video)')}
        </div>
        <label className='mt-2 flex items-center gap-2 text-sm'>
          {t('Currency')}
          <select
            aria-label={t('Currency')}
            className='bg-background rounded-md border px-2 py-1'
            value={props.draft.currency ?? 'USD'}
            disabled={hiddenLegacyTiers.length > 0}
            onChange={(event) => {
              const currency = event.target.value === 'CNY' ? 'CNY' : 'USD'
              const resolutions = { ...props.draft.resolutions }
              for (const tier of VIDEO_RESOLUTION_TIERS) {
                resolutions[tier] = {
                  ...resolutions[tier],
                  outputPrice: '',
                  inputVideoPrice: '',
                }
              }
              props.onChange({
                ...props.draft,
                currency,
                resolutions,
                defaultOutputPrice: '',
                defaultInputVideoPrice: '',
              })
            }}
          >
            <option value='USD'>USD ($)</option>
            <option value='CNY'>CNY (¥)</option>
          </select>
        </label>
        <FieldDescription className='mt-1 text-xs leading-5'>
          {t(
            'Changing currency clears the draft rates. Enter the output and reference video prices per second in the selected currency.'
          )}
        </FieldDescription>
      </div>

      {props.errorMessage && (
        <p className='text-destructive text-xs font-medium'>
          {props.errorMessage}
        </p>
      )}

      {aliasTier && activeAliasRate ? (
        <div className='flex flex-col gap-3'>
          <VideoRateRow
            symbol={props.draft.currency === 'CNY' ? '¥' : '$'}
            title={aliasTier}
            description={t(
              'Applies when actual sent or delivered video resolution is {{resolution}}.',
              { resolution: aliasTier }
            )}
            enabled
            showToggle={false}
            outputPrice={activeAliasRate.outputPrice}
            inputVideoPrice={activeAliasRate.inputVideoPrice}
            onOutputPriceChange={(value) =>
              handleAliasFieldChange(aliasTier, 'outputPrice', value)
            }
            onInputVideoPriceChange={(value) =>
              handleAliasFieldChange(aliasTier, 'inputVideoPrice', value)
            }
          />

          {hiddenLegacyTiers.length > 0 && (
            <p className='text-muted-foreground px-0.5 text-xs leading-5'>
              {t(
                'Existing rates for other resolutions ({{resolutions}}) are kept unchanged to preserve compatibility.',
                { resolutions: hiddenLegacyTiers.join(', ') }
              )}
            </p>
          )}
        </div>
      ) : (
        <div className='flex flex-col gap-3'>
          {VIDEO_RESOLUTION_TIERS.map((tier) => {
            const item = props.draft.resolutions[tier]
            return (
              <VideoRateRow
                symbol={props.draft.currency === 'CNY' ? '¥' : '$'}
                key={tier}
                title={tier}
                description={t(
                  'Applies when actual sent or delivered video resolution is {{resolution}}.',
                  { resolution: tier }
                )}
                enabled={item.enabled}
                outputPrice={item.outputPrice}
                inputVideoPrice={item.inputVideoPrice}
                onEnabledChange={(checked) =>
                  handleResolutionToggle(tier, checked)
                }
                onOutputPriceChange={(value) =>
                  handleResolutionFieldChange(tier, 'outputPrice', value)
                }
                onInputVideoPriceChange={(value) =>
                  handleResolutionFieldChange(tier, 'inputVideoPrice', value)
                }
              />
            )
          })}

          <VideoRateRow
            symbol={props.draft.currency === 'CNY' ? '¥' : '$'}
            title={t('Default rate')}
            description={t(
              'Fallback rate for resolutions without an explicit tier above. For resolution-suffixed aliases (such as -480p), this rate only applies to that alias tier and never silently undercharges higher resolutions.'
            )}
            enabled={props.draft.useDefaultRate}
            outputPrice={props.draft.defaultOutputPrice}
            inputVideoPrice={props.draft.defaultInputVideoPrice}
            onEnabledChange={handleDefaultToggle}
            onOutputPriceChange={(value) =>
              props.onChange({ ...props.draft, defaultOutputPrice: value })
            }
            onInputVideoPriceChange={(value) =>
              props.onChange({ ...props.draft, defaultInputVideoPrice: value })
            }
          />
        </div>
      )}
    </FieldGroup>
  )
}
