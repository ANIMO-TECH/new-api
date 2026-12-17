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
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Switch } from '@/components/ui/switch'

import {
  DEFAULT_CHANNEL_AFFINITY_POLICY,
  type ChannelFormValues,
} from '../../../lib/channel-form'

export function ChannelAffinityFields({ disabled }: { disabled: boolean }) {
  const { t } = useTranslation()
  const { control } = useFormContext<ChannelFormValues>()
  const enabled = useWatch({ control, name: 'channel_affinity.enabled' })
  const keySource = useWatch({ control, name: 'channel_affinity.key_source' })

  return (
    <fieldset className='grid gap-4 rounded-md border p-3'>
      <legend className='px-1 text-sm font-medium'>
        {t('Channel Affinity')}
      </legend>
      <FormField
        control={control}
        name='channel_affinity.enabled'
        render={({ field }) => (
          <FormItem className='flex items-center justify-between gap-4'>
            <div className='space-y-1'>
              <FormLabel>{t('Enable affinity for this channel')}</FormLabel>
              <FormDescription>
                {t('Prefer this channel on later requests from the same session.')}
              </FormDescription>
            </div>
            <FormControl>
              <Switch
                checked={field.value ?? false}
                onCheckedChange={field.onChange}
                disabled={disabled}
              />
            </FormControl>
          </FormItem>
        )}
      />
      {enabled && (
        <>
          <div className='grid gap-4 sm:grid-cols-2'>
            <FormField
              control={control}
              name='channel_affinity.key_source'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Session identifier source')}</FormLabel>
                  <Select
                    items={[
                      { value: 'request_header', label: t('Request header') },
                      { value: 'gjson', label: t('JSON body field') },
                    ]}
                    value={field.value ?? DEFAULT_CHANNEL_AFFINITY_POLICY.key_source}
                    onValueChange={field.onChange}
                    disabled={disabled}
                  >
                    <FormControl>
                      <SelectTrigger><SelectValue /></SelectTrigger>
                    </FormControl>
                    <SelectContent>
                      <SelectItem value='request_header'>{t('Request header')}</SelectItem>
                      <SelectItem value='gjson'>{t('JSON body field')}</SelectItem>
                    </SelectContent>
                  </Select>
                  <FormMessage />
                </FormItem>
              )}
            />
            <FormField
              control={control}
              name='channel_affinity.key_name'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>
                    {keySource === 'gjson' ? t('JSON field path') : t('Request header name')}
                  </FormLabel>
                  <FormControl>
                    <Input
                      {...field}
                      value={field.value ?? ''}
                      placeholder={keySource === 'gjson' ? 'metadata.session_id' : 'Session-Id'}
                      disabled={disabled}
                    />
                  </FormControl>
                  <FormMessage />
                </FormItem>
              )}
            />
          </div>
          <FormField
            control={control}
            name='channel_affinity.ttl_seconds'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Affinity duration (seconds)')}</FormLabel>
                <FormControl>
                  <Input
                    {...field}
                    type='number'
                    min={1}
                    step={1}
                    value={field.value ?? DEFAULT_CHANNEL_AFFINITY_POLICY.ttl_seconds}
                    onChange={(event) => field.onChange(Number(event.currentTarget.value))}
                    disabled={disabled}
                  />
                </FormControl>
                <FormMessage />
              </FormItem>
            )}
          />
        </>
      )}
      <FormField
        control={control}
        name='upstream_affinity_key_window_minutes'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Dynamic upstream affinity key (minutes)')}</FormLabel>
            <FormControl>
              <Input
                {...field}
                type='number'
                min={0}
                step={1}
                value={field.value ?? 0}
                onChange={(event) =>
                  field.onChange(Number(event.currentTarget.value))
                }
                disabled={disabled}
              />
            </FormControl>
            <FormDescription>
              {t(
                'Append a time-window suffix to the upstream prompt_cache_key. Set 0 to disable.'
              )}
            </FormDescription>
            <FormMessage />
          </FormItem>
        )}
      />
    </fieldset>
  )
}
