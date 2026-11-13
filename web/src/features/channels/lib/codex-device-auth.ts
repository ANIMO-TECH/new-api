/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.
*/
import { z } from 'zod'

import { isOptionalCodexOAuthTokenURL } from './channel-form'

const CLIENT_ID = 'app_EMoamEEZ73f0CkXaXp7hrann'
const OFFICIAL_ISSUER = 'https://auth.openai.com'
const AUTH_CLAIM = 'https://api.openai.com/auth'

export type CodexDeviceLoginSession = {
  device_auth_id: string
  user_code: string
  interval: number
  expires_at: number
  token_url: string
  auth_base_url: string
}

export type CodexDeviceLoginResult = {
  status: 'pending' | 'complete'
  credential?: string
}

const deviceCodeSchema = z.object({
  device_auth_id: z.string().min(1),
  user_code: z.string().optional(),
  usercode: z.string().optional(),
  interval: z.union([z.string(), z.number()]).optional(),
})
const authorizationSchema = z.object({
  authorization_code: z.string().min(1),
  code_verifier: z.string().min(1),
})
const tokenSchema = z.object({
  access_token: z.string().min(1),
  refresh_token: z.string().min(1),
  id_token: z.string().optional(),
  expires_in: z.number().optional(),
})

// Parse metadata only. Token signatures are verified by the upstream, not here.
function decodeClaims(token: string | undefined): Record<string, unknown> {
  try {
    const part = token?.split('.')[1]
    if (!part) return {}
    const base64 = part.replaceAll('-', '+').replaceAll('_', '/')
    const bytes = Uint8Array.from(atob(base64), (char) => char.charCodeAt(0))
    const value: unknown = JSON.parse(new TextDecoder().decode(bytes))
    return z.record(z.string(), z.unknown()).parse(value)
  } catch {
    return {}
  }
}

export function parseCodexDeviceCredential(payload: unknown): string {
  const result = tokenSchema.safeParse(payload)
  if (!result.success) {
    throw new Error('Authorization returned invalid credentials')
  }
  const tokens = result.data
  const accessClaims = decodeClaims(tokens.access_token)
  const idClaims = decodeClaims(tokens.id_token)
  const accessAuth = z
    .record(z.string(), z.unknown())
    .safeParse(accessClaims[AUTH_CLAIM])
  const idAuth = z
    .record(z.string(), z.unknown())
    .safeParse(idClaims[AUTH_CLAIM])
  const accountId =
    accessAuth.data?.chatgpt_account_id ?? idAuth.data?.chatgpt_account_id
  if (typeof accountId !== 'string' || !accountId.trim()) {
    throw new Error('Authorization returned no account ID')
  }
  let expiresAt = accessClaims.exp
  if (
    typeof expiresAt !== 'number' &&
    tokens.expires_in &&
    tokens.expires_in > 0
  ) {
    expiresAt = Date.now() / 1000 + tokens.expires_in
  }
  if (
    typeof expiresAt !== 'number' ||
    !Number.isFinite(expiresAt) ||
    expiresAt <= Date.now() / 1000 ||
    expiresAt > Date.now() / 1000 + 366 * 86400
  ) {
    throw new Error('Authorization returned no valid expiry')
  }
  const email = idClaims.email ?? accessClaims.email
  return JSON.stringify(
    {
      id_token: tokens.id_token,
      access_token: tokens.access_token,
      refresh_token: tokens.refresh_token,
      account_id: accountId.trim(),
      email: typeof email === 'string' ? email : undefined,
      type: 'codex',
      last_refresh: new Date().toISOString(),
      expired: new Date(expiresAt * 1000).toISOString(),
    },
    null,
    2
  )
}

// These are direct browser requests, deliberately outside the dashboard API
// client: never attach a New API token, cookies, or automatic request retries.
async function codexAuthRequest(
  endpoint: string,
  body: string | URLSearchParams,
  signal?: AbortSignal
): Promise<Response> {
  try {
    return await fetch(endpoint, {
      method: 'POST',
      headers: {
        'Content-Type':
          typeof body === 'string'
            ? 'application/json'
            : 'application/x-www-form-urlencoded',
        Accept: 'application/json',
      },
      body,
      signal,
      credentials: 'omit',
      cache: 'no-store',
      redirect: 'error',
    })
  } catch (error) {
    if (signal?.aborted) throw error
    throw new Error(
      'Cannot reach the authorization service. Check browser connectivity and CORS settings.'
    )
  }
}

// Protocol follows openai/codex codex-rs/login/src/device_code_auth.rs.
export async function startCodexDeviceLogin(
  tokenURL?: string,
  signal?: AbortSignal
): Promise<CodexDeviceLoginSession> {
  const endpoint = tokenURL?.trim() || `${OFFICIAL_ISSUER}/oauth/token`
  if (
    !isOptionalCodexOAuthTokenURL(endpoint) ||
    !endpoint.endsWith('/oauth/token')
  ) {
    throw new Error(
      'Device login requires a complete HTTP or HTTPS URL ending in /oauth/token'
    )
  }
  const authBaseURL = endpoint.slice(0, -'/oauth/token'.length)
  const response = await codexAuthRequest(
    `${authBaseURL}/api/accounts/deviceauth/usercode`,
    JSON.stringify({ client_id: CLIENT_ID }),
    signal
  )
  if (!response.ok) {
    throw new Error(
      'Unable to start Codex authorization. Check the endpoint and enable device code login in ChatGPT.'
    )
  }
  const result = deviceCodeSchema.safeParse(await response.json())
  if (!result.success) throw new Error('Invalid authorization response')
  const data = result.data
  const userCode = data.user_code || data.usercode
  if (!userCode) throw new Error('Invalid authorization response')
  const interval = Number(data.interval)
  return {
    device_auth_id: data.device_auth_id,
    user_code: userCode,
    interval:
      Number.isFinite(interval) && interval > 0
        ? Math.max(1, Math.min(60, interval))
        : 5,
    expires_at: Math.floor(Date.now() / 1000) + 15 * 60,
    token_url: endpoint,
    auth_base_url: authBaseURL,
  }
}

export async function pollCodexDeviceLogin(request: {
  session: CodexDeviceLoginSession
  signal?: AbortSignal
}): Promise<CodexDeviceLoginResult> {
  const session = request.session
  if (Date.now() >= session.expires_at * 1000) {
    throw new Error('Authorization expired. Start a new login.')
  }
  const response = await codexAuthRequest(
    `${session.auth_base_url}/api/accounts/deviceauth/token`,
    JSON.stringify({
      device_auth_id: session.device_auth_id,
      user_code: session.user_code,
    }),
    request.signal
  )
  if (response.status === 403 || response.status === 404) {
    return { status: 'pending' }
  }
  if (!response.ok) throw new Error('Codex authorization failed')
  const result = authorizationSchema.safeParse(await response.json())
  if (!result.success) throw new Error('Invalid authorization response')
  request.signal?.throwIfAborted()
  const tokens = await codexAuthRequest(
    session.token_url,
    new URLSearchParams({
      grant_type: 'authorization_code',
      client_id: CLIENT_ID,
      code: result.data.authorization_code,
      code_verifier: result.data.code_verifier,
      redirect_uri: `${OFFICIAL_ISSUER}/deviceauth/callback`,
    }),
    request.signal
  )
  if (!tokens.ok) throw new Error('Token exchange failed. Start a new login.')
  return {
    status: 'complete',
    credential: parseCodexDeviceCredential(await tokens.json()),
  }
}
