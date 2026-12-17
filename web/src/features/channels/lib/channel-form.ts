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
import { z } from 'zod'

import {
  CHANNEL_TYPE_NEW_API,
  CHANNEL_STATUS,
  ERROR_MESSAGES,
  MODEL_FETCHABLE_TYPES,
} from '../constants'
import type {
  Channel,
  ChannelAffinityPolicy,
  ChannelHealthPolicy,
  ChannelRecoverySchedule,
  ChannelSettings,
} from '../types'
import {
  CHANNEL_TYPE_ADVANCED_CUSTOM,
  advancedCustomConfigUsesRelativeUpstreamPath,
  hasValidAdvancedCustomModelListRoute,
  parseAdvancedCustomConfig,
  stringifyAdvancedCustomConfig,
  validateAdvancedCustomConfig,
} from './advanced-custom'

// ============================================================================
// Form Validation Schema
// ============================================================================

const SUPPORTED_PROXY_PROTOCOLS = new Set([
  'http:',
  'https:',
  'socks5:',
  'socks5h:',
])

export const DEFAULT_CHANNEL_AFFINITY_POLICY = {
  enabled: false,
  key_source: 'request_header',
  key_name: '',
  ttl_seconds: 3600,
} satisfies ChannelAffinityPolicy

const channelAffinityPolicySchema = z
  .object({
    enabled: z.boolean(),
    key_source: z.enum(['request_header', 'gjson']),
    key_name: z.string().trim(),
    ttl_seconds: z.number(),
  })
  .refine((policy) => !policy.enabled || policy.key_name.length > 0, {
    path: ['key_name'],
    message: 'Enter a session identifier field.',
  })
  .refine(
    (policy) =>
      !policy.enabled ||
      (Number.isSafeInteger(policy.ttl_seconds) && policy.ttl_seconds > 0),
    {
      path: ['ttl_seconds'],
      message: 'Enter a positive duration in seconds.',
    }
  )

const requestOverrideRulesSchema = z.array(
  z.object({
    model_regex: z.array(z.string()).nullable(),
    path_regex: z.array(z.string()).optional(),
    user_agent_include: z.array(z.string()).optional(),
    key_sources: z.array(z.object({
      type: z.enum(['request_header', 'gjson', 'context_int', 'context_string']),
      key: z.string().optional(),
      path: z.string().optional(),
    })),
    value_regex: z.string().optional(),
    parameters: z.record(z.string(), z.unknown()).optional(),
  })
)

const DEFAULT_IGNORED_HEALTH_STATUS_CODES = [400, 422]
const INVALID_IGNORED_HEALTH_STATUS_CODES =
  'Enter HTTP status codes between 100 and 599, separated by commas.'

function parseIgnoredHealthStatusCodes(input: string): number[] | null {
  const value = input.trim()
  if (!value) return []
  const entries = value.split(/[,，]/).map((entry) => entry.trim())
  if (entries.some((entry) => !/^[1-5][0-9]{2}$/.test(entry))) {
    return null
  }
  return [...new Set(entries.map(Number))].sort((a, b) => a - b)
}

export const DEFAULT_CHANNEL_HEALTH_POLICY = {
  slow_after_seconds: 10,
  min_tokens_per_second: 10,
  consecutive_failures: 3,
  window_minutes: 10,
  failure_rate_percent: 0,
  min_samples: 20,
  ignored_status_code_input: DEFAULT_IGNORED_HEALTH_STATUS_CODES.join(', '),
  recovery_schedule_formula: '60 * 2 ^ failedRounds',
  recovery_timeout_seconds: 120,
  recovery_checks: 2,
} satisfies ChannelHealthPolicy & { ignored_status_code_input: string }

const channelHealthPolicySchema = z
  .object({
    slow_after_seconds: z.number().int().min(0).max(3600),
    min_tokens_per_second: z.number().min(0).max(10000),
    consecutive_failures: z.number().int().min(0).max(100),
    window_minutes: z.number().int().min(1).max(60),
    failure_rate_percent: z.number().int().min(0).max(100),
    min_samples: z.number().int().min(1).max(10000),
    ignored_status_code_input: z.string().refine(
      (input) => parseIgnoredHealthStatusCodes(input) !== null,
      INVALID_IGNORED_HEALTH_STATUS_CODES
    ),
    recovery_schedule_formula: z.string().trim().min(1, 'Enter a recovery schedule formula.').max(1024),
    recovery_timeout_seconds: z.number().int().min(1).max(600),
    recovery_checks: z.number().int().min(1).max(10),
  })
  .refine(
    (policy) =>
      (policy.slow_after_seconds === 0) === (policy.min_tokens_per_second === 0),
    { path: ['min_tokens_per_second'], message: 'Set both performance thresholds or set both to zero.' }
  )
  .refine(
    (policy) => policy.consecutive_failures > 0 || policy.failure_rate_percent > 0,
    { path: ['consecutive_failures'], message: 'Set a consecutive failure limit or a failure rate threshold.' }
  )

function recoveryFormulaForEditing(policy: ChannelHealthPolicy): string {
  if (policy.recovery_schedule_formula != null) {
    return policy.recovery_schedule_formula
  }
  const initialDelay = policy.recovery_delay_seconds ?? 0
  if (initialDelay === 0) return '0'
  const multiplier = policy.recovery_backoff_multiplier || 2
  const originalFormula = policy.recovery_backoff_formula?.trim()
  const retries = originalFormula
    ? originalFormula.replaceAll(/\binitialDelay\b/g, `${initialDelay}.0`)
    : `${initialDelay} * ${multiplier} ^ failedRounds`
  const cases = []
  if (originalFormula) cases.push(`  failedRounds == 0, ${initialDelay},`)
  if (policy.recovery_max_attempts) {
    cases.push(`  failedRounds >= ${policy.recovery_max_attempts}, 0,`)
  }
  return cases.length ? ['caseWhen(', ...cases, `  ${retries}`, ')'].join('\n') : retries
}

