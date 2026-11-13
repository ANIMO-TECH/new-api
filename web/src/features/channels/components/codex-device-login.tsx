/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.
*/
import { useMutation } from '@tanstack/react-query'
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'

import {
  pollCodexDeviceLogin,
  startCodexDeviceLogin,
  type CodexDeviceLoginSession,
} from '../lib/codex-device-auth'

type CodexDeviceLoginProps = {
  active: boolean
  disabled?: boolean
  tokenURL?: string
  onAuthorized: (credential: string) => void
}

export function CodexDeviceLogin(props: CodexDeviceLoginProps) {
  const { t } = useTranslation()
  const [session, setSession] = useState<CodexDeviceLoginSession | null>(null)
  const [message, setMessage] = useState('')
  const [failed, setFailed] = useState(false)
  const generation = useRef(0)
  const abort = useRef<AbortController | null>(null)
  const onAuthorized = useRef(props.onAuthorized)
  onAuthorized.current = props.onAuthorized
  const startMutation = useMutation({
    mutationFn: (signal: AbortSignal) =>
      startCodexDeviceLogin(props.tokenURL, signal),
    retry: false,
    gcTime: 0,
  })
  const { mutateAsync: poll, reset: resetPoll } = useMutation({
    mutationFn: pollCodexDeviceLogin,
    retry: false,
    gcTime: 0,
  })

  // Late responses must not fill another channel or a canceled login.
  useEffect(() => {
    generation.current += 1
    abort.current?.abort()
    setSession(null)
    setMessage('')
    setFailed(false)
    return () => {
      generation.current += 1
      abort.current?.abort()
    }
  }, [props.active, props.disabled, props.tokenURL])

  useEffect(() => {
    if (!session || !props.active || props.disabled) return
    const current = generation.current
    const controller = new AbortController()
    abort.current = controller
    let timer: ReturnType<typeof setTimeout>
    const check = async (): Promise<void> => {
      if (current !== generation.current) return
      if (Date.now() >= session.expires_at * 1000) {
        setSession(null)
        setFailed(true)
        setMessage('Authorization expired. Start a new login.')
        return
      }
      try {
        const result = await poll({ session, signal: controller.signal })
        if (current !== generation.current || controller.signal.aborted) return
        if (result.status === 'complete') {
          if (!result.credential) {
            throw new Error('Authorization returned no credential')
          }
          onAuthorized.current(result.credential)
          resetPoll()
          setSession(null)
          setMessage(
            'Authorization successful. Auth filled in; submit the channel to save.'
          )
          return
        }
        if (result.status !== 'pending') {
          throw new Error('Invalid authorization response')
        }
        schedule()
      } catch (error) {
        if (current !== generation.current || controller.signal.aborted) return
        resetPoll()
        setSession(null)
        setFailed(true)
        setMessage(
          error instanceof Error ? error.message : 'Codex authorization failed'
        )
      }
    }
    const schedule = (): void => {
      const remaining = session.expires_at * 1000 - Date.now()
      timer = setTimeout(
        () => {
          void check()
        },
        Math.min(Math.max(1, session.interval) * 1000, Math.max(0, remaining))
      )
    }
    schedule()
    return () => {
      clearTimeout(timer)
      controller.abort()
    }
  }, [session, props.active, props.disabled, poll, resetPoll])

  const start = async (): Promise<void> => {
    const current = ++generation.current
    abort.current?.abort()
    const controller = new AbortController()
    abort.current = controller
    setSession(null)
    setMessage('')
    setFailed(false)
    try {
      const next = await startMutation.mutateAsync(controller.signal)
      if (current !== generation.current || controller.signal.aborted) return
      setSession(next)
    } catch (error) {
      if (current !== generation.current || controller.signal.aborted) return
      setFailed(true)
      setMessage(
        error instanceof Error
          ? error.message
          : 'Unable to start Codex authorization'
      )
    }
  }

  const cancel = (): void => {
    generation.current += 1
    abort.current?.abort()
    resetPoll()
    setSession(null)
    setMessage('Authorization canceled')
    setFailed(false)
  }

  return (
    <div className='space-y-2'>
      <div className='flex flex-wrap gap-2'>
        <Button
          type='button'
          variant='outline'
          size='sm'
          disabled={
            !props.active ||
            props.disabled ||
            startMutation.isPending ||
            Boolean(session)
          }
          onClick={() => {
            void start()
          }}
        >
          {startMutation.isPending
            ? t('Starting authorization...')
            : t('Login authorization')}
        </Button>
        {(session || startMutation.isPending) && (
          <Button type='button' variant='ghost' size='sm' onClick={cancel}>
            {t('Cancel authorization')}
          </Button>
        )}
      </div>
      {session && (
        <div className='space-y-2 rounded-md border p-3 text-sm'>
          <p>{t('Open the official page and enter this one-time code:')}</p>
          <p>
            <strong className='font-mono text-lg select-all'>
              {session.user_code}
            </strong>
          </p>
          <a
            className='text-primary underline'
            href='https://auth.openai.com/codex/device'
            target='_blank'
            rel='noopener noreferrer'
          >
            {t('Open official authorization page')}
          </a>
          <p role='status'>
            {t('Waiting for authorization. This code expires in 15 minutes.')}
          </p>
          <p className='text-muted-foreground text-xs'>
            {t(
              'Enable device code login in ChatGPT security settings or workspace permissions first.'
            )}
          </p>
        </div>
      )}
      {message && (
        <p role={failed ? 'alert' : 'status'} className='text-sm'>
          {t(message)}
        </p>
      )}
    </div>
  )
}
