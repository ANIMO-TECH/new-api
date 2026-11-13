/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.
*/
import assert from 'node:assert/strict'
import { after, afterEach, beforeEach, test } from 'node:test'

import { Window } from 'happy-dom'

const domWindow = new Window()
for (const key of [
  'window',
  'document',
  'navigator',
  'HTMLElement',
  'HTMLButtonElement',
  'HTMLInputElement',
  'HTMLFormElement',
  'SVGElement',
  'Node',
  'Element',
  'Event',
  'KeyboardEvent',
  'PointerEvent',
  'MouseEvent',
  'FocusEvent',
  'CustomEvent',
  'MutationObserver',
  'ResizeObserver',
  'requestAnimationFrame',
  'cancelAnimationFrame',
  'getComputedStyle',
] as const) {
  Object.defineProperty(globalThis, key, {
    configurable: true,
    value: domWindow[key],
  })
}
const { act } = await import('react')
const { createRoot } = await import('react-dom/client')
const { createInstance } = await import('i18next')
const { I18nextProvider, initReactI18next } = await import('react-i18next')
const { QueryClient, QueryClientProvider } =
  await import('@tanstack/react-query')
const { useForm } = await import('react-hook-form')
const { CodexDeviceLogin } = await import('../codex-device-login')

const i18n = createInstance()
await i18n
  .use(initReactI18next)
  .init({ lng: 'en', resources: { en: { translation: {} } } })
;(
  globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }
).IS_REACT_ACT_ENVIRONMENT = true

const originalFetch = globalThis.fetch
const originalNow = Date.now
const originalSetTimeout = globalThis.setTimeout
const originalClearTimeout = globalThis.clearTimeout
const pollTimers = new Map<ReturnType<typeof setTimeout>, () => void>()
beforeEach(() => {
  globalThis.setTimeout = ((
    callback: () => void,
    delay?: number,
    ...args: unknown[]
  ) => {
    if (delay === 1000) {
      const timer = originalSetTimeout(() => {}, 60000)
      originalClearTimeout(timer)
      pollTimers.set(timer, callback)
      return timer
    }
    return originalSetTimeout(callback, delay, ...args)
  }) as typeof setTimeout
  globalThis.clearTimeout = ((timer: ReturnType<typeof setTimeout>) => {
    pollTimers.delete(timer)
    originalClearTimeout(timer)
  }) as typeof clearTimeout
})
let root: ReturnType<typeof createRoot> | undefined
let client: InstanceType<typeof QueryClient> | undefined
let host: HTMLDivElement
let submitted = 0
let filled = 0
const endpoint = 'http://gateway.test:8080/auth.openai.com/oauth/token'

function Harness(props: { active?: boolean; disabled?: boolean }) {
  const form = useForm({ defaultValues: { key: 'previous-auth' } })
  return (
    <form
      onSubmit={(event) => {
        event.preventDefault()
        submitted++
      }}
    >
      <textarea aria-label='Auth' {...form.register('key')} />
      <CodexDeviceLogin
        active={props.active ?? true}
        disabled={props.disabled}
        tokenURL={endpoint}
        onAuthorized={(credential) => {
          filled++
          form.setValue('key', credential, {
            shouldDirty: true,
            shouldValidate: true,
          })
        }}
      />
      <button type='submit'>Submit channel</button>
    </form>
  )
}

async function render(
  props: { active?: boolean; disabled?: boolean } = {}
): Promise<void> {
  if (!root) {
    host = document.createElement('div')
    document.body.append(host)
    root = createRoot(host)
    client = new QueryClient({
      defaultOptions: { mutations: { retry: false } },
    })
  }
  const currentRoot = root
  const currentClient = client
  assert.ok(currentRoot)
  assert.ok(currentClient)
  await act(async () => {
    currentRoot.render(
      <QueryClientProvider client={currentClient}>
        <I18nextProvider i18n={i18n}>
          <Harness {...props} />
        </I18nextProvider>
      </QueryClientProvider>
    )
  })
}

function button(label: string): HTMLButtonElement {
  const element = [...host.querySelectorAll('button')].find(
    (node) => node.textContent === label
  )
  assert.ok(element, `Missing button ${label}`)
  return element
}

function authField(): HTMLTextAreaElement {
  const element = host.querySelector('textarea')
  assert.ok(element)
  return element
}

async function click(label: string): Promise<void> {
  await act(async () => {
    button(label).click()
  })
}

async function runPollTimer(): Promise<void> {
  const next = pollTimers.entries().next().value
  assert.ok(next, 'Expected a scheduled device authorization poll')
  pollTimers.delete(next[0])
  await act(async () => {
    next[1]()
  })
}