export function channelRecoveryScheduleSettings(
  formula: string,
  originalSetting?: string
): ChannelRecoverySchedule {
  const scheduleFormula = formula.trim()
  let original: ChannelHealthPolicy | undefined
  try {
    original = (JSON.parse(originalSetting || '{}') as ChannelSettings).health_policy
  } catch {
    // The form handles malformed channel settings separately.
  }
  if (original && original.recovery_schedule_formula == null &&
      scheduleFormula === recoveryFormulaForEditing(original)) {
    return {
      recovery_schedule_formula: undefined,
      recovery_delay_seconds: original.recovery_delay_seconds,
      recovery_backoff_multiplier: original.recovery_backoff_multiplier,
      recovery_backoff_formula: original.recovery_backoff_formula,
      recovery_max_attempts: original.recovery_max_attempts,
    }
  }
  return { recovery_schedule_formula: scheduleFormula }
}

function isOptionalProxyURL(value: string | undefined): boolean {
  const trimmedValue = value?.trim() || ''
  if (!trimmedValue) return true

  const schemeSeparatorIndex = trimmedValue.indexOf('://')
  if (schemeSeparatorIndex <= 0) return false

  const authorityAndSuffix = trimmedValue.slice(schemeSeparatorIndex + 3)
  const suffixIndex = authorityAndSuffix.search(/[/?#]/)
  if (suffixIndex >= 0 && authorityAndSuffix.slice(suffixIndex) !== '/') {
    return false
  }

  try {
    const parsedURL = new URL(trimmedValue)
    return (
      SUPPORTED_PROXY_PROTOCOLS.has(parsedURL.protocol) &&
      Boolean(parsedURL.hostname) &&
      parsedURL.port !== '0'
    )
  } catch {
    return false
  }
}

export function isOptionalCodexOAuthTokenURL(
  value: string | undefined
): boolean {
  const trimmed = value?.trim() || ''
  if (!trimmed) return true
  try {
    const url = new URL(trimmed)
    return (
      /^https?:\/\//.test(trimmed) &&
      Boolean(url.hostname) &&
      !url.username &&
      !url.password &&
      !trimmed.includes('?') &&
      !trimmed.includes('#') &&
      url.port !== '0'
    )
  } catch {
    return false
  }
}

export const HTTP_PROTOCOL_AUTO = 'auto'
export const HTTP_PROTOCOL_HTTP1 = 'http1'
export const MAX_HTTP2_CONNECTION_SHARDS = 8
export const DEFAULT_CHANNEL_AFFINITY_RETRIES = 1
export const MAX_CHANNEL_AFFINITY_RETRIES = 10

export function normalizeHttpProtocol(
  value: string | undefined | null
): 'auto' | 'http1' {
  const normalized = String(value || '')
    .trim()
    .toLowerCase()
  if (normalized === HTTP_PROTOCOL_HTTP1) {
    return HTTP_PROTOCOL_HTTP1
  }
  return HTTP_PROTOCOL_AUTO
}

export function normalizeHttp2ConnectionShards(
  value: number | undefined | null
): number {
  if (value == null || Number.isNaN(value) || value === 0) {
    return 1
  }
  if (value < 1) {
    return 1
  }
  if (value > MAX_HTTP2_CONNECTION_SHARDS) {
    return MAX_HTTP2_CONNECTION_SHARDS
  }
  return value
}

function parseOptionalJson(value: string | undefined): unknown {
  if (!value?.trim()) return undefined
  return JSON.parse(value)
}

function isJsonObjectValue(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

function isOptionalJsonObject(value: string | undefined): boolean {
  try {
    const parsed = parseOptionalJson(value)
    return parsed === undefined || isJsonObjectValue(parsed)
  } catch {
    return false
  }
}

function isOptionalModelMapping(value: string | undefined): boolean {
  try {
    const parsed = parseOptionalJson(value)
    if (parsed === undefined) return true
    if (!isJsonObjectValue(parsed)) return false
    return Object.values(parsed).every((item) => typeof item === 'string')
  } catch {
    return false
  }
}

function isOptionalStatusCodeMapping(value: string | undefined): boolean {
  try {
    const parsed = parseOptionalJson(value)
    if (parsed === undefined) return true
    if (!isJsonObjectValue(parsed)) return false
    return Object.entries(parsed).every(([from, to]) => {
      const fromCode = Number(from)
      const toCode = Number(to)
      return (
        Number.isInteger(fromCode) &&
        Number.isInteger(toCode) &&
        fromCode >= 100 &&
        fromCode <= 599 &&
        toCode >= 100 &&
        toCode <= 599
      )
    })
  } catch {
    return false
  }
}

function isCodexCredential(value: string | undefined): boolean {
  try {
    const parsed = parseOptionalJson(value)
    if (parsed === undefined) return true
    return (
      isJsonObjectValue(parsed) &&
      typeof parsed.access_token === 'string' &&
      parsed.access_token.trim().length > 0 &&
      typeof parsed.account_id === 'string' &&
      parsed.account_id.trim().length > 0
    )
  } catch {
    return false
  }
}

function isVertexJsonKey(value: string | undefined): boolean {
  try {
    const parsed = parseOptionalJson(value)
    if (parsed === undefined) return true
    if (Array.isArray(parsed)) {
      return parsed.every((item) => isJsonObjectValue(item))
    }
    return isJsonObjectValue(parsed)
  } catch {
    return false
  }
}

function addRequiredIssue(
  ctx: z.RefinementCtx,
  path: string,
  message: string
): void {
  ctx.addIssue({
    code: z.ZodIssueCode.custom,
    path: [path],
    message,
  })
}

export const channelFormSchema = z
  .object({
    name: z.string().min(1, ERROR_MESSAGES.REQUIRED_NAME),
    type: z.number().min(0, ERROR_MESSAGES.REQUIRED_TYPE),
    base_url: z.string().optional(),
    key: z.string(),
    openai_organization: z.string().optional(),
    models: z.string().min(1, ERROR_MESSAGES.REQUIRED_MODELS),
    group: z.array(z.string()).min(1, ERROR_MESSAGES.REQUIRED_GROUP),
    model_mapping: z
      .string()
      .optional()
      .refine(
        isOptionalModelMapping,
        'Model mapping must be a JSON object with string values'
      ),
    priority: z.number().optional(),
    weight: z.number().optional(),
    test_model: z.string().optional(),
    test_endpoint_type: z.enum([
      'auto',
      'openai',
      'openai-response',
      'openai-response-compact',
      'anthropic',
      'gemini',
      'jina-rerank',
      'image-generation',
      'embeddings',
    ]),
    test_request_body: z
      .string()
      .max(65536, 'Custom test request body must not exceed 64 KiB')
      .optional()
      .refine(isOptionalJsonObject, ERROR_MESSAGES.INVALID_JSON),
    auto_ban: z.number().optional(),
    status: z.number(),
    status_code_mapping: z
      .string()
      .optional()
      .refine(
        isOptionalStatusCodeMapping,
        'Status code mapping must use valid HTTP status codes'
      ),
    tag: z.string().optional(),
    remark: z
      .string()
      .max(255, 'Remark must be less than 255 characters')
      .optional(),
    setting: z
      .string()
      .optional()
      .refine(isOptionalJsonObject, ERROR_MESSAGES.INVALID_JSON),
    param_override: z
      .string()
      .optional()
      .refine(isOptionalJsonObject, ERROR_MESSAGES.INVALID_JSON),
    header_override: z
      .string()
      .optional()
      .refine(isOptionalJsonObject, ERROR_MESSAGES.INVALID_JSON),
    settings: z
      .string()
      .optional()
      .refine(isOptionalJsonObject, ERROR_MESSAGES.INVALID_JSON),
    advanced_custom: z.string().optional(),
    other: z.string().optional(),
    // Multi-key options (not sent to backend directly)
    multi_key_mode: z.enum(['single', 'batch', 'multi_to_single']).optional(),
    multi_key_type: z.enum(['random', 'polling']).optional(),
    batch_add_set_key_prefix_2_name: z.boolean().optional(),
    key_mode: z.enum(['append', 'replace']).optional(), // For editing multi-key channels
    // Channel extra settings (stored in setting JSON, not sent directly)
    force_format: z.boolean().optional(),
    thinking_to_content: z.boolean().optional(),
    proxy: z
      .string()
      .optional()
      .refine(isOptionalProxyURL, ERROR_MESSAGES.INVALID_PROXY),
    codex_oauth_token_url: z
      .string()
      .trim()
      .optional()
      .refine(
        isOptionalCodexOAuthTokenURL,
        'Enter a complete HTTP or HTTPS OAuth token URL without credentials, query or fragment.'
      ),
    billing_ratio: z
      .number()
      .min(0.01, ERROR_MESSAGES.INVALID_BILLING_RATIO)
      .max(1000, ERROR_MESSAGES.INVALID_BILLING_RATIO)
      .refine(
        (value) => Math.round(value * 100) / 100 === value,
        ERROR_MESSAGES.INVALID_BILLING_RATIO
      )
      .optional(),
    http_protocol: z.enum(['auto', 'http1']).optional(),
    http2_connection_shards: z.number().int().optional(),
    affinity_retry_count: z.number().optional(),
    pass_through_body_enabled: z.boolean().optional(),
    disable_channel_affinity: z.boolean().optional(),
    channel_affinity: channelAffinityPolicySchema.optional(),
    upstream_affinity_key_window_minutes: z.number().int().nonnegative().optional(),
    request_override_rules_json: z.string().refine((value) => {
      if (!value.trim()) return true
      try {
        return requestOverrideRulesSchema.safeParse(JSON.parse(value)).success
      } catch {
        return false
      }
    }, 'Enter a JSON array of valid request override rules.').optional(),
    health_policy: channelHealthPolicySchema.optional(),
    chat_to_responses_mode: z.enum(['off', 'all', 'selected']).optional(),
    chat_to_responses_models: z.array(z.string()).optional(),
    system_prompt: z.string().optional(),
    system_prompt_override: z.boolean().optional(),
    // Type-specific settings (stored in settings JSON)
    is_enterprise_account: z.boolean().optional(), // OpenRouter specific
    vertex_key_type: z.enum(['json', 'api_key']).optional(), // Vertex AI specific
    aws_key_type: z.enum(['ak_sk', 'api_key']).optional(), // AWS specific
    azure_responses_version: z.string().optional(), // Azure specific
    // Field passthrough controls (stored in settings JSON)
    allow_service_tier: z.boolean().optional(), // OpenAI/Anthropic
    disable_store: z.boolean().optional(), // OpenAI only
    allow_safety_identifier: z.boolean().optional(), // OpenAI only
    allow_include_obfuscation: z.boolean().optional(), // OpenAI: include usage obfuscation
    allow_inference_geo: z.boolean().optional(), // OpenAI/Anthropic: inference geography
    allow_speed: z.boolean().optional(), // Anthropic: speed mode control
    claude_beta_query: z.boolean().optional(), // Anthropic: beta query passthrough
    disable_task_polling_sleep: z.boolean().optional(),
    // Upstream model update settings (stored in settings JSON)
    upstream_model_update_check_enabled: z.boolean().optional(),
    upstream_model_update_auto_sync_enabled: z.boolean().optional(),
    upstream_model_update_ignored_models: z.string().optional(),
  })
  .superRefine((data, ctx) => {
    const retryCount = data.affinity_retry_count ?? DEFAULT_CHANNEL_AFFINITY_RETRIES
    if (
      data.channel_affinity?.enabled &&
      (!Number.isSafeInteger(retryCount) ||
        retryCount < 0 ||
        retryCount > MAX_CHANNEL_AFFINITY_RETRIES)
    ) {
      ctx.addIssue({
        code: 'custom',
        path: ['affinity_retry_count'],
        message: 'Enter a retry count from 0 to 10.',
      })
    }

    if (
      [3, 8, 36, 45, CHANNEL_TYPE_NEW_API].includes(data.type) &&
      !data.base_url?.trim()
    ) {
      addRequiredIssue(
        ctx,
        'base_url',
        'Base URL is required for this channel type'
      )
    }

    if (data.type === CHANNEL_TYPE_ADVANCED_CUSTOM) {
      const advancedCustomConfig = parseAdvancedCustomConfig(
        data.advanced_custom
      )
      const advancedCustomError =
        validateAdvancedCustomConfig(advancedCustomConfig)
      if (advancedCustomError) {
        addRequiredIssue(ctx, 'advanced_custom', advancedCustomError.message)
      }
      if (
        advancedCustomConfigUsesRelativeUpstreamPath(advancedCustomConfig) &&
        !data.base_url?.trim()
      ) {
        addRequiredIssue(
          ctx,
          'base_url',
          'Base URL is required when an advanced route uses an upstream path'
        )
      }
      if (
        data.upstream_model_update_check_enabled === true &&
        !hasValidAdvancedCustomModelListRoute(advancedCustomConfig)
      ) {
        addRequiredIssue(
          ctx,
          'upstream_model_update_check_enabled',
          'OpenAI Models route is required to enable upstream model checks'
        )
      }
    }

    if ([3, 18, 21, 39, 41, 49].includes(data.type) && !data.other?.trim()) {
      addRequiredIssue(
        ctx,
        'other',
        'This channel type requires additional configuration'
      )
    }

    if (data.type === 57) {
      if (data.multi_key_mode && data.multi_key_mode !== 'single') {
        addRequiredIssue(
          ctx,
          'multi_key_mode',
          'Codex channels do not support batch creation'
        )
      }
      if (data.key?.trim() && !isCodexCredential(data.key)) {
        addRequiredIssue(
          ctx,
          'key',
          'Codex credential must be a JSON object with access_token and account_id'
        )
      }
    }

    if (
      data.type === 41 &&
      data.vertex_key_type === 'json' &&
      data.key?.trim() &&
      !isVertexJsonKey(data.key)
    ) {
      addRequiredIssue(
        ctx,
        'key',
        'Vertex AI service account key must be valid JSON'
      )
    }

    if (
      data.type === 41 &&
      data.vertex_key_type === 'api_key' &&
      data.multi_key_mode &&
      data.multi_key_mode !== 'single'
    ) {
      addRequiredIssue(
        ctx,
        'multi_key_mode',
        'Vertex AI API Key mode does not support batch creation'
      )
    }

    if (data.chat_to_responses_mode === 'selected') {
      const available = parseModels(data.models)
      if (
        !data.chat_to_responses_models?.some((model) =>
          available.includes(model)
        )
      ) {
        addRequiredIssue(
          ctx,
          'chat_to_responses_models',
          'Select at least one available model'
        )
      }
    }

    const protocol = normalizeHttpProtocol(data.http_protocol)
    const shards = data.http2_connection_shards ?? 1
    if (shards < 1 || shards > MAX_HTTP2_CONNECTION_SHARDS) {
      addRequiredIssue(
        ctx,
        'http2_connection_shards',
        ERROR_MESSAGES.INVALID_HTTP2_CONNECTION_SHARDS
      )
    }
    if (protocol === HTTP_PROTOCOL_HTTP1 && shards > 1) {
      addRequiredIssue(
        ctx,
        'http2_connection_shards',
        ERROR_MESSAGES.INVALID_HTTP1_WITH_SHARDS
      )
    }
  })

export type ChannelFormValues = z.infer<typeof channelFormSchema>

// ============================================================================
// Default Form Values
// ============================================================================

export const CHANNEL_FORM_DEFAULT_VALUES: ChannelFormValues = {
  name: '',
  type: 1,
  base_url: '',
  key: '',
  openai_organization: '',
  models: '',
  group: ['default'],
  model_mapping: '',
  priority: 0,
  weight: 0,
  test_model: '',
  test_endpoint_type: 'auto',
  test_request_body: '',
  auto_ban: 1,
  status: CHANNEL_STATUS.ENABLED,
  status_code_mapping: '',
  tag: '',
  remark: '',
  setting: '',
  param_override: '',
  header_override: '',
  settings: '{}',
  other: '',
  multi_key_mode: 'single',
  multi_key_type: 'random',
  batch_add_set_key_prefix_2_name: false,
  key_mode: 'append',
  // Channel extra settings
  force_format: false,
  thinking_to_content: false,
  proxy: '',
  codex_oauth_token_url: '',
  http_protocol: HTTP_PROTOCOL_AUTO,
  http2_connection_shards: 1,
  affinity_retry_count: DEFAULT_CHANNEL_AFFINITY_RETRIES,
  disable_channel_affinity: false,
  channel_affinity: DEFAULT_CHANNEL_AFFINITY_POLICY,
  upstream_affinity_key_window_minutes: 0,
  pass_through_body_enabled: false,
  chat_to_responses_mode: 'off',
  chat_to_responses_models: [],
  system_prompt: '',
  system_prompt_override: false,
  // Type-specific settings
  is_enterprise_account: false,
  vertex_key_type: 'json',
  aws_key_type: 'ak_sk',
  azure_responses_version: '',
  // Field passthrough controls
  allow_service_tier: false,
  disable_store: false,
  allow_safety_identifier: false,
  allow_include_obfuscation: false,
  allow_inference_geo: false,
  allow_speed: false,
  claude_beta_query: false,
  disable_task_polling_sleep: false,
  upstream_model_update_check_enabled: false,
  upstream_model_update_auto_sync_enabled: false,
  upstream_model_update_ignored_models: '',
  advanced_custom: '',
}

// ============================================================================
// Transform Functions
// ============================================================================

/**
 * Transform Channel from API to Form default values
 */
export function transformChannelToFormDefaults(
  channel: Channel
): ChannelFormValues {
  // Parse channel extra settings from setting field
  let extraSettings = {
    force_format: false,
    thinking_to_content: false,
    proxy: '',
    codex_oauth_token_url: '',
    billing_ratio: undefined as number | undefined,
    http_protocol: HTTP_PROTOCOL_AUTO as 'auto' | 'http1',
    http2_connection_shards: 1,
    affinity_retry_count: DEFAULT_CHANNEL_AFFINITY_RETRIES,
    disable_channel_affinity: false,
    channel_affinity: DEFAULT_CHANNEL_AFFINITY_POLICY as ChannelAffinityPolicy,
    upstream_affinity_key_window_minutes: 0,
    request_override_rules_json: '',
    health_policy: undefined as ChannelFormValues['health_policy'],
    pass_through_body_enabled: false,
    chat_to_responses_mode: 'off' as NonNullable<
      ChannelFormValues['chat_to_responses_mode']
    >,
    chat_to_responses_models: [] as string[],
    system_prompt: '',
    system_prompt_override: false,
  }

  if (channel.setting) {
    try {
      const parsed: ChannelSettings = JSON.parse(channel.setting)
      const compatibility = parsed.chat_completions_to_responses
      const protocol = normalizeHttpProtocol(parsed.http_protocol)
      const shards = normalizeHttp2ConnectionShards(
        parsed.http2_connection_shards
      )
      extraSettings = {
        force_format: parsed.force_format || false,
        thinking_to_content: parsed.thinking_to_content || false,
        proxy: parsed.proxy || '',
        codex_oauth_token_url: parsed.codex_oauth_token_url || '',
        billing_ratio: parsed.billing_ratio ?? undefined,
        http_protocol: protocol,
        http2_connection_shards: protocol === HTTP_PROTOCOL_HTTP1 ? 1 : shards,
        affinity_retry_count:
          parsed.affinity_retry_count ?? DEFAULT_CHANNEL_AFFINITY_RETRIES,
        disable_channel_affinity: parsed.disable_channel_affinity ?? false,
        channel_affinity: parsed.channel_affinity ?? DEFAULT_CHANNEL_AFFINITY_POLICY,
        upstream_affinity_key_window_minutes:
          parsed.upstream_affinity_key_window_minutes ?? 0,
        request_override_rules_json: parsed.request_override_rules?.length
          ? JSON.stringify(parsed.request_override_rules, null, 2)
          : '',
        health_policy: parsed.health_policy
          ? {
              slow_after_seconds: parsed.health_policy.slow_after_seconds,
              min_tokens_per_second: parsed.health_policy.min_tokens_per_second,
              consecutive_failures: parsed.health_policy.consecutive_failures,
              window_minutes: parsed.health_policy.window_minutes,
              failure_rate_percent: parsed.health_policy.failure_rate_percent,
              min_samples: parsed.health_policy.min_samples,
              ignored_status_code_input: (
                parsed.health_policy.ignored_status_codes ??
                DEFAULT_IGNORED_HEALTH_STATUS_CODES
              ).join(', '),
              recovery_timeout_seconds: parsed.health_policy.recovery_timeout_seconds,
              recovery_checks: parsed.health_policy.recovery_checks,
              recovery_schedule_formula: recoveryFormulaForEditing(parsed.health_policy),
            }
          : undefined,
        pass_through_body_enabled: parsed.pass_through_body_enabled || false,
        chat_to_responses_mode: compatibility?.mode ?? 'off',
        chat_to_responses_models: compatibility?.models ?? [],
        system_prompt: parsed.system_prompt || '',
        system_prompt_override: parsed.system_prompt_override || false,
      }
    } catch (error) {
      // eslint-disable-next-line no-console
      console.error('Failed to parse channel setting:', error)
    }
  }

  // Parse type-specific settings from settings field
  let vertexKeyType: 'json' | 'api_key' = 'json'
  let azureResponsesVersion = ''
  let isEnterpriseAccount = false
  let awsKeyType: 'ak_sk' | 'api_key' = 'ak_sk'
  let allowServiceTier = false
  let disableStore = false
  let allowSafetyIdentifier = false
  let allowIncludeObfuscation = false
  let allowInferenceGeo = false
  let allowSpeed = false
  let claudeBetaQuery = false
  let disableTaskPollingSleep = false
  let upstreamModelUpdateCheckEnabled = false
  let upstreamModelUpdateAutoSyncEnabled = false
  let upstreamModelUpdateIgnoredModels = ''
  let advancedCustom = ''

  if (channel.settings) {
    try {
      const parsed = JSON.parse(channel.settings)
      vertexKeyType = parsed.vertex_key_type || 'json'
      azureResponsesVersion = parsed.azure_responses_version || ''
      isEnterpriseAccount = parsed.openrouter_enterprise === true
      awsKeyType = parsed.aws_key_type || 'ak_sk'
      allowServiceTier = parsed.allow_service_tier === true
      disableStore = parsed.disable_store === true
      allowSafetyIdentifier = parsed.allow_safety_identifier === true
      allowIncludeObfuscation = parsed.allow_include_obfuscation === true
      allowInferenceGeo = parsed.allow_inference_geo === true
      allowSpeed = parsed.allow_speed === true
      claudeBetaQuery = parsed.claude_beta_query === true
      disableTaskPollingSleep = parsed.disable_task_polling_sleep === true
      upstreamModelUpdateCheckEnabled =
        parsed.upstream_model_update_check_enabled === true
      upstreamModelUpdateAutoSyncEnabled =
        parsed.upstream_model_update_auto_sync_enabled === true
      upstreamModelUpdateIgnoredModels = Array.isArray(
        parsed.upstream_model_update_ignored_models
      )
        ? parsed.upstream_model_update_ignored_models.join(',')
        : ''
      if (parsed.advanced_custom) {
        advancedCustom = stringifyAdvancedCustomConfig(parsed.advanced_custom)
      }
    } catch (error) {
      // eslint-disable-next-line no-console
      console.error('Failed to parse channel settings:', error)
    }
  }

  return {
    name: channel.name || '',
    type: channel.type,
    base_url: channel.base_url || '',
    key: '', // Never populate key from backend for security
    openai_organization: channel.openai_organization || '',
    models: channel.models || '',
    group: parseGroups(channel.group || 'default'),
    model_mapping: channel.model_mapping || '',
    priority: channel.priority || 0,
    weight: channel.weight || 0,
    test_model: channel.test_model || '',
    test_endpoint_type: (channel.test_endpoint_type ||
      'auto') as ChannelFormValues['test_endpoint_type'],
    test_request_body: channel.test_request_body || '',
    auto_ban: channel.auto_ban ?? 1,
    status: channel.status,
    status_code_mapping: channel.status_code_mapping || '',
    tag: channel.tag || '',
    remark: channel.remark || '',
    setting: channel.setting || '',
    param_override: channel.param_override || '',
    header_override: channel.header_override || '',
    settings: channel.settings || '{}',
    other: channel.other || '',
    multi_key_mode: 'single',
    multi_key_type: channel.channel_info.multi_key_mode || 'random',
    batch_add_set_key_prefix_2_name: false,
    key_mode: 'append', // Default to append mode for editing multi-key channels
    // Channel extra settings
    ...extraSettings,
    // Type-specific settings
    is_enterprise_account: isEnterpriseAccount,
    vertex_key_type: vertexKeyType,
    azure_responses_version: azureResponsesVersion,
    aws_key_type: awsKeyType,
    allow_service_tier: allowServiceTier,
    disable_store: disableStore,
    allow_include_obfuscation: allowIncludeObfuscation,
    allow_inference_geo: allowInferenceGeo,
    allow_speed: allowSpeed,
    claude_beta_query: claudeBetaQuery,
    disable_task_polling_sleep: disableTaskPollingSleep,
    allow_safety_identifier: allowSafetyIdentifier,
    upstream_model_update_check_enabled: upstreamModelUpdateCheckEnabled,
    upstream_model_update_auto_sync_enabled: upstreamModelUpdateAutoSyncEnabled,
    upstream_model_update_ignored_models: upstreamModelUpdateIgnoredModels,
    advanced_custom: advancedCustom,
  }
}

/**
 * Build the setting JSON string from form extra settings
 */
export function buildSettingJSON(formData: ChannelFormValues): string {
  const settingObj: Record<string, unknown> = {
    force_format: formData.force_format || false,
    thinking_to_content: formData.thinking_to_content || false,
    proxy: formData.proxy?.trim() || '',
    pass_through_body_enabled: formData.pass_through_body_enabled || false,
    system_prompt: formData.system_prompt || '',
    system_prompt_override: formData.system_prompt_override || false,
  }

  if (formData.type === 57 && formData.codex_oauth_token_url?.trim()) {
    settingObj.codex_oauth_token_url = formData.codex_oauth_token_url.trim()
  }

  if (formData.billing_ratio != null && formData.billing_ratio !== 1) {
    settingObj.billing_ratio = formData.billing_ratio
  }
  if (formData.disable_channel_affinity) {
    settingObj.disable_channel_affinity = true
  }
  let originalSettings: ChannelSettings = {}
  try {
    originalSettings = JSON.parse(formData.setting || '{}') || {}
  } catch {
    // A malformed previous value has no settings to carry forward.
  }
  const retryCount =
    formData.channel_affinity?.enabled || !formData.channel_affinity
      ? formData.affinity_retry_count
      : originalSettings.affinity_retry_count
  if (retryCount != null && retryCount !== DEFAULT_CHANNEL_AFFINITY_RETRIES) {
    settingObj.affinity_retry_count = retryCount
  }
  const requestOverrideRules =
    formData.request_override_rules_json === undefined
      ? originalSettings.request_override_rules
      : JSON.parse(formData.request_override_rules_json.trim() || '[]')
  if (requestOverrideRules?.length) {
    settingObj.request_override_rules = requestOverrideRules
  }
  if (formData.channel_affinity?.enabled) {
    settingObj.channel_affinity = formData.channel_affinity
  } else if (originalSettings.channel_affinity || formData.channel_affinity) {
    settingObj.channel_affinity = {
      ...(originalSettings.channel_affinity || DEFAULT_CHANNEL_AFFINITY_POLICY),
      enabled: false,
    }
  }
  const upstreamWindowMinutes = formData.upstream_affinity_key_window_minutes
  if (upstreamWindowMinutes) {
    settingObj.upstream_affinity_key_window_minutes = upstreamWindowMinutes
  }
  if (formData.health_policy) {
    const { ignored_status_code_input: ignoredStatusInput, ...policy } =
      formData.health_policy
    const statusCodes = parseIgnoredHealthStatusCodes(ignoredStatusInput)
    if (statusCodes === null) {
      throw new Error(INVALID_IGNORED_HEALTH_STATUS_CODES)
    }
    const defaultStatusCodes =
      statusCodes.length === DEFAULT_IGNORED_HEALTH_STATUS_CODES.length &&
      statusCodes.every((code, index) => code === DEFAULT_IGNORED_HEALTH_STATUS_CODES[index])
    settingObj.health_policy = {
      ...policy,
      ignored_status_codes: defaultStatusCodes ? undefined : statusCodes,
      ...channelRecoveryScheduleSettings(
        policy.recovery_schedule_formula,
        formData.setting
      ),
    }
  }

  const protocol = normalizeHttpProtocol(formData.http_protocol)
  const shards =
    protocol === HTTP_PROTOCOL_HTTP1
      ? 1
      : normalizeHttp2ConnectionShards(formData.http2_connection_shards)

  if (formData.chat_to_responses_mode === 'all') {
    settingObj.chat_completions_to_responses = { mode: 'all' }
  } else if (formData.chat_to_responses_mode === 'selected') {
    const available = parseModels(formData.models)
    settingObj.chat_completions_to_responses = {
      mode: 'selected',
      models: formData.chat_to_responses_models?.filter((model) =>
        available.includes(model)
      ),
    }
  }

  // Omit defaults so unchanged channels keep equivalent JSON.
  if (protocol === HTTP_PROTOCOL_HTTP1) {
    settingObj.http_protocol = HTTP_PROTOCOL_HTTP1
  } else if (shards > 1) {
    settingObj.http2_connection_shards = shards
  }

  return JSON.stringify(settingObj)
}

/**
 * Build the settings JSON string (for type-specific config like vertex_key_type)
 */
function buildSettingsJSON(formData: ChannelFormValues): string {
  let settingsObj: Record<string, unknown> = {}

  // Try to parse existing settings first
  if (formData.settings && formData.settings !== '{}') {
    try {
      settingsObj = JSON.parse(formData.settings)
    } catch (error) {
      // eslint-disable-next-line no-console
      console.error('Failed to parse existing settings:', error)
    }
  }

  // Add vertex_key_type for Vertex AI channels (type 41)
  if (formData.type === 41) {
    settingsObj.vertex_key_type = formData.vertex_key_type || 'json'
  } else if ('vertex_key_type' in settingsObj) {
    delete settingsObj.vertex_key_type
  }

  // Add azure_responses_version for Azure channels (type 3)
  if (formData.type === 3 && formData.azure_responses_version) {
    settingsObj.azure_responses_version = formData.azure_responses_version
  } else if ('azure_responses_version' in settingsObj) {
    delete settingsObj.azure_responses_version
  }

  // Add enterprise account setting for OpenRouter (type 20)
  if (formData.type === 20) {
    settingsObj.openrouter_enterprise = formData.is_enterprise_account === true
  } else if ('openrouter_enterprise' in settingsObj) {
    delete settingsObj.openrouter_enterprise
  }

  // Add aws_key_type for AWS channels (type 33)
  if (formData.type === 33) {
    settingsObj.aws_key_type = formData.aws_key_type || 'ak_sk'
  } else if ('aws_key_type' in settingsObj) {
    delete settingsObj.aws_key_type
  }

  // Field passthrough controls:
  // - OpenAI (type 1) and Anthropic (type 14): allow_service_tier
  // - OpenAI only: disable_store, allow_safety_identifier
  if (formData.type === 1 || formData.type === 14 || formData.type === 57) {
    settingsObj.allow_service_tier = formData.allow_service_tier === true
  } else if ('allow_service_tier' in settingsObj) {
    delete settingsObj.allow_service_tier
  }

  if (formData.type === 1 || formData.type === 57) {
    settingsObj.disable_store = formData.disable_store === true
    settingsObj.allow_safety_identifier =
      formData.allow_safety_identifier === true
    settingsObj.allow_include_obfuscation =
      formData.allow_include_obfuscation === true
    settingsObj.allow_inference_geo = formData.allow_inference_geo === true
  } else {
    if ('disable_store' in settingsObj) {
      delete settingsObj.disable_store
    }
    if ('allow_safety_identifier' in settingsObj) {
      delete settingsObj.allow_safety_identifier
    }
    if ('allow_include_obfuscation' in settingsObj) {
      delete settingsObj.allow_include_obfuscation
    }
    if (formData.type !== 14 && 'allow_inference_geo' in settingsObj) {
      delete settingsObj.allow_inference_geo
    }
  }

  // Anthropic (type 14): claude_beta_query, allow_inference_geo, allow_speed
  if (formData.type === 14) {
    settingsObj.allow_inference_geo = formData.allow_inference_geo === true
    settingsObj.allow_speed = formData.allow_speed === true
    settingsObj.claude_beta_query = formData.claude_beta_query === true
  } else {
    if ('allow_speed' in settingsObj) {
      delete settingsObj.allow_speed
    }
    if ('claude_beta_query' in settingsObj) {
      delete settingsObj.claude_beta_query
    }
  }

  settingsObj.disable_task_polling_sleep =
    formData.disable_task_polling_sleep === true

  // Upstream model update settings (for model-fetchable channel types)
  if (MODEL_FETCHABLE_TYPES.has(formData.type)) {
    settingsObj.upstream_model_update_check_enabled =
      formData.upstream_model_update_check_enabled === true
    settingsObj.upstream_model_update_auto_sync_enabled =
      settingsObj.upstream_model_update_check_enabled === true &&
      formData.upstream_model_update_auto_sync_enabled === true
    settingsObj.upstream_model_update_ignored_models = [
      ...new Set(
        String(formData.upstream_model_update_ignored_models || '')
          .split(',')
          .map((model) => model.trim())
          .filter(Boolean)
      ),
    ]
    if (
      !Array.isArray(settingsObj.upstream_model_update_last_detected_models) ||
      settingsObj.upstream_model_update_check_enabled !== true
    ) {
      settingsObj.upstream_model_update_last_detected_models = []
    }
    if (typeof settingsObj.upstream_model_update_last_check_time !== 'number') {
      settingsObj.upstream_model_update_last_check_time = 0
    }
  }

  if (formData.type === CHANNEL_TYPE_ADVANCED_CUSTOM) {
    const advancedCustomConfig = parseAdvancedCustomConfig(
      formData.advanced_custom
    )
    if (advancedCustomConfig) {
      settingsObj.advanced_custom = advancedCustomConfig
    }
  } else if ('advanced_custom' in settingsObj) {
    delete settingsObj.advanced_custom
  }

  return JSON.stringify(settingsObj)
}

function normalizeBaseUrl(value: string | undefined): string {
  return String(value || '')
    .trim()
    .replace(/\/+$/, '')
}

/**
 * Transform form data to API payload for creating channel
 */
export function transformFormDataToCreatePayload(formData: ChannelFormValues): {
  mode: 'single' | 'batch' | 'multi_to_single'
  multi_key_mode?: 'random' | 'polling'
  batch_add_set_key_prefix_2_name?: boolean
  channel: Partial<Channel>
} {
  const mode = formData.multi_key_mode || 'single'

  const channel: Partial<Channel> = {
    name: formData.name,
    type: formData.type,
    base_url: normalizeBaseUrl(formData.base_url) || null,
    key: formData.key,
    openai_organization: formData.openai_organization || null,
    models: formData.models,
    group: formatGroups(formData.group),
    model_mapping: formData.model_mapping || null,
    priority: formData.priority || null,
    weight: formData.weight || null,
    test_model: formData.test_model || null,
    test_endpoint_type:
      formData.test_endpoint_type === 'auto'
        ? null
        : formData.test_endpoint_type || null,
    test_request_body: formData.test_request_body || null,
    auto_ban: formData.auto_ban ?? 1,
    status: formData.status,
    status_code_mapping: formData.status_code_mapping || null,
    tag: formData.tag || null,
    remark: formData.remark || '',
    setting: buildSettingJSON(formData),
    param_override: formData.param_override || null,
    header_override: formData.header_override || null,
    settings: buildSettingsJSON(formData),
    other: formData.other || '',
  }

  // Clean up empty strings to null for optional fields
  Object.keys(channel).forEach((key) => {
    if (channel[key as keyof typeof channel] === '') {
      ;(channel as Record<string, unknown>)[key] = null
    }
  })

  return {
    mode,
    multi_key_mode:
      mode === 'multi_to_single' ? formData.multi_key_type : undefined,
    batch_add_set_key_prefix_2_name:
      mode === 'batch' ? formData.batch_add_set_key_prefix_2_name : undefined,
    channel,
  }
}

/**
 * Transform form data to API payload for updating channel
 */
export function transformFormDataToUpdatePayload(
  formData: ChannelFormValues,
  channelId: number
): Partial<Channel> {
  const payload: Partial<Channel> = {
    id: channelId,
    name: formData.name,
    type: formData.type,
    base_url: normalizeBaseUrl(formData.base_url) || null,
    openai_organization: formData.openai_organization || null,
    models: formData.models,
    group: formatGroups(formData.group),
    model_mapping: formData.model_mapping || null,
    priority: formData.priority ?? 0,
    weight: formData.weight ?? 0,
    test_model: formData.test_model || null,
    test_endpoint_type:
      formData.test_endpoint_type === 'auto'
        ? null
        : formData.test_endpoint_type || null,
    test_request_body: formData.test_request_body || null,
    auto_ban: formData.auto_ban ?? 1,
    status_code_mapping: formData.status_code_mapping || null,
    tag: formData.tag || null,
    remark: formData.remark || '',
    setting: buildSettingJSON(formData),
    param_override: formData.param_override || null,
    header_override: formData.header_override || null,
    settings: buildSettingsJSON(formData),
    other: formData.other || '',
  }

  // Only include key if it was changed (not empty)
  if (formData.key && formData.key.trim()) {
    payload.key = formData.key
  }

  // Clean up empty strings to null for optional fields
  Object.keys(payload).forEach((key) => {
    if (payload[key as keyof typeof payload] === '') {
      ;(payload as Record<string, unknown>)[key] = null
    }
  })

  // Send explicit empty strings for nullable fields so GORM updates can clear them.
  payload.base_url = normalizeBaseUrl(formData.base_url) || ''
  payload.openai_organization = formData.openai_organization || ''
  payload.test_model = formData.test_model || ''
  payload.test_endpoint_type =
    formData.test_endpoint_type === 'auto'
      ? ''
      : formData.test_endpoint_type || ''
  payload.test_request_body = formData.test_request_body || ''
  payload.tag = formData.tag || ''
  payload.remark = formData.remark || ''
  payload.model_mapping = formData.model_mapping || ''
  payload.status_code_mapping = formData.status_code_mapping || ''
  payload.param_override = formData.param_override || ''
  payload.header_override = formData.header_override || ''

  return payload
}

// ============================================================================
// Validation Helpers
// ============================================================================

/**
 * Validate JSON string
 */
export function validateJSON(value: string): boolean {
  if (!value || value.trim() === '') return true
  try {
    JSON.parse(value)
    return true
  } catch {
    return false
  }
}

/**
 * Validate model mapping format
 */
export function validateModelMapping(value: string): boolean {
  if (!value || value.trim() === '') return true
  return validateJSON(value)
}

/**
 * Parse models string to array
 */
export function parseModels(models: string): string[] {
  if (!models) return []
  return models
    .split(',')
    .map((m) => m.trim())
    .filter((m) => m.length > 0)
}

/**
 * Parse groups string to array
 */
export function parseGroups(groups: string): string[] {
  if (!groups) return []
  return groups
    .split(',')
    .map((g) => g.trim())
    .filter((g) => g.length > 0)
}

/**
 * Format models array to string
 */
export function formatModels(models: string[]): string {
  return models.join(',')
}

/**
 * Format groups array to string
 */
export function formatGroups(groups: string[]): string {
  return groups.join(',')
}
