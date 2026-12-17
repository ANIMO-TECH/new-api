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

import {
  CHANNEL_FORM_DEFAULT_VALUES,
  buildSettingJSON,
  channelFormSchema,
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