function installFetch(pollResponse?: () => Promise<Response>): void {
  globalThis.fetch = (async (input) => {
    const url = String(input)
    if (url.endsWith('/deviceauth/usercode')) {
      return Response.json({
        device_auth_id: 'device',
        user_code: 'ABCD-EFGH',
        interval: '1',
      })
    }
    if (url.endsWith('/deviceauth/token')) {
      if (pollResponse) return pollResponse()
      return Response.json({
        authorization_code: 'code',
        code_verifier: 'verifier',
      })
    }
    assert.equal(url, endpoint)
    const access = `a.${btoa(JSON.stringify({ exp: Math.floor(Date.now() / 1000) + 3600, 'https://api.openai.com/auth': { chatgpt_account_id: 'account-42' } }))}.b`
    return Response.json({
      access_token: access,
      refresh_token: 'refresh-token',
    })
  }) as typeof fetch
}

afterEach(async () => {
  await act(async () => {
    root?.unmount()
  })
  client?.clear()
  host?.remove()
  root = undefined
  client = undefined
  submitted = 0
  filled = 0
  globalThis.fetch = originalFetch
  Date.now = originalNow
  globalThis.setTimeout = originalSetTimeout
  globalThis.clearTimeout = originalClearTimeout
  pollTimers.clear()
})
after(() => {
  domWindow.happyDOM.abort()
})

test('authorization fills the Auth field exactly once and requires a manual channel submit', async () => {
  installFetch()
  await render()
  await click('Login authorization')
  assert.equal(host.querySelector('strong')?.textContent, 'ABCD-EFGH')
  assert.equal(
    host.querySelector('a')?.href,
    'https://auth.openai.com/codex/device'
  )
  assert.equal(button('Login authorization').disabled, true)
  await runPollTimer()
  assert.ok(host.textContent?.includes('Auth filled in'))
  const auth = authField().value
  assert.equal(JSON.parse(auth).account_id, 'account-42')
  assert.equal(filled, 1)
  assert.equal(submitted, 0)
  assert.equal(window.localStorage.getItem('codex_auth'), null)
  await click('Submit channel')
  assert.equal(submitted, 1)
})

test('canceling an in-flight poll preserves Auth and discards its late response', async () => {
  let resolvePoll!: (response: Response) => void
  let notifyPoll!: () => void
  const started = new Promise<void>((resolve) => {
    notifyPoll = resolve
  })
  installFetch(() => {
    notifyPoll()
    return new Promise((resolve) => {
      resolvePoll = resolve
    })
  })
  await render()
  await click('Login authorization')
  await runPollTimer()
  await act(async () => {
    await started
  })
  await click('Cancel authorization')
  await act(async () => {
    resolvePoll(
      Response.json({
        authorization_code: 'late-code',
        code_verifier: 'late-verifier',
      })
    )
  })
  assert.equal(authField().value, 'previous-auth')
  assert.equal(filled, 0)
  assert.ok(host.textContent?.includes('Authorization canceled'))
  assert.equal(button('Login authorization').disabled, false)
})

test('closing a channel during an in-flight poll prevents filling another form', async () => {
  let resolvePoll!: (response: Response) => void
  let notifyPoll!: () => void
  const started = new Promise<void>((resolve) => {
    notifyPoll = resolve
  })
  installFetch(() => {
    notifyPoll()
    return new Promise((resolve) => {
      resolvePoll = resolve
    })
  })
  await render()
  await click('Login authorization')
  await runPollTimer()
  await act(async () => {
    await started
  })
  await render({ active: false })
  await act(async () => {
    resolvePoll(
      Response.json({
        authorization_code: 'late-code',
        code_verifier: 'late-verifier',
      })
    )
  })
  assert.equal(authField().value, 'previous-auth')
  assert.equal(filled, 0)
  assert.equal(button('Login authorization').disabled, true)
})

test('authorization errors preserve Auth and allow a new attempt', async () => {
  globalThis.fetch = (async () => {
    throw new TypeError('Failed to fetch')
  }) as typeof fetch
  await render()
  await click('Login authorization')
  assert.ok(host.querySelector('[role=alert]')?.textContent?.includes('CORS'))
  assert.equal(authField().value, 'previous-auth')
  assert.equal(button('Login authorization').disabled, false)
})

test('expired authorization stops polling without changing Auth', async () => {
  installFetch()
  await render()
  await click('Login authorization')
  const future = originalNow() + 16 * 60 * 1000
  Date.now = () => future
  await runPollTimer()
  assert.ok(
    host.querySelector('[role=alert]')?.textContent?.includes('expired')
  )
  assert.equal(authField().value, 'previous-auth')
  assert.equal(filled, 0)
})

test('users without sensitive edit permission cannot start authorization', async () => {
  let requests = 0
  globalThis.fetch = (async () => {
    requests++
    return Response.json({})
  }) as typeof fetch
  await render({ disabled: true })
  await click('Login authorization')
  assert.equal(button('Login authorization').disabled, true)
  assert.equal(requests, 0)
})
