import { describe, it, expect } from 'vitest'

import { EXPECTED_LOCALE_COUNT, localeTrees, missingLocaleKeys } from './utils/localeKeys'

const PINGLET_KEYS = [
  'notificationProviders.pinglet',
  'notificationProviders.pingletNamespace',
  'notificationProviders.pingletNamespaceHelp',
  'notificationProviders.pingletNamespaceInvalid',
  'notificationProviders.pingletTopic',
  'notificationProviders.pingletTopicHelp',
  'notificationProviders.pingletTopicInvalid',
  'notificationProviders.pingletApiKey',
  'notificationProviders.pingletApiKeyPlaceholder',
  'notificationProviders.pingletApiKeyFormatHint',
  'notificationProviders.pingletApiKeyReenterHint',
  'notificationProviders.pingletApiKeyReenterError',
  'notificationProviders.pingletApiKeyInvalid',
  'notificationProviders.pingletAdvanced',
  'notificationProviders.pingletPriority',
  'notificationProviders.pingletLevel',
  'notificationProviders.pingletDefaultOption',
  'notificationProviders.pingletPrioritySilent',
  'notificationProviders.pingletPriorityNormal',
  'notificationProviders.pingletPriorityUrgent',
  'notificationProviders.pingletLevelInfo',
  'notificationProviders.pingletLevelSuccess',
  'notificationProviders.pingletLevelWarning',
  'notificationProviders.pingletLevelError',
  'notificationProviders.pingletBaseUrl',
  'notificationProviders.pingletBaseUrlHelp',
  'notificationProviders.pingletBaseUrlInvalid',
  'notificationProviders.pingletTemplateHelp',
  'notificationProviders.pingletDetailedProWarning',
] as const

describe('Pinglet provider strings in every locale', () => {
  it(`bundles exactly ${EXPECTED_LOCALE_COUNT} locale files`, () => {
    expect(Object.keys(localeTrees)).toHaveLength(EXPECTED_LOCALE_COUNT)
  })

  it('has a non-blank value for each Pinglet key in every locale', () => {
    expect(missingLocaleKeys(PINGLET_KEYS)).toEqual([])
  })
})
