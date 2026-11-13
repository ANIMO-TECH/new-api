/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.
*/
import assert from 'node:assert/strict'
import { afterEach, test } from 'node:test'

import {
  parseCodexDeviceCredential,
  pollCodexDeviceLogin,
  startCodexDeviceLogin,
} from '../codex-device-auth'

const originalFetch = globalThis.fetch
afterEach(() => {
  globalThis.fetch = originalFetch
})

const expiry = Math.floor(Date.now() / 1000) + 86400
const access = `header.${btoa(JSON.stringify({ exp: expiry, 'https://api.openai.com/auth': { chatgpt_account_id: 'account-42' } }))}.signature`
const idToken = `header.${btoa(JSON.stringify({ email: 'owner@example.test' }))}.signature`
const tokenPayload = {
  access_token: access,
  refresh_token: 'refresh-42',
  id_token: idToken,
}
const endpoint = 'http://gateway.test:8080/auth.openai.com/oauth/token'

test('browser device login follows CLI protocol and returns a flat channel Auth JSON', async () => {
  const calls: Array<{ url: string; body: string }> = []
  let pollCount = 0
  globalThis.fetch = (async (
    input: string | URL | Request,
    init?: RequestInit
  ) => {
    const url = String(input)
    calls.push({ url, body: String(init?.body) })
    assert.equal(init?.credentials, 'omit')
    assert.equal(init?.redirect, 'error')
    assert.equal(init?.method, 'POST')
    assert.equal(new Headers(init?.headers).has('Authorization'), false)
    if (url.endsWith('/deviceauth/usercode')) {
      assert.deepEqual(JSON.parse(String(init?.body)), {
        client_id: 'app_EMoamEEZ73f0CkXaXp7hrann',
      })
      return Response.json({
        device_auth_id: 'device-42',
        usercode: 'ABCD-EFGH',
        interval: '3',
      })
    }
    if (url.endsWith('/deviceauth/token')) {
      assert.deepEqual(JSON.parse(String(init?.body)), {
        device_auth_id: 'device-42',
        user_code: 'ABCD-EFGH',
      })
      if (++pollCount === 1) return new Response('', { status: 403 })
      return Response.json({
        authorization_code: 'authorization-code',
        code_verifier: 'verifier-42',
      })
    }
    assert.equal(url, endpoint)
    const form = new URLSearchParams(String(init?.body))
    assert.equal(form.get('grant_type'), 'authorization_code')
    assert.equal(form.get('code'), 'authorization-code')
    assert.equal(form.get('code_verifier'), 'verifier-42')
    assert.equal(
      form.get('redirect_uri'),
      'https://auth.openai.com/deviceauth/callback'
    )
    return Response.json(tokenPayload)
  }) as typeof fetch
  const session = await startCodexDeviceLogin(endpoint)
  assert.equal(session.user_code, 'ABCD-EFGH')
  assert.equal(session.interval, 3)
  assert.deepEqual(await pollCodexDeviceLogin({ session }), {
    status: 'pending',
  })
  const completed = await pollCodexDeviceLogin({ session })
  assert.equal(completed.status, 'complete')
  assert.ok(completed.credential)
  const key = JSON.parse(completed.credential)
  assert.equal(key.account_id, 'account-42')
  assert.equal(key.email, 'owner@example.test')
  assert.equal(key.access_token, access)
  assert.equal(key.refresh_token, 'refresh-42')
  assert.equal(key.id_token, idToken)
  assert.equal(key.type, 'codex')
  assert.equal(key.expired, new Date(expiry * 1000).toISOString())
  assert.ok(key.last_refresh)
  assert.equal(calls.length, 4)
  assert.equal(
    calls[0]?.url,
    'http://gateway.test:8080/auth.openai.com/api/accounts/deviceauth/usercode'
  )
  assert.equal(
    calls.some((call) => call.url.includes('/api/channel')),
    false
  )
})

test('invalid refresh URLs fail before a browser request and empty URL selects OpenAI', async () => {
  const calls: string[] = []
  globalThis.fetch = (async (input) => {
    calls.push(String(input))
    return Response.json({
      device_auth_id: 'device',
      user_code: 'CODE',
      interval: 5,
    })
  }) as typeof fetch
  await assert.rejects(
    startCodexDeviceLogin('https://user:secret@auth.example/oauth/token')
  )
  await assert.rejects(
    startCodexDeviceLogin('https://auth.example/custom-refresh')
  )
  assert.deepEqual(calls, [])
  await startCodexDeviceLogin(' ')
  assert.deepEqual(calls, [
    'https://auth.openai.com/api/accounts/deviceauth/usercode',
  ])
})

test('missing or expired token metadata is rejected instead of filling an unusable Auth', () => {
  for (const payload of [
    { access_token: access },
    { ...tokenPayload, access_token: 'opaque' },
    {
      ...tokenPayload,
      access_token: `a.${btoa(JSON.stringify({ exp: 1, 'https://api.openai.com/auth': { chatgpt_account_id: 'account' } }))}.b`,
    },
  ]) {
    assert.throws(() => parseCodexDeviceCredential(payload))
  }
  const fallbackId = `a.${btoa(JSON.stringify({ 'https://api.openai.com/auth': { chatgpt_account_id: 'id-account' }, email: 'account@example.test' }))}.b`
  const fallback = JSON.parse(
    parseCodexDeviceCredential({
      access_token: 'opaque',
      refresh_token: 'refresh',
      id_token: fallbackId,
      expires_in: 3600,
    })
  )
  assert.equal(fallback.account_id, 'id-account')
  assert.equal(fallback.email, 'account@example.test')
})

test('CORS errors are actionable and HTTP errors never copy sensitive upstream bodies', async () => {
  globalThis.fetch = (async () => {
    throw new TypeError('Failed to fetch')
  }) as typeof fetch
  await assert.rejects(startCodexDeviceLogin(), /CORS/)
  globalThis.fetch = (async () =>
    Response.json({ access_token: 'secret' }, { status: 401 })) as typeof fetch
  await assert.rejects(
    startCodexDeviceLogin(),
    (error) => error instanceof Error && !error.message.includes('secret')
  )
})

test('expired device sessions make no request and abort propagates without exchanging tokens', async () => {
  let calls = 0
  globalThis.fetch = (async () => {
    calls++
    return Response.json({})
  }) as typeof fetch
  await assert.rejects(
    pollCodexDeviceLogin({
      session: {
        device_auth_id: 'device',
        user_code: 'CODE',
        token_url: endpoint,
        auth_base_url: 'http://gateway.test:8080/auth.openai.com',
        interval: 5,
        expires_at: 1,
      },
    }),
    /expired/
  )
  assert.equal(calls, 0)
  const controller = new AbortController()
  controller.abort()
  globalThis.fetch = (async (_input, init) => {
    throw init?.signal?.reason
  }) as typeof fetch
  await assert.rejects(
    startCodexDeviceLogin(endpoint, controller.signal),
    (error) => error instanceof DOMException && error.name === 'AbortError'
  )
})
