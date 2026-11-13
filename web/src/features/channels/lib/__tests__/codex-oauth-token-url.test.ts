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
  channelFormSchema,
  transformChannelToFormDefaults,
  transformFormDataToCreatePayload,
  transformFormDataToUpdatePayload,
} from '../channel-form'

const form = {
  ...CHANNEL_FORM_DEFAULT_VALUES,
  type: 57,
  name: 'Codex image account',
  key: '{"access_token":"test-access","account_id":"test-account"}',
  models: 'gpt-image-app',
}
const endpoint = 'http://egress.example:8080/auth.openai.com/oauth/token'

const channel = channelSchema.parse({
  id: 42,
  type: 57,
  name: form.name,
  key: '',
  status: 1,
  created_time: 0,
  test_time: 0,
  response_time: 0,
  balance_updated_time: 0,
  channel_info: {},
})

describe('Codex OAuth token URL', () => {
  test('preserves a custom endpoint with a port and path on create, edit and reopen', () => {
    const parsed = channelFormSchema.parse({
      ...form,
      codex_oauth_token_url: `  ${endpoint}  `,
    })
    const created = transformFormDataToCreatePayload(parsed).channel
    const updated = transformFormDataToUpdatePayload(parsed, 42)
    assert.ok(created.setting)
    assert.ok(updated.setting)
    assert.equal(JSON.parse(created.setting).codex_oauth_token_url, endpoint)
    assert.equal(JSON.parse(updated.setting).codex_oauth_token_url, endpoint)
    assert.equal(
      transformChannelToFormDefaults({ ...channel, setting: updated.setting })
        .codex_oauth_token_url,
      endpoint
    )
  })

  test('blank or cleared endpoints keep the official default without an override', () => {
    for (const codex_oauth_token_url of [undefined, '', '  ']) {
      const parsed = channelFormSchema.parse({ ...form, codex_oauth_token_url })
      const updated = transformFormDataToUpdatePayload(parsed, 42)
      assert.ok(updated.setting)
      assert.equal(JSON.parse(updated.setting).codex_oauth_token_url, undefined)
    }
    assert.equal(
      transformChannelToFormDefaults(channel).codex_oauth_token_url,
      ''
    )
  })

  test('rejects relative addresses, invalid ports and credentials in the URL', () => {
    for (const codex_oauth_token_url of [
      '/oauth/token',
      'ftp://auth.example/oauth/token',
      'https://auth.example:0/oauth/token',
      'https://auth.example:65536/oauth/token',
      'https://user:pass@auth.example/oauth/token',
      'https://auth.example/oauth/token?secret=value',
      'https://auth.example/oauth/token#fragment',
    ]) {
      const result = channelFormSchema.safeParse({
        ...form,
        codex_oauth_token_url,
      })
      assert.equal(result.success, false, codex_oauth_token_url)
      if (!result.success) {
        assert.equal(
          result.error.issues.some(
            (issue) => issue.path[0] === 'codex_oauth_token_url'
          ),
          true
        )
      }
    }
  })

  test('switching to another channel type removes the hidden Codex override', () => {
    const parsed = channelFormSchema.parse({
      ...form,
      type: 1,
      key: 'test-key',
      codex_oauth_token_url: endpoint,
    })
    const updated = transformFormDataToUpdatePayload(parsed, 42)
    assert.ok(updated.setting)
    assert.equal(JSON.parse(updated.setting).codex_oauth_token_url, undefined)
  })
})
