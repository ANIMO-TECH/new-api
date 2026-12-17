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
import assert from 'node:assert/strict'
import { test } from 'node:test'

import { channelSchema } from '../../types'

import {
  CHANNEL_FORM_DEFAULT_VALUES,
  buildSettingJSON,
  channelFormSchema,
  transformChannelToFormDefaults,
  transformFormDataToCreatePayload,
  transformFormDataToUpdatePayload,
} from '../channel-form'

const affinity = {
  enabled: true,
  key_source: 'request_header' as const,
  key_name: 'Session-Id',
  ttl_seconds: 120,
}
const requestOverrideRules = [{ model_regex: ['^agent-advoo$'] }]
const form = {
  ...CHANNEL_FORM_DEFAULT_VALUES,
  name: 'Affinity test channel',
  key: 'fixture',
  models: 'agent-advoo',
  setting: JSON.stringify({
    channel_affinity: affinity,
    affinity_retry_count: 2,
    request_override_rules: requestOverrideRules,
  }),
}

test('turning affinity off discards invalid hidden drafts and preserves saved settings', () => {
  const parsed = channelFormSchema.parse({
    ...form,
    channel_affinity: { ...affinity, enabled: false, ttl_seconds: 0 },
    affinity_retry_count: 11,
  })
  const saved = JSON.parse(buildSettingJSON(parsed))
  assert.deepEqual(saved.channel_affinity, { ...affinity, enabled: false })
  assert.equal(saved.affinity_retry_count, 2)
  assert.deepEqual(saved.request_override_rules, requestOverrideRules)
})

test('turning affinity on requires a session field and a positive duration', () => {
  const result = channelFormSchema.safeParse({
    ...form,
    channel_affinity: { ...affinity, key_name: '', ttl_seconds: 0 },
  })
  assert.equal(result.success, false)
  if (result.success) return
  assert.deepEqual(
    result.error.issues.map((issue) => issue.path.join('.')),
    ['channel_affinity.key_name', 'channel_affinity.ttl_seconds']
  )
})

test('saves and reloads a non-divisor upstream window with channel affinity disabled', () => {
  const configured = channelFormSchema.parse({
    ...form,
    upstream_affinity_key_window_minutes: 70,
  })
  const created = transformFormDataToCreatePayload(configured).channel
  const stored = channelSchema.parse({
    ...created,
    id: 42,
    status: 1,
    created_time: 0,
    test_time: 0,
    response_time: 0,
    balance_updated_time: 0,
    other: '',
    remark: '',
  })
  const edited = transformChannelToFormDefaults(stored)

  assert.equal(edited.upstream_affinity_key_window_minutes, 70)
  assert.equal(edited.channel_affinity?.enabled, false)

  const update = transformFormDataToUpdatePayload(
    { ...edited, upstream_affinity_key_window_minutes: 0 },
    stored.id
  )
  const updatedSettings = JSON.parse(update.setting ?? '{}')
  assert.equal(updatedSettings.upstream_affinity_key_window_minutes, undefined)
  assert.equal(updatedSettings.channel_affinity.enabled, false)
})

test('rejects negative and fractional upstream affinity windows', () => {
  for (const minutes of [-1, 1.5]) {
    const result = channelFormSchema.safeParse({
      ...form,
      upstream_affinity_key_window_minutes: minutes,
    })
    assert.equal(result.success, false)
    if (!result.success) {
      assert.deepEqual(result.error.issues[0].path, [
        'upstream_affinity_key_window_minutes',
      ])
    }
  }
})
