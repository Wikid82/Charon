import { describe, it, expect, vi, beforeEach } from 'vitest'


import client from '../client'
import {
  PROVIDER_TYPE_META,
  isSupportedNotificationProviderType,
  providerSupportsJSONTemplates,
  providerTokenLabelKey,
  providerTokenPlaceholderKey,
  providerUrlPlaceholder,
  providerUserEntersToken,
} from '../notificationProviderMeta'
import { createProvider, SUPPORTED_NOTIFICATION_PROVIDER_TYPES, testProvider } from '../notifications'

import type { TFunction } from 'i18next'

vi.mock('../client', () => ({
  default: {
    get: vi.fn(),
    post: vi.fn(),
    put: vi.fn(),
    delete: vi.fn(),
  },
}))

const mockedClient = vi.mocked(client)

const translate = ((key: string) => `translated:${key}`) as unknown as TFunction

const SUPPORTED_TYPES = ['discord', 'gotify', 'webhook', 'email', 'telegram', 'slack', 'pushover', 'ntfy', 'pinglet', 'webpush']

describe('provider type metadata', () => {
  beforeEach(() => {
    vi.resetAllMocks()
  })

  it('has exactly the supported provider types as its keys', () => {
    expect([...SUPPORTED_NOTIFICATION_PROVIDER_TYPES].sort()).toEqual([...SUPPORTED_TYPES].sort())
    expect(Object.keys(PROVIDER_TYPE_META).sort()).toEqual([...SUPPORTED_TYPES].sort())
  })

  it('expects lower-case input for the type guard', () => {
    expect(isSupportedNotificationProviderType('ntfy')).toBe(true)
    expect(isSupportedNotificationProviderType('NTFY')).toBe(false)
    expect(isSupportedNotificationProviderType('pinglet')).toBe(true)
    expect(isSupportedNotificationProviderType('PINGLET')).toBe(false)
    expect(isSupportedNotificationProviderType(undefined)).toBe(false)
    expect(isSupportedNotificationProviderType('toString')).toBe(false)
  })

  it.each(['gotify', 'telegram', 'slack', 'pushover', 'ntfy', 'pinglet'])('%s lets the user enter a token', (type) => {
    expect(providerUserEntersToken(type)).toBe(true)
  })

  it.each(['webpush', 'discord', 'email', 'webhook'])('%s does not show a token field', (type) => {
    expect(providerUserEntersToken(type)).toBe(false)
  })

  it('treats unknown and missing types as having no token field', () => {
    expect(providerUserEntersToken(undefined)).toBe(false)
    expect(providerUserEntersToken('unknown')).toBe(false)
  })

  it('matches token visibility case-insensitively', () => {
    expect(providerUserEntersToken('GOTIFY')).toBe(true)
    expect(providerUserEntersToken('Discord')).toBe(false)
  })

  it('enables JSON templates for every type except email', () => {
    for (const type of SUPPORTED_TYPES) {
      expect(providerSupportsJSONTemplates(type)).toBe(type !== 'email')
    }
    expect(providerSupportsJSONTemplates(undefined)).toBe(false)
    expect(providerSupportsJSONTemplates('unknown')).toBe(false)
    expect(providerSupportsJSONTemplates('Slack')).toBe(true)
  })

  it('returns the per-type token label keys', () => {
    expect(providerTokenLabelKey('gotify')).toBe('notificationProviders.gotifyToken')
    expect(providerTokenLabelKey('telegram')).toBe('notificationProviders.telegramBotToken')
    expect(providerTokenLabelKey('slack')).toBe('notificationProviders.slackWebhookUrl')
    expect(providerTokenLabelKey('pushover')).toBe('notificationProviders.pushoverApiToken')
    expect(providerTokenLabelKey('ntfy')).toBe('notificationProviders.ntfyAccessToken')
  })

  it('falls back to the Gotify token label for types without a token', () => {
    expect(providerTokenLabelKey('discord')).toBe('notificationProviders.gotifyToken')
    expect(providerTokenLabelKey('webhook')).toBe('notificationProviders.gotifyToken')
    expect(providerTokenLabelKey('email')).toBe('notificationProviders.gotifyToken')
    expect(providerTokenLabelKey('webpush')).toBe('notificationProviders.gotifyToken')
    expect(providerTokenLabelKey(undefined)).toBe('notificationProviders.gotifyToken')
  })

  it('returns the per-type token placeholder keys', () => {
    expect(providerTokenPlaceholderKey('gotify')).toBe('notificationProviders.gotifyTokenPlaceholder')
    expect(providerTokenPlaceholderKey('telegram')).toBe('notificationProviders.telegramBotTokenPlaceholder')
    expect(providerTokenPlaceholderKey('slack')).toBe('notificationProviders.slackWebhookUrlPlaceholder')
    expect(providerTokenPlaceholderKey('pushover')).toBe('notificationProviders.pushoverApiTokenPlaceholder')
    expect(providerTokenPlaceholderKey('ntfy')).toBe('notificationProviders.ntfyAccessTokenPlaceholder')
  })

  it('falls back to the Gotify token placeholder for types without a token', () => {
    expect(providerTokenPlaceholderKey('webpush')).toBe('notificationProviders.gotifyTokenPlaceholder')
    expect(providerTokenPlaceholderKey('unknown')).toBe('notificationProviders.gotifyTokenPlaceholder')
    expect(providerTokenPlaceholderKey(undefined)).toBe('notificationProviders.gotifyTokenPlaceholder')
  })

  it('returns the URL placeholder literals and translated key for each type', () => {
    expect(providerUrlPlaceholder(translate, 'discord')).toBe('https://discord.com/api/webhooks/...')
    expect(providerUrlPlaceholder(translate, 'gotify')).toBe('https://gotify.example.com/message')
    expect(providerUrlPlaceholder(translate, 'email')).toBe('user@example.com, admin@example.com')
    expect(providerUrlPlaceholder(translate, 'telegram')).toBe('987654321')
    expect(providerUrlPlaceholder(translate, 'slack')).toBe('#general')
    expect(providerUrlPlaceholder(translate, 'ntfy')).toBe('https://ntfy.sh/my-topic')
    expect(providerUrlPlaceholder(translate, 'pushover')).toBe('translated:notificationProviders.pushoverUserKeyPlaceholder')
  })

  it('falls back to the webhook URL placeholder for webhook, webpush, unknown and missing types', () => {
    expect(providerUrlPlaceholder(translate, 'webhook')).toBe('https://example.com/webhook')
    expect(providerUrlPlaceholder(translate, 'webpush')).toBe('https://example.com/webhook')
    expect(providerUrlPlaceholder(translate, 'unknown')).toBe('https://example.com/webhook')
    expect(providerUrlPlaceholder(translate, undefined)).toBe('https://example.com/webhook')
  })
})

