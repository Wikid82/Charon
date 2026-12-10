import { describe, it, expect } from 'vitest'

import { EXPECTED_LOCALE_COUNT, localeTrees, missingLocaleKeys, readLocaleKey } from './utils/localeKeys'

const NEW_KEYS = [
  'proxyHosts.duplicate.action',
  'proxyHosts.duplicate.ariaLabel',
  'proxyHosts.duplicate.copyName',
  'proxyHosts.duplicate.created',
  'proxyHosts.duplicate.failed',
  'proxyHosts.duplicate.notice',
  'proxyHosts.duplicate.certificateNotice',
] as const

/** Placeholders each translation must keep so the interpolated value still appears. */
const REQUIRED_PLACEHOLDERS: ReadonlyArray<readonly [string, string]> = [
  ['proxyHosts.duplicate.ariaLabel', '{{name}}'],
  ['proxyHosts.duplicate.copyName', '{{name}}'],
  ['proxyHosts.duplicate.notice', '{{name}}'],
]

describe('duplicate proxy host text in every locale', () => {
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

  it('uses the English texts the editor and list show', () => {
    const en = localeTrees['../../locales/en/translation.json']
    expect(readLocaleKey(en, 'proxyHosts.duplicate.action')).toBe('Duplicate')
    expect(readLocaleKey(en, 'proxyHosts.duplicate.copyName')).toBe('{{name}} (copy)')
    expect(readLocaleKey(en, 'proxyHosts.duplicate.certificateNotice')).toBe(
      'This copy uses the same custom certificate. Check that the certificate covers the domain names you enter.',
    )
  })
})
