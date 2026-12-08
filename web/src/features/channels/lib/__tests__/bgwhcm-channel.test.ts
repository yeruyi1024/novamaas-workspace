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
import { describe, expect, test } from 'vitest'

import {
  BASE64_STAGING_CHANNEL_TYPES,
  CHANNEL_TYPE_BGWHCM,
  CHANNEL_TYPE_OPTIONS,
  CHANNEL_TYPE_WARNINGS,
  MODEL_FETCHABLE_TYPES,
} from '../../constants'
import {
  CHANNEL_FORM_DEFAULT_VALUES,
  transformChannelToFormDefaults,
  transformFormDataToCreatePayload,
  transformFormDataToUpdatePayload,
} from '../channel-form'
import { getChannelTypeConfig, getDefaultBaseUrl } from '../channel-type-config'
import { getChannelTypeIcon, getKeyPromptForType } from '../channel-utils'

describe('BGWHCM channel', () => {
  test('registers BGWHCM with static tiered Wan3.0 models and safe defaults', () => {
    expect(
      CHANNEL_TYPE_OPTIONS.find((item) => item.value === CHANNEL_TYPE_BGWHCM)
    ).toEqual({ value: CHANNEL_TYPE_BGWHCM, label: 'BGWHCM' })
    expect(getChannelTypeIcon(CHANNEL_TYPE_BGWHCM)).toBe('OpenAI')
    expect(getKeyPromptForType(CHANNEL_TYPE_BGWHCM)).toBe('BGWHCM API Key')
    expect(getDefaultBaseUrl(CHANNEL_TYPE_BGWHCM)).toBe(
      'https://www.bgwhcm.com'
    )
    expect(getChannelTypeConfig(CHANNEL_TYPE_BGWHCM).supportedModels).toEqual([
      'wan3.0-video-480p',
      'wan3.0-video-720p',
      'wan3.0-video-1080p',
    ])
    expect(getChannelTypeConfig(CHANNEL_TYPE_BGWHCM).hints?.baseUrl).toBe(
      'Default: https://www.bgwhcm.com'
    )
    expect(CHANNEL_TYPE_WARNINGS[CHANNEL_TYPE_BGWHCM]).toContain(
      'wan3.0-video-480p/720p/1080p'
    )
    expect(CHANNEL_TYPE_WARNINGS[CHANNEL_TYPE_BGWHCM]).toContain(
      'Base64 image staging (enabled by default)'
    )
    expect(CHANNEL_TYPE_WARNINGS[CHANNEL_TYPE_BGWHCM]).toContain(
      'reference audio, file, and link URLs'
    )
    expect(getChannelTypeConfig(CHANNEL_TYPE_BGWHCM).hints?.other).toBe(
      CHANNEL_TYPE_WARNINGS[CHANNEL_TYPE_BGWHCM]
    )
    expect(MODEL_FETCHABLE_TYPES.has(CHANNEL_TYPE_BGWHCM)).toBe(false)
    expect(BASE64_STAGING_CHANNEL_TYPES.has(CHANNEL_TYPE_BGWHCM)).toBe(true)
  })

  test('defaults Base64 staging to enabled when loading BGWHCM without base64_staging key', () => {
    for (const rawSettings of ['', '{}']) {
      const defaults = transformChannelToFormDefaults({
        id: 99,
        name: 'bgwhcm-wan3',
        type: CHANNEL_TYPE_BGWHCM,
        base_url: 'https://www.bgwhcm.com',
        key: '',
        models: 'wan3.0-video-720p',
        group: 'default',
        setting: '',
        settings: rawSettings,
        channel_info: {},
      } as unknown as Parameters<typeof transformChannelToFormDefaults>[0])

      expect(defaults.type).toBe(CHANNEL_TYPE_BGWHCM)
      expect(defaults.base_url).toBe('https://www.bgwhcm.com')
      expect(defaults.models).toBe('wan3.0-video-720p')
      expect(defaults.base64_staging_enabled).toBe(true)
      expect(defaults.base64_staging_models).toBe('')
    }
  })

  test('persists explicit enabled=false and round-trips Base64 staging settings for BGWHCM', () => {
    const created = transformFormDataToCreatePayload({
      ...CHANNEL_FORM_DEFAULT_VALUES,
      name: 'bgwhcm-wan3-staged',
      type: CHANNEL_TYPE_BGWHCM,
      base_url: 'https://www.bgwhcm.com',
      key: 'test-bgwhcm-key',
      models: 'wan3.0-video-480p,wan3.0-video-720p',
      group: ['default'],
      base64_staging_enabled: true,
      base64_staging_models:
        ' wan3.0-video-480p, wan3.0-video-480p , wan3.0-video-720p ',
    })

    const parsedSettings = JSON.parse(String(created.channel.settings))
    expect(parsedSettings.base64_staging).toEqual({
      enabled: true,
      storage_policy: 'relay_media_temp',
      models: ['wan3.0-video-480p', 'wan3.0-video-720p'],
    })
    expect(parsedSettings).not.toHaveProperty('return_task_id_compat')
    expect(parsedSettings).not.toHaveProperty('upstream_model_check')

    const defaults = transformChannelToFormDefaults({
      id: 100,
      name: 'bgwhcm-wan3-staged',
      type: CHANNEL_TYPE_BGWHCM,
      base_url: 'https://www.bgwhcm.com',
      key: '',
      models: 'wan3.0-video-480p,wan3.0-video-720p',
      group: 'default',
      setting: '',
      settings: String(created.channel.settings),
      channel_info: {},
    } as unknown as Parameters<typeof transformChannelToFormDefaults>[0])

    expect(defaults.base64_staging_enabled).toBe(true)
    expect(defaults.base64_staging_models).toBe(
      'wan3.0-video-480p,wan3.0-video-720p'
    )

    const allModelsCreated = transformFormDataToCreatePayload({
      ...defaults,
      base64_staging_models: '',
    })
    expect(
      JSON.parse(String(allModelsCreated.channel.settings)).base64_staging
    ).toEqual({
      enabled: true,
      storage_policy: 'relay_media_temp',
      models: [],
    })

    const disabledUpdate = transformFormDataToUpdatePayload(
      {
        ...defaults,
        base64_staging_enabled: false,
      },
      100
    )
    expect(
      JSON.parse(String(disabledUpdate.settings)).base64_staging
    ).toEqual({ enabled: false })

    const disabledDefaults = transformChannelToFormDefaults({
      id: 100,
      name: 'bgwhcm-wan3-staged',
      type: CHANNEL_TYPE_BGWHCM,
      base_url: 'https://www.bgwhcm.com',
      key: '',
      models: 'wan3.0-video-480p,wan3.0-video-720p',
      group: 'default',
      setting: '',
      settings: String(disabledUpdate.settings),
      channel_info: {},
    } as unknown as Parameters<typeof transformChannelToFormDefaults>[0])

    expect(disabledDefaults.base64_staging_enabled).toBe(false)
  })
})
