import { describe, it, expect } from 'vitest'

import { EXPECTED_LOCALE_COUNT, localeTrees, missingLocaleKeys } from './utils/localeKeys'

const NEW_KEYS = [
  'proxyHosts.icon.cropTitle',
  'proxyHosts.icon.cropInstructions',
  'proxyHosts.icon.cropAreaLabel',
  'proxyHosts.icon.cropZoom',
  'proxyHosts.icon.cropLoading',
  'proxyHosts.icon.cropRetry',
  'proxyHosts.icon.cropFailed',
  'proxyHosts.icon.uploadDecodeFailed',
  'proxyHosts.icon.uploadDimensionsTooLarge',
  'proxyHosts.icon.linkErrors.invalid',
  'proxyHosts.icon.linkErrors.downloadFailed',
  'proxyHosts.icon.linkErrors.tooLarge',
  'proxyHosts.icon.linkErrors.typeUnsupported',
  'proxyHosts.icon.linkErrors.imageInvalid',
  'proxyHosts.icon.linkErrors.dimensionsTooLarge',
  'proxyHosts.icon.linkErrors.generic',
] as const

describe('icon crop step texts in every locale', () => {
  it(`bundles exactly ${EXPECTED_LOCALE_COUNT} locale files`, () => {
    expect(Object.keys(localeTrees)).toHaveLength(EXPECTED_LOCALE_COUNT)
  })

  it('has a non-blank value for each crop step key in every locale', () => {
    expect(missingLocaleKeys(NEW_KEYS)).toEqual([])
  })
})
