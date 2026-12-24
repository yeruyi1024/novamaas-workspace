import { expect, it } from 'vitest'

import {
  CHANNEL_FORM_DEFAULT_VALUES,
  channelFormSchema,
  transformFormDataToCreatePayload,
  transformFormDataToUpdatePayload,
} from '../channel-form'

it('preserves a channel window on create and explicitly disables it on update', () => {
  const availability = {
    enabled: true,
    timezone: 'Asia/Shanghai',
    rules: [{ weekdays: [1], start: '18:00', end: '08:00' }],
  }
  const form = channelFormSchema.parse({
    ...CHANNEL_FORM_DEFAULT_VALUES,
    name: 'test',
    output_type: 'text',
    key: 'test',
    models: 'kimi',
    group: ['default'],
    availability,
  })
  expect(transformFormDataToCreatePayload(form).channel).toMatchObject({
    availability,
    output_type: 'text',
  })
  const disabled = { ...availability, enabled: false }
  expect(
    transformFormDataToUpdatePayload({ ...form, availability: disabled }, 7)
  ).toMatchObject({ availability: disabled, output_type: 'text' })
  expect(
    channelFormSchema.safeParse({
      ...form,
      availability: { ...availability, rules: [] },
    }).success
  ).toBe(false)
})
