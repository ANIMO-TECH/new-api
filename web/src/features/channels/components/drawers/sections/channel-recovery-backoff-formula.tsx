import { useInfiniteQuery, useQuery } from '@tanstack/react-query'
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
import { useState } from 'react'
import { useFormContext, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from '@/components/ui/dialog'
import {
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Textarea } from '@/components/ui/textarea'
import { useDebounce } from '@/hooks/use-debounce'

import { previewChannelRecoveryBackoff } from '../../../api'
import {
  channelRecoveryScheduleSettings,
  type ChannelFormValues,
} from '../../../lib/channel-form'

const formulaExample = [
  'caseWhen(',
  '  failedRounds >= 5, 0,',
  '  60 * 2 ^ failedRounds',
  ')',
].join('\n')

export function ChannelRecoveryBackoffFormula(props: { disabled: boolean }) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const { control } = useFormContext<ChannelFormValues>()
  const [formula, originalSetting] = useWatch({
    control,
    name: ['health_policy.recovery_schedule_formula', 'setting'],
  })
  const currentFormula = formula?.trim() ?? ''
  const debouncedFormula = useDebounce(currentFormula, 300)
  const validInputs = !props.disabled && currentFormula !== ''
  const policy = channelRecoveryScheduleSettings(
    currentFormula,
    originalSetting
  )
  const canValidate = validInputs && currentFormula === debouncedFormula
  const preview = useQuery({
    queryKey: ['channel-recovery-backoff', policy],
    enabled: canValidate,
    retry: false,
    queryFn: ({ signal }) => previewChannelRecoveryBackoff(policy, signal),
  })
  const previewError =
    canValidate && preview.data?.success === false ? preview.data.message : ''
  const canCalculate = validInputs && !previewError
  const schedule = useInfiniteQuery({
    queryKey: ['channel-recovery-backoff-schedule', policy],
    enabled: open && canCalculate,
    retry: false,
    initialPageParam: 1,
    queryFn: ({ pageParam, signal }) =>
      previewChannelRecoveryBackoff(policy, signal, pageParam),
    getNextPageParam: (lastPage) => lastPage.data?.next_round,
  })
  let elapsedWaitSeconds = 0n
  const rounds =
    schedule.data?.pages
      .flatMap((page) => page.data?.rounds ?? [])
      .map((round) => {
        elapsedWaitSeconds += BigInt(round.seconds)
        return {
          ...round,
          cumulativeWait: {
            hours: (elapsedWaitSeconds / 3600n).toString(),
            minutes: ((elapsedWaitSeconds % 3600n) / 60n).toString(),
            seconds: (elapsedWaitSeconds % 60n).toString(),
          },
        }
      }) ?? []
  const scheduleError = schedule.data?.pages.find(
    (page) => !page.success
  )?.message
  const calculationError = schedule.data?.pages.at(-1)?.data?.calculation_error

  return (
    <>
      <FormField
        control={control}
        name='health_policy.recovery_schedule_formula'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Backoff formula')}</FormLabel>
            <FormControl>
              <Textarea
                {...field}
                className='min-h-32 resize-y font-mono'
                value={field.value ?? ''}
                rows={5}
                maxLength={1024}
                spellCheck={false}
                placeholder={formulaExample}
                disabled={props.disabled}
              />
            </FormControl>
            <FormDescription>
              {t(
                'failedRounds starts at 0 before the first probe. Return the wait in seconds, or 0 to stop probes.'
              )}
            </FormDescription>
            <FormDescription>
              {t(
                'caseWhen uses the first matching condition and the last value as the default.'
              )}
            </FormDescription>
            <FormMessage />
          </FormItem>
        )}
      />
      {previewError && (
        <p
          role='status'
          className='text-destructive text-xs whitespace-pre-line'
        >
          {previewError}
        </p>
      )}
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogTrigger
          render={
            <Button
              type='button'
              variant='outline'
              size='sm'
              disabled={!canCalculate}
            >
              {t('Calculate probe delays')}
            </Button>
          }
        />
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t('Probe delay preview')}</DialogTitle>
          </DialogHeader>
          <div
            role='region'
            aria-label={t('Probe delay preview')}
            tabIndex={0}
            className='max-h-[min(55vh,28rem)] min-h-16 overflow-y-auto overscroll-contain rounded-md border'
            onScroll={(event) => {
              const { scrollTop, clientHeight, scrollHeight } =
                event.currentTarget
              if (
                schedule.hasNextPage &&
                !schedule.isFetchingNextPage &&
                !schedule.isFetchNextPageError &&
                scrollTop + clientHeight >= scrollHeight - 96
              ) {
                void schedule.fetchNextPage({ cancelRefetch: false })
              }
            }}
          >
            <ol className='divide-border divide-y'>
              {rounds.map(({ round, seconds, cumulativeWait }) => (
                <li
                  key={round}
                  className='flex flex-wrap justify-between gap-x-3 gap-y-1 px-3 py-2 tabular-nums'
                >
                  <span>
                    {t('Round {{round}} · {{seconds}} s', { round, seconds })}
                  </span>
                  <span className='text-muted-foreground'>
                    {t(
                      'Cumulative wait {{hours}} h {{minutes}} min {{seconds}} s',
                      cumulativeWait
                    )}
                  </span>
                </li>
              ))}
            </ol>
            {(schedule.isPending || schedule.isFetchingNextPage) && (
              <p role='status' className='text-muted-foreground px-3 py-2'>
                {t('Calculating backoff preview…')}
              </p>
            )}
            {scheduleError && (
              <p
                role='status'
                className='text-destructive p-3 whitespace-pre-line'
              >
                {scheduleError}
              </p>
            )}
            {calculationError && (
              <div role='status' className='text-destructive space-y-1 p-3'>
                <p className='font-medium'>
                  {t('Could not calculate the delay for round {{round}}.', {
                    round: calculationError.round,
                  })}
                </p>
                <p className='text-xs whitespace-pre-line'>
                  {calculationError.message}
                </p>
              </div>
            )}
            {schedule.isSuccess &&
              rounds.length === 0 &&
              !scheduleError &&
              !calculationError && (
                <p className='text-muted-foreground px-3 py-2'>
                  {t('The formula schedules no probes.')}
                </p>
              )}
            {schedule.isError && (
              <div className='space-y-2 p-3'>
                <p role='status'>
                  {t('Could not preview the backoff formula.')}
                </p>
                <Button
                  type='button'
                  size='sm'
                  variant='outline'
                  onClick={() => {
                    if (schedule.isFetchNextPageError)
                      void schedule.fetchNextPage()
                    else void schedule.refetch()
                  }}
                >
                  {t('Retry')}
                </Button>
              </div>
            )}
          </div>
        </DialogContent>
      </Dialog>
    </>
  )
}
