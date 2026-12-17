/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.
*/
import assert from 'node:assert/strict'
import { describe, test } from 'node:test'

import { channelSchema } from '../../types'
import {
  CHANNEL_FORM_DEFAULT_VALUES,
  DEFAULT_CHANNEL_HEALTH_POLICY,
  buildSettingJSON,
  channelFormSchema,
  transformChannelToFormDefaults,
  transformFormDataToCreatePayload,
  transformFormDataToUpdatePayload,
} from '../channel-form'

const form = {
  ...CHANNEL_FORM_DEFAULT_VALUES,
  name: 'Image channel',
  key: 'secret',
  models: 'gpt-image-2',
  test_model: 'gpt-image-2',
  test_endpoint_type: 'image-generation' as const,
  test_request_body: JSON.stringify({
    prompt: 'blue square',
    quality: 'low',
    n: 1,
  }),
}

describe('Advoo custom channel test request', () => {
  test('validates and preserves endpoint and body in create and update payloads', () => {
    const parsed = channelFormSchema.parse(form)
    const created = transformFormDataToCreatePayload(parsed).channel
    const updated = transformFormDataToUpdatePayload(parsed, 42)

    assert.equal(created.test_endpoint_type, 'image-generation')
    assert.equal(created.test_request_body, form.test_request_body)
    assert.equal(updated.test_endpoint_type, 'image-generation')
    assert.equal(updated.test_request_body, form.test_request_body)
  })

  test('serializes automatic endpoint as an explicit clear on update', () => {
    const parsed = channelFormSchema.parse({
      ...form,
      test_endpoint_type: 'auto',
      test_request_body: '',
    })
    const updated = transformFormDataToUpdatePayload(parsed, 42)
    assert.equal(updated.test_endpoint_type, '')
    assert.equal(updated.test_request_body, '')
  })

  test('rejects arrays and bodies larger than 64 KiB', () => {
    assert.equal(
      channelFormSchema.safeParse({ ...form, test_request_body: '[]' }).success,
      false
    )
    assert.equal(
      channelFormSchema.safeParse({
        ...form,
        test_request_body: JSON.stringify({ value: 'x'.repeat(65536) }),
      }).success,
      false
    )
  })
})

describe('Per-channel Responses compatibility', () => {
  test('restores a saved selection and only submits advertised models', () => {
    const original = transformFormDataToCreatePayload(form).channel
    const editing = transformChannelToFormDefaults(
      channelSchema.parse({
        ...original,
        id: 42,
        status: 1,
        created_time: 0,
        test_time: 0,
        response_time: 0,
        other: '',
        remark: '',
        balance_updated_time: 0,
        models: 'agent-advoo,other',
        setting: JSON.stringify({
          chat_completions_to_responses: {
            mode: 'selected',
            models: ['agent-advoo', 'removed-model'],
          },
        }),
      })
    )

    assert.equal(editing.chat_to_responses_mode, 'selected')
    assert.deepEqual(
      JSON.parse(buildSettingJSON(editing)).chat_completions_to_responses,
      {
        mode: 'selected',
        models: ['agent-advoo'],
      }
    )
  })

  test('all models needs no selection and off removes the channel setting', () => {
    const all = JSON.parse(
      buildSettingJSON({ ...form, chat_to_responses_mode: 'all' })
    )
    const off = JSON.parse(
      buildSettingJSON({ ...form, chat_to_responses_mode: 'off' })
    )
    assert.deepEqual(all.chat_completions_to_responses, { mode: 'all' })
    assert.equal(off.chat_completions_to_responses, undefined)
    assert.equal(
      channelFormSchema.safeParse({
        ...form,
        chat_to_responses_mode: 'selected',
        chat_to_responses_models: [],
      }).success,
      false
    )
  })
})

