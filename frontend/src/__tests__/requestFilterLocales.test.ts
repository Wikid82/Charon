import { describe, it, expect } from 'vitest'

import { EXPECTED_LOCALE_COUNT, localeTrees, missingLocaleKeys, readLocaleKey } from './utils/localeKeys'

const NEW_KEYS = [
  'proxyHosts.blockExploitsHelp',
  'proxyHosts.requestFilterOff',
  'proxyHosts.requestFilterMonitor',
  'proxyHosts.requestFilterBlock',
  'logs.sourceRequestFilter',
  'logs.filterWouldBlock',
  'security.liveLogFilterNote',
  'proxyHosts.pathPrefix.protection.requestFilterBlocking',
] as const

/** Words the shipped request filter text must not use in any language. */
const RESTRICTED_WORDS = ['exploit', 'injection', 'bypass', 'vulnerab'] as const

describe('request filter text in every locale', () => {
  it(`bundles exactly ${EXPECTED_LOCALE_COUNT} locale files`, () => {
    expect(Object.keys(localeTrees)).toHaveLength(EXPECTED_LOCALE_COUNT)
  })

  it('has a non-empty value for each new key in every locale', () => {
    expect(missingLocaleKeys(NEW_KEYS)).toEqual([])
  })

  it.each(NEW_KEYS)('keeps %s free of restricted words in every locale', (key) => {
    const offenders = Object.entries(localeTrees)
      .filter(([, tree]) => {
        const value = String(readLocaleKey(tree, key)).toLowerCase()
        return RESTRICTED_WORDS.some((word) => value.includes(word))
      })
      .map(([path]) => path)
    expect(offenders).toEqual([])
  })

  it('uses the English texts the form, the log viewer and the Security page show', () => {
    const en = localeTrees['../../locales/en/translation.json']
    expect(readLocaleKey(en, 'proxyHosts.requestFilterOff')).toBe('Off')
    expect(readLocaleKey(en, 'proxyHosts.requestFilterMonitor')).toBe('Monitor (log only)')
    expect(readLocaleKey(en, 'proxyHosts.requestFilterBlock')).toBe('Block')
    expect(readLocaleKey(en, 'logs.sourceRequestFilter')).toBe('Request filter')
    expect(readLocaleKey(en, 'logs.filterWouldBlock')).toBe('Would block')
  })
})