describe('provider write sanitizer', () => {
  beforeEach(() => {
    vi.resetAllMocks()
    mockedClient.post.mockResolvedValue({ data: { id: 'p1' } })
  })

  it.each(['gotify', 'telegram', 'slack', 'pushover', 'ntfy'])('keeps the trimmed gotify_token as token for %s', async (type) => {
    await createProvider({ name: 'n', type, gotify_token: '  secret  ' })
    expect(mockedClient.post).toHaveBeenCalledWith('/notifications/providers', { name: 'n', type, token: 'secret' })
  })

  it.each(['discord', 'email', 'webhook', 'webpush'])('drops any token for %s', async (type) => {
    await createProvider({ name: 'n', type, gotify_token: 'secret', token: 'other' })
    expect(mockedClient.post).toHaveBeenCalledWith('/notifications/providers', { name: 'n', type })
  })

  it('removes an empty token for a token type', async () => {
    await createProvider({ name: 'n', type: 'gotify', gotify_token: '   ' })
    expect(mockedClient.post).toHaveBeenCalledWith('/notifications/providers', { name: 'n', type: 'gotify' })
  })

  it('sends the typed pinglet settings and token for pinglet, and never the display url', async () => {
    const pinglet = { namespace: 'acme', topic: 'alerts', base_url: '', priority: 'urgent' as const, level: '' as const }
    await createProvider({ name: 'n', type: 'pinglet', url: 'https://pinglet.dev/acme/alerts', gotify_token: ' pinglet_key ', pinglet })
    expect(mockedClient.post).toHaveBeenCalledWith('/notifications/providers', { name: 'n', type: 'pinglet', token: 'pinglet_key', pinglet })
  })

  it('drops the pinglet settings for every other type', async () => {
    const pinglet = { namespace: 'acme', topic: 'alerts', base_url: '', priority: '' as const, level: '' as const }
    await createProvider({ name: 'n', type: 'discord', url: 'https://discord.com/api/webhooks/x', pinglet })
    expect(mockedClient.post).toHaveBeenCalledWith('/notifications/providers', { name: 'n', type: 'discord', url: 'https://discord.com/api/webhooks/x' })
  })

  it('removes the pinglet url and token from a test request', async () => {
    const pinglet = { namespace: 'acme', topic: 'alerts', base_url: '', priority: '' as const, level: '' as const }
    await testProvider({ id: 'p1', name: 'n', type: 'pinglet', url: 'https://pinglet.dev/acme/alerts', token: 'pinglet_key', pinglet })
    expect(mockedClient.post).toHaveBeenCalledWith('/notifications/providers/test', { id: 'p1', name: 'n', type: 'pinglet', pinglet })
  })

  it('normalises the type case before applying the token rule', async () => {
    await createProvider({ name: 'n', type: 'Ntfy', gotify_token: 'tok' })
    expect(mockedClient.post).toHaveBeenCalledWith('/notifications/providers', { name: 'n', type: 'ntfy', token: 'tok' })
  })
})
