import { describe, it, expect } from 'vitest'

import { EXPECTED_LOCALE_COUNT, localeTrees, missingLocaleKeys, readLocaleKey } from './utils/localeKeys'

const NEW_KEYS = [
  'proxyHosts.pathPrefix.label',
  'proxyHosts.pathPrefix.placeholder',
  'proxyHosts.pathPrefix.help',
  'proxyHosts.pathPrefix.tlsOwner',
  'proxyHosts.pathPrefix.missingProtections',
  'proxyHosts.pathPrefix.protection.gateway',
  'proxyHosts.pathPrefix.protection.accessList',
  'proxyHosts.pathPrefix.protection.blockExploits',
  'proxyHosts.pathPrefix.protection.requestFilterBlocking',
  'proxyHosts.pathPrefix.protection.waf',
  'proxyHosts.pathPrefix.protection.securityHeaders',
  'proxyHosts.pathPrefix.errorStart',
  'proxyHosts.pathPrefix.errorChars',
  'proxyHosts.pathPrefix.errorSegments',
  'proxyHosts.pathPrefix.errorLength',
  'proxyHosts.pathPrefix.errorRecovery',
] as const

/** Placeholders each translation must keep so the interpolated value still appears. */
const REQUIRED_PLACEHOLDERS: ReadonlyArray<readonly [string, string]> = [
  ['proxyHosts.pathPrefix.tlsOwner', '{{name}}'],
  ['proxyHosts.pathPrefix.missingProtections', '{{list}}'],
]

describe('path prefix form text in every locale', () => {
  it(`bundles exactly ${EXPECTED_LOCALE_COUNT} locale files`, () => {
    expect(Object.keys(localeTrees)).toHaveLength(EXPECTED_LOCALE_COUNT)
  })

  it('has a non-empty value for each new key in every locale', () => {
    expect(missingLocaleKeys(NEW_KEYS)).toEqual([])
  })

  it.each(REQUIRED_PLACEHOLDERS)('keeps the placeholder of %s in every locale', (key, placeholder) => {
    const missing = Object.entries(localeTrees)
      .filter(([, tree]) => !String(readLocaleKey(tree, key)).includes(placeholder))
      .map(([path]) => path)
    expect(missing).toEqual([])
  })

  it('uses the English texts the form shows', () => {
    const en = localeTrees['../../locales/en/translation.json']
    expect(readLocaleKey(en, 'proxyHosts.pathPrefix.label')).toBe('Path (optional)')
    expect(readLocaleKey(en, 'proxyHosts.pathPrefix.placeholder')).toBe('/deploy')
    expect(readLocaleKey(en, 'proxyHosts.pathPrefix.tlsOwner')).toBe(
      'HTTPS for this domain is taken from the main host, {{name}}.',
    )
    expect(readLocaleKey(en, 'proxyHosts.pathPrefix.missingProtections')).toBe(
      'The main host uses {{list}}. This path does not, so requests to it skip those checks.',
    )
  })
})