describe('Channel health policy', () => {
  test('saves per-channel health and recovery settings and recognizes legacy channels', () => {
    const policy = {
      ...DEFAULT_CHANNEL_HEALTH_POLICY,
      recovery_schedule_formula: 'caseWhen(failedRounds >= 5, 0, 60 + 30 * failedRounds)',
      recovery_checks: 3,
    }
    const { ignored_status_code_input: defaultIgnoredCodes, ...savedPolicy } = policy
    const setting = buildSettingJSON({ ...form, health_policy: policy })
    const channel = channelSchema.parse({
      ...transformFormDataToCreatePayload(form).channel,
      id: 42,
      status: 1,
      created_time: 0,
      test_time: 0,
      response_time: 0,
      balance_updated_time: 0,
      other: '',
      remark: '',
      setting,
    })
    const editing = transformChannelToFormDefaults(channel)
    assert.deepEqual(editing.health_policy, policy)
    assert.deepEqual(JSON.parse(buildSettingJSON(editing)).health_policy, savedPolicy)
    assert.equal(channelFormSchema.safeParse(editing).success, true)
    assert.equal(defaultIgnoredCodes, '400, 422')
    for (const [input, stored, displayed] of [
      ['', [], ''],
      ['422, 503，422', [422, 503], '422, 503'],
    ] as const) {
      const updated = { ...editing, health_policy: { ...policy, ignored_status_code_input: input } }
      assert.equal(channelFormSchema.safeParse(updated).success, true)
      const setting = buildSettingJSON(updated)
      assert.deepEqual(JSON.parse(setting).health_policy.ignored_status_codes, stored)
      assert.equal(transformChannelToFormDefaults({ ...channel, setting }).health_policy?.ignored_status_code_input, displayed)
    }
    assert.equal(channelFormSchema.safeParse({
      ...editing,
      health_policy: { ...policy, ignored_status_code_input: '400, 600' },
    }).success, false)
    const legacyPolicy = {
      ...savedPolicy,
      recovery_schedule_formula: undefined,
      recovery_delay_seconds: 45,
      recovery_backoff_multiplier: 1.5,
      recovery_max_attempts: 3,
      recovery_backoff_formula: 'initialDelay + 30 * failedRounds',
    }
    const legacySetting = JSON.stringify({ health_policy: legacyPolicy })
    const legacy = transformChannelToFormDefaults({
      ...channel,
      setting: legacySetting,
    })
    assert.match(legacy.health_policy?.recovery_schedule_formula ?? '', /failedRounds == 0, 45,/)
    assert.match(legacy.health_policy?.recovery_schedule_formula ?? '', /failedRounds >= 3, 0,/)
    assert.deepEqual(JSON.parse(buildSettingJSON(legacy)).health_policy, JSON.parse(legacySetting).health_policy)
    const changed = { ...policy, recovery_schedule_formula: '0' }
    assert.deepEqual(JSON.parse(buildSettingJSON({ ...legacy, health_policy: changed })).health_policy, {
      ...savedPolicy,
      recovery_schedule_formula: '0',
    })
    assert.equal(transformChannelToFormDefaults({ ...channel, setting: '{}' }).health_policy, undefined)
  })
})

describe('Channel affinity settings', () => {
  const activeAffinity = {
    enabled: true,
    key_source: 'request_header' as const,
    key_name: 'Session-Id',
    ttl_seconds: 120,
  }


  test('preserves a legacy opt-out for existing channel settings', () => {
    const setting = buildSettingJSON({ ...form, disable_channel_affinity: true })
    const channel = channelSchema.parse({
      ...transformFormDataToCreatePayload(form).channel,
      id: 42,
      status: 1,
      created_time: 0,
      test_time: 0,
      response_time: 0,
      balance_updated_time: 0,
      other: '',
      remark: '',
      setting,
    })
    const editing = transformChannelToFormDefaults(channel)

    assert.equal(editing.disable_channel_affinity, true)
    assert.equal(
      JSON.parse(transformFormDataToUpdatePayload(editing, 42).setting || '{}')
        .disable_channel_affinity,
      true
    )
    assert.equal(
      JSON.parse(buildSettingJSON({ ...editing, disable_channel_affinity: false }))
        .disable_channel_affinity,
      undefined
    )
  })

  test('uses one for an omitted count and preserves an explicit zero', () => {
    const original = transformFormDataToCreatePayload(form).channel
    const channel = channelSchema.parse({
      ...original,
      id: 42,
      status: 1,
      created_time: 0,
      test_time: 0,
      response_time: 0,
      other: '',
      remark: '',
      balance_updated_time: 0,
      setting: JSON.stringify({ affinity_retry_count: 2 }),
    })
    const editing = transformChannelToFormDefaults(channel)

    assert.equal(editing.affinity_retry_count, 2)
    assert.equal(
      JSON.parse(transformFormDataToUpdatePayload(editing, 42).setting || '{}')
        .affinity_retry_count,
      2
    )
    const disabled = buildSettingJSON({
      ...editing,
      channel_affinity: activeAffinity,
      affinity_retry_count: 0,
    })
    assert.equal(JSON.parse(disabled).affinity_retry_count, 0)
    assert.equal(
      transformChannelToFormDefaults({ ...channel, setting: disabled })
        .affinity_retry_count,
      0
    )

    const legacy = transformChannelToFormDefaults({ ...channel, setting: '{}' })
    assert.equal(legacy.affinity_retry_count, 1)
    assert.equal(
      JSON.parse(buildSettingJSON(legacy)).affinity_retry_count,
      undefined
    )
  })

  test('rejects negative, fractional, and out-of-range counts', () => {
    for (const count of [-1, 0.5, 11]) {
      assert.equal(
        channelFormSchema.safeParse({ ...form, channel_affinity: activeAffinity, affinity_retry_count: count })
          .success,
        false
      )
    }
  })
})
