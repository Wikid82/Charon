import { describe, it, expect } from 'vitest'

import { missingLocaleKeys, usedTranslationKeys } from '../../__tests__/utils/localeKeys'

const pageSource = Object.values(
  import.meta.glob('../RateLimiting.tsx', { query: '?raw', import: 'default', eager: true }) as Record<string, string>,
)[0]

/**
 * Keys added before every locale has a translation. Translators fill the other locales through Crowdin, and i18next
 * shows English until then, so these need a real translation in the locales listed below and nothing more.
 */
const PARTIALLY_TRANSLATED_KEYS = [
  'rateLimiting.proxyLimitTitle',
  'rateLimiting.requestsPerWindow',
  'rateLimiting.requestsPerWindowHelper',
  'rateLimiting.currentConfigWindow',
]
const TRANSLATED_LOCALES = ['en', 'de', 'es', 'fr', 'zh']

describe('RateLimiting page i18n keys', () => {
  const keys = usedTranslationKeys(pageSource)

  it('finds the static keys used by the page', () => {
    expect(keys).toEqual(expect.arrayContaining(['rateLimiting.saveConfiguration', 'rateLimiting.settingUpdated', 'common.failedToUpdate']))
  })

  it('every key the page uses is a non-blank string in all 28 locales', () => {
    const fullyTranslatedKeys = keys.filter((key) => !PARTIALLY_TRANSLATED_KEYS.includes(key))
    expect(missingLocaleKeys(fullyTranslatedKeys)).toEqual([])
  })

  it('every partially translated key the page uses is a non-blank string in the translated locales', () => {
    const partialKeysUsed = PARTIALLY_TRANSLATED_KEYS.filter((key) => keys.includes(key))
    expect(partialKeysUsed).toEqual(PARTIALLY_TRANSLATED_KEYS)

    const gaps = missingLocaleKeys(partialKeysUsed).filter((gap) =>
      TRANSLATED_LOCALES.some((locale) => gap.includes(`/locales/${locale}/`)),
    )
    expect(gaps).toEqual([])
  })
})
