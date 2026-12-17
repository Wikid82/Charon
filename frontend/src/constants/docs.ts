/** Base URL of the published Charon documentation site (no trailing slash). */
export const DOCS_SITE_URL = 'https://styxworks.github.io/charon'

/** Root of the published site. */
export const DOCS_HOME_URL = `${DOCS_SITE_URL}/`

/** Security guide, including the access list best practices section. */
export const SECURITY_DOCS_URL = `${DOCS_SITE_URL}/security/`

/** Anchor in the security guide that explains access list best practices. */
export const ACL_BEST_PRACTICES_DOCS_URL = `${SECURITY_DOCS_URL}#acl-best-practices-by-service-type`

/** How to make Charon see real visitor addresses behind a reverse proxy. */
export const TRUSTED_PROXIES_DOCS_URL = `${DOCS_SITE_URL}/configuration/trusted-proxies/`

/** How sign-in throttling ("login protection") works. */
export const LOGIN_PROTECTION_DOCS_URL = `${DOCS_SITE_URL}/features/login-protection/`

/** How to provide the GeoIP country database when it is missing. */
export const GEOIP_TROUBLESHOOTING_DOCS_URL = `${DOCS_SITE_URL}/troubleshooting/geoip-database/`
