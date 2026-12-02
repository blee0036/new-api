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
import { zodResolver } from '@hookform/resolvers/zod'
import { useEffect, useId, useMemo } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import * as z from 'zod'

import {
  Form,
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { Separator } from '@/components/ui/separator'
import { Switch } from '@/components/ui/switch'

import {
  SettingsForm,
  SettingsFormGrid,
  SettingsSwitchContent,
  SettingsSwitchItem,
} from '../components/settings-form-layout'
import { SettingsPageFormActions } from '../components/settings-page-context'
import { SettingsSection } from '../components/settings-section'
import { useUpdateOption } from '../hooks/use-update-option'
import { safeNumberFieldProps } from '../utils/numeric-field'
import { HistoryLogCleanup } from './history-log-cleanup'
import { ServerLogFiles } from './server-log-files'

const logSettingsSchema = z.object({
  LogConsumeEnabled: z.boolean(),
  log_setting: z.object({
    user_export_enabled: z.boolean(),
    max_range_days: z.number().int().min(1),
  }),
  system_task_setting: z.object({
    retention_days: z.number().int().min(1),
  }),
  traffic_audit_setting: z.object({
    enabled: z.boolean(),
    retention_days: z.number().int().min(0).max(36500),
    max_file_size_mb: z.number().int().min(0).max(1048576),
    max_total_size_gb: z.number().int().min(0).max(1048576),
  }),
  server_log_setting: z.object({
    retention_days: z.number().int().min(0).max(36500),
    max_total_size_gb: z.number().int().min(0).max(1048576),
  }),
})

type LogSettingsFormValues = z.infer<typeof logSettingsSchema>

type LogSettingsSectionProps = {
  defaultValues: {
    LogConsumeEnabled: boolean
    'log_setting.user_export_enabled': boolean
    'log_setting.max_range_days': number
    'system_task_setting.retention_days': number
    'traffic_audit_setting.enabled': boolean
    'traffic_audit_setting.retention_days': number
    'traffic_audit_setting.max_file_size_mb': number
    'traffic_audit_setting.max_total_size_gb': number
    'server_log_setting.retention_days': number
    'server_log_setting.max_total_size_gb': number
  }
}

export function LogSettingsSection(props: LogSettingsSectionProps) {
  const { t } = useTranslation()
  const updateOption = useUpdateOption()
  const recordingTitleId = useId()
  const searchTitleId = useId()
  const taskHistoryTitleId = useId()
  const trafficAuditTitleId = useId()
  const formDefaults = useMemo<LogSettingsFormValues>(
    () => ({
      LogConsumeEnabled: props.defaultValues.LogConsumeEnabled,
      log_setting: {
        user_export_enabled:
          props.defaultValues['log_setting.user_export_enabled'],
        max_range_days: props.defaultValues['log_setting.max_range_days'],
      },
      system_task_setting: {
        retention_days:
          props.defaultValues['system_task_setting.retention_days'],
      },
      traffic_audit_setting: {
        enabled: props.defaultValues['traffic_audit_setting.enabled'],
        retention_days:
          props.defaultValues['traffic_audit_setting.retention_days'],
        max_file_size_mb:
          props.defaultValues['traffic_audit_setting.max_file_size_mb'],
        max_total_size_gb:
          props.defaultValues['traffic_audit_setting.max_total_size_gb'],
      },
      server_log_setting: {
        retention_days:
          props.defaultValues['server_log_setting.retention_days'],
        max_total_size_gb:
          props.defaultValues['server_log_setting.max_total_size_gb'],
      },
    }),
    [props.defaultValues]
  )
  const form = useForm<LogSettingsFormValues>({
    resolver: zodResolver(logSettingsSchema),
    defaultValues: formDefaults,
  })

  useEffect(() => {
    form.reset(formDefaults)
  }, [formDefaults, form])

  const onSubmit = async (values: LogSettingsFormValues) => {
    const changes = [
      ['LogConsumeEnabled', values.LogConsumeEnabled],
      [
        'log_setting.user_export_enabled',
        values.log_setting.user_export_enabled,
      ],
      ['log_setting.max_range_days', values.log_setting.max_range_days],
      [
        'system_task_setting.retention_days',
        values.system_task_setting.retention_days,
      ],
      ['traffic_audit_setting.enabled', values.traffic_audit_setting.enabled],
      [
        'traffic_audit_setting.retention_days',
        values.traffic_audit_setting.retention_days,
      ],
      [
        'traffic_audit_setting.max_file_size_mb',
        values.traffic_audit_setting.max_file_size_mb,
      ],
      [
        'traffic_audit_setting.max_total_size_gb',
        values.traffic_audit_setting.max_total_size_gb,
      ],
      [
        'server_log_setting.retention_days',
        values.server_log_setting.retention_days,
      ],
      [
        'server_log_setting.max_total_size_gb',
        values.server_log_setting.max_total_size_gb,
      ],
    ] as const
    for (const [key, value] of changes) {
      if (value === props.defaultValues[key]) continue
      await updateOption.mutateAsync({ key, value })
    }
  }

  return (
    <SettingsSection title={t('Log Maintenance')} className='gap-6'>
      <Form {...form}>
        <SettingsForm onSubmit={form.handleSubmit(onSubmit)}>
          <SettingsPageFormActions
            onSave={form.handleSubmit(onSubmit)}
            isSaving={updateOption.isPending}
            saveLabel='Save log settings'
          />
          <div
            role='group'
            aria-labelledby={recordingTitleId}
            className='flex min-w-0 flex-col gap-4'
          >
            <h4 id={recordingTitleId} className='font-medium'>
              {t('Log recording')}
            </h4>
            <FormField
              control={form.control}
              name='LogConsumeEnabled'
              render={({ field }) => (
                <SettingsSwitchItem>
                  <SettingsSwitchContent>
                    <FormLabel>{t('Record quota usage')}</FormLabel>
                    <FormDescription>
                      {t(
                        'Track per-request consumption to power usage analytics. Keeping this on increases database writes.'
                      )}
                    </FormDescription>
                  </SettingsSwitchContent>
                  <FormControl>
                    <Switch
                      checked={field.value}
                      onCheckedChange={field.onChange}
                    />
                  </FormControl>
                  <FormMessage />
                </SettingsSwitchItem>
              )}
            />
          </div>

          <Separator />

          <div
            role='group'
            aria-labelledby={trafficAuditTitleId}
            className='flex min-w-0 flex-col gap-4'
          >
            <h4 id={trafficAuditTitleId} className='font-medium'>
              {t('Traffic audit')}
            </h4>
            <SettingsFormGrid>
              <FormField
                control={form.control}
                name='traffic_audit_setting.enabled'
                render={({ field }) => (
                  <SettingsSwitchItem>
                    <SettingsSwitchContent>
                      <FormLabel>{t('Record full relay traffic')}</FormLabel>
                      <FormDescription>
                        {t(
                          "Writes every relay request to hourly files in the traffic-audit folder of the server log directory: each upstream request and response in full with its request ID, the client's request headers, and the reply to the client without the headers and body it shares with the upstream response. The client's request body is kept only for requests that sent nothing upstream. Tokens and keys are masked; prompts and outputs are kept as is, so restrict access to these files."
                        )}
                      </FormDescription>
                    </SettingsSwitchContent>
                    <FormControl>
                      <Switch
                        checked={field.value}
                        onCheckedChange={field.onChange}
                      />
                    </FormControl>
                    <FormMessage />
                  </SettingsSwitchItem>
                )}
              />
              <FormField
                control={form.control}
                name='traffic_audit_setting.retention_days'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Keep audit files for (days)')}</FormLabel>
                    <FormControl>
                      <Input
                        type='number'
                        min={0}
                        max={36500}
                        step={1}
                        placeholder='30'
                        {...safeNumberFieldProps(field)}
                      />
                    </FormControl>
                    <FormDescription>
                      {t(
                        'Files of past hours are compressed with gzip. Files older than this are deleted automatically; 0 keeps them forever.'
                      )}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />
              <FormField
                control={form.control}
                name='traffic_audit_setting.max_file_size_mb'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Start a new file after (MB)')}</FormLabel>
                    <FormControl>
                      <Input
                        type='number'
                        min={0}
                        max={1048576}
                        step={1}
                        placeholder='0'
                        {...safeNumberFieldProps(field)}
                      />
                    </FormControl>
                    <FormDescription>
                      {t(
                        'A file that reaches this size is compressed within a minute and writing goes on in a new file of the same hour. 0 splits files by hour only.'
                      )}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />
              <FormField
                control={form.control}
                name='traffic_audit_setting.max_total_size_gb'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Total size limit (GB)')}</FormLabel>
                    <FormControl>
                      <Input
                        type='number'
                        min={0}
                        max={1048576}
                        step={1}
                        placeholder='0'
                        {...safeNumberFieldProps(field)}
                      />
                    </FormControl>
                    <FormDescription>
                      {t(
                        'When the traffic-audit folder takes more than this, its oldest compressed files are deleted, whichever node wrote them. 0 sets no limit.'
                      )}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />
            </SettingsFormGrid>
          </div>

          <Separator />

          <div
            role='group'
            aria-labelledby={searchTitleId}
            className='flex min-w-0 flex-col gap-4'
          >
            <h4 id={searchTitleId} className='font-medium'>
              {t('Log search and export')}
            </h4>
            <SettingsFormGrid>
              <FormField
                control={form.control}
                name='log_setting.user_export_enabled'
                render={({ field }) => (
                  <SettingsSwitchItem>
                    <SettingsSwitchContent>
                      <FormLabel>{t('Allow users to export logs')}</FormLabel>
                      <FormDescription>
                        {t(
                          'Users can download their own logs from the usage log page. Administrators can always export.'
                        )}
                      </FormDescription>
                    </SettingsSwitchContent>
                    <FormControl>
                      <Switch
                        checked={field.value}
                        onCheckedChange={field.onChange}
                      />
                    </FormControl>
                    <FormMessage />
                  </SettingsSwitchItem>
                )}
              />
              <FormField
                control={form.control}
                name='log_setting.max_range_days'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Longest log time range (days)')}</FormLabel>
                    <FormControl>
                      <Input
                        type='number'
                        min={1}
                        step={1}
                        {...safeNumberFieldProps(field)}
                      />
                    </FormControl>
                    <FormDescription>
                      {t(
                        'The longest time range a user can view at once in the logs and on the dashboard, and the longest range any export can cover.'
                      )}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />
            </SettingsFormGrid>
          </div>

          <Separator />

          <div
            role='group'
            aria-labelledby={taskHistoryTitleId}
            className='flex min-w-0 flex-col gap-4'
          >
            <h4 id={taskHistoryTitleId} className='font-medium'>
              {t('System task records')}
            </h4>
            <SettingsFormGrid>
              <FormField
                control={form.control}
                name='system_task_setting.retention_days'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Keep finished tasks for (days)')}</FormLabel>
                    <FormControl>
                      <Input
                        type='number'
                        min={1}
                        step={1}
                        placeholder='30'
                        {...safeNumberFieldProps(field)}
                      />
                    </FormControl>
                    <FormDescription>
                      {t(
                        'Finished system tasks older than this are deleted automatically every day.'
                      )}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />
            </SettingsFormGrid>
          </div>
        </SettingsForm>

        <Separator />

        <HistoryLogCleanup />

        <Separator />

        <ServerLogFiles>
          <SettingsFormGrid>
            <FormField
              control={form.control}
              name='server_log_setting.retention_days'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Keep log files for (days)')}</FormLabel>
                  <FormControl>
                    <Input
                      type='number'
                      min={0}
                      max={36500}
                      step={1}
                      placeholder='0'
                      {...safeNumberFieldProps(field)}
                    />
                  </FormControl>
                  <FormDescription>
                    {t(
                      'Log files not written to for longer than this are deleted automatically. 0 keeps them.'
                    )}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />
            <FormField
              control={form.control}
              name='server_log_setting.max_total_size_gb'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Total size limit (GB)')}</FormLabel>
                  <FormControl>
                    <Input
                      type='number'
                      min={0}
                      max={1048576}
                      step={1}
                      placeholder='0'
                      {...safeNumberFieldProps(field)}
                    />
                  </FormControl>
                  <FormDescription>
                    {t(
                      'When the log files take more than this, the least recently written ones are deleted automatically, except the file in use. 0 sets no limit.'
                    )}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />
          </SettingsFormGrid>
        </ServerLogFiles>
      </Form>
    </SettingsSection>
  )
}
