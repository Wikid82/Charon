import { describe, expect, it } from 'vitest'

import * as docsConstants from '../docs'
import {
  ACL_BEST_PRACTICES_DOCS_URL,
  DOCS_HOME_URL,
  DOCS_SITE_URL,
  GEOIP_TROUBLESHOOTING_DOCS_URL,
  LOGIN_PROTECTION_DOCS_URL,
  SECURITY_DOCS_URL,
  TRUSTED_PROXIES_DOCS_URL,
} from '../docs'

describe('docs constants', () => {
  it('points the docs site at the StyxWorks Pages site without a /docs segment', () => {
    expect(DOCS_SITE_URL).toBe('https://styxworks.github.io/charon')
  })

  it('builds page URLs under the docs site with trailing slashes', () => {
    expect(DOCS_HOME_URL).toBe(`${DOCS_SITE_URL}/`)
    expect(SECURITY_DOCS_URL).toBe(`${DOCS_SITE_URL}/security/`)
    expect(ACL_BEST_PRACTICES_DOCS_URL).toBe(`${DOCS_SITE_URL}/security/#acl-best-practices-by-service-type`)
    expect(TRUSTED_PROXIES_DOCS_URL).toBe(`${DOCS_SITE_URL}/configuration/trusted-proxies/`)
    expect(LOGIN_PROTECTION_DOCS_URL).toBe(`${DOCS_SITE_URL}/features/login-protection/`)
  })

  it('points the GeoIP alert at the database troubleshooting page', () => {
    expect(GEOIP_TROUBLESHOOTING_DOCS_URL).toBe(`${DOCS_SITE_URL}/troubleshooting/geoip-database/`)
  })

  it('never contains a legacy /docs/ segment, the old owner name, or an uppercase project name', () => {
    // The owner name is matched case-insensitively; the project name is matched case-sensitively so `styxworks/charon` passes.
    const forbidden = [/\/docs\//, /wikid82/i, /Charon/]
    const violations = Object.entries<unknown>(docsConstants)
      .filter(([, value]) => typeof value === 'string' && forbidden.some((pattern) => pattern.test(value)))
      .map(([name]) => name)
    expect(violations).toEqual([])
  })
})
