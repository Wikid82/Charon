import { describe, it, expect } from 'vitest'

import { EXPECTED_LOCALE_COUNT, localeTrees, missingLocaleKeys, readLocaleKey } from './utils/localeKeys'

const IMPORT_REVIEW_KEYS = [
  'importReview.enabled',
  'importReview.disabled',
  'importReview.passwordPrompt',
  'importReview.accessList',
  'importReview.charonSignIn',
  'importReview.sharedWith',
  'importReview.replaceNoChanges',
  'importReview.replaceWithChanges',
  'importReview.changeBasicAuthAdded',
  'importReview.changeBasicAuthReplaced',
  'importReview.changeBasicAuthNotAppliedSignIn',
  'importReview.changeHostSwitchedOff',
  'importReview.warningsLabel',
] as const

/** Placeholders each translation must keep so the interpolated value still appears. */
const REQUIRED_PLACEHOLDERS: ReadonlyArray<readonly [string, string]> = [
  ['importReview.sharedWith', '{{domains}}'],
  ['importReview.warningsLabel', '{{domain}}'],
]

describe('import review text in every locale', () => {
  it(`bundles exactly ${EXPECTED_LOCALE_COUNT} locale files`, () => {
    expect(Object.keys(localeTrees)).toHaveLength(EXPECTED_LOCALE_COUNT)
  })

  it('has a non-empty value for each import review key in every locale', () => {
    expect(missingLocaleKeys(IMPORT_REVIEW_KEYS)).toEqual([])
  })

  it.each(REQUIRED_PLACEHOLDERS)('keeps the placeholder of %s in every locale', (key, placeholder) => {
    const missing = Object.entries(localeTrees)
      .filter(([, tree]) => !String(readLocaleKey(tree, key)).includes(placeholder))
      .map(([path]) => path)
    expect(missing).toEqual([])
  })

  it('uses the English texts the review and its warnings list show', () => {
    const en = localeTrees['../../locales/en/translation.json']
    expect(readLocaleKey(en, 'importReview.sharedWith')).toBe(
      'These imported sites match the same existing host: {{domains}}. Each one set to replace it changes it in turn, and the last one wins.',
    )
    expect(readLocaleKey(en, 'importReview.warningsLabel')).toBe('Import warnings for {{domain}}')
  })
})
