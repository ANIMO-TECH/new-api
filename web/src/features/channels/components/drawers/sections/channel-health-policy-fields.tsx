/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { useFormContext, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import {
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { Switch } from '@/components/ui/switch'

import {
  DEFAULT_CHANNEL_HEALTH_POLICY,
  type ChannelFormValues,
} from '../../../lib/channel-form'
import { ChannelRecoveryBackoffFormula } from './channel-recovery-backoff-formula'

export function ChannelHealthPolicyFields({ disabled }: { disabled: boolean }) {
  const { t } = useTranslation()
  const { control, setValue } = useFormContext<ChannelFormValues>()
  const policy = useWatch({ control, name: 'health_policy' })
  const enabled =
    useWatch({ control, name: 'auto_ban' }) === 1 && policy != null

  const groups = [
    {
      id: 'performance',
      title: t('Low performance'),
      description: t(
        'A settled request is slow when its duration is above the limit and its token rate is below the minimum. Set both to zero to turn off this check.'
      ),
      fields: [
        {
          key: 'slow_after_seconds',
          label: t('Duration limit (seconds)'),
          max: 3600,
        },
        {
          key: 'min_tokens_per_second',
          label: t('Minimum tokens per second'),
          max: 10000,
          step: 0.1,
        },
      ],
    },
    {
      id: 'disable',
      title: t('Auto-disable rules'),
      description: t(
        'Either configured rule can disable the channel. Use zero to turn off a rule.'
      ),
      fields: [
        {
          key: 'consecutive_failures',
          label: t('Consecutive abnormal requests'),
          max: 100,
        },
        {
          key: 'window_minutes',
          label: t('Observation window (minutes)'),
          min: 1,
          max: 60,
        },
        {
          key: 'failure_rate_percent',
          label: t('Abnormal request rate (%)'),
          max: 100,
        },
        {
          key: 'min_samples',
          label: t('Minimum samples for rate'),
          min: 1,
          max: 10000,
        },
      ],
    },
    {
      id: 'probe',
      title: t('Custom Channel Health Probe'),
      description: t(
        'Recovery probes use this channel’s test request and health rules.'
      ),
      fields: [
        {
          key: 'recovery_timeout_seconds',
          label: t('Request timeout (seconds)'),
          min: 1,
          max: 600,
        },
        {
          key: 'recovery_checks',
          label: t('Successful checks required'),
          min: 1,
          max: 10,
        },
      ],
    },
  ] as const

  return (
    <>
      <FormField
        control={control}
        name='auto_ban'
        render={({ field }) => (
          <FormItem className='flex items-center justify-between gap-4'>
            <div className='space-y-1'>
              <FormLabel>{t('Enable channel health policy')}</FormLabel>
              <FormDescription>
                {t(
                  'Requests without upstream settlement count as failures. The policy uses token usage to assess requests on this channel.'
                )}
              </FormDescription>
            </div>
            <FormControl>
              <Switch
                checked={enabled}
                disabled={disabled}
                onCheckedChange={(checked) => {
                  if (checked && !policy) {
                    setValue(
                      'health_policy',
                      { ...DEFAULT_CHANNEL_HEALTH_POLICY },
                      { shouldDirty: true }
                    )
                  }
                  field.onChange(checked ? 1 : 0)
                }}
              />
            </FormControl>
          </FormItem>
        )}
      />
      {enabled &&
        groups.map(({ id, title, description, fields }) => (
          <fieldset key={id} className='space-y-3 rounded-md border p-3'>
            <legend className='px-1 text-sm font-medium'>{title}</legend>
            <p className='text-muted-foreground text-xs'>{description}</p>
            <div className='grid gap-3 sm:grid-cols-2'>
              {fields.map((spec) => (
                <FormField
                  key={spec.key}
                  control={control}
                  name={`health_policy.${spec.key}`}
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{spec.label}</FormLabel>
                      <FormControl>
                        <Input
                          {...field}
                          type='number'
                          min={'min' in spec ? spec.min : 0}
                          max={spec.max}
                          step={'step' in spec ? spec.step : 1}
                          value={
                            Number.isFinite(field.value) ? field.value : ''
                          }
                          onChange={(event) =>
                            field.onChange(event.target.valueAsNumber)
                          }
                          disabled={disabled}
                        />
                      </FormControl>
                      <FormMessage />
                    </FormItem>
                  )}
                />
              ))}
            </div>
            {id === 'disable' && (
              <FormField
                control={control}
                name='health_policy.ignored_status_code_input'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Ignored health status codes')}</FormLabel>
                    <FormControl>
                      <Input {...field} disabled={disabled} />
                    </FormControl>
                    <FormDescription>
                      {t(
                        'Separate status codes with commas. Health statistics use the status code after mapping. Clear the list to count all codes.'
                      )}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />
            )}
            {id === 'probe' && (
              <ChannelRecoveryBackoffFormula disabled={disabled} />
            )}
          </fieldset>
        ))}
    </>
  )
}
