import { describe, expect, it } from 'vitest'

import * as linkConstants from '../links'
import {
  GITHUB_BUG_REPORT_URL,
  GITHUB_FEATURE_REQUEST_URL,
  GITHUB_REPO_URL,
  LEGACY_IMAGE_END_DATE,
} from '../links'

describe('links constants', () => {
  it('builds GitHub issue URLs under the StyxWorks repository', () => {
    expect(GITHUB_REPO_URL).toBe('https://github.com/StyxWorks/charon')
    expect(GITHUB_BUG_REPORT_URL).toBe(`${GITHUB_REPO_URL}/issues/new?template=bug_report.md`)
    expect(GITHUB_FEATURE_REQUEST_URL).toBe(
      `${GITHUB_REPO_URL}/issues/new?template=feature_request.md`
    )
  })

  it('ends the legacy image support on 2027-03-31', () => {
    expect(LEGACY_IMAGE_END_DATE).toBe('2027-03-31')
  })

  it('never contains the old owner name or an uppercase project name', () => {
    // The owner name is matched case-insensitively; the project name is matched case-sensitively so `styxworks/charon` passes.
    const forbidden = [/wikid82/i, /Charon/]
    const violations = Object.entries<unknown>(linkConstants)
      .filter(([, value]) => typeof value === 'string' && forbidden.some((pattern) => pattern.test(value)))
      .map(([name]) => name)
    expect(violations).toEqual([])
  })
})
