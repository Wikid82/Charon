import type { ProxyHost } from '../api/proxyHosts'

/** Longest accepted path prefix, in bytes. Mirrors the server's MaxPathPrefixLen. */
export const MAX_PATH_PREFIX_BYTES = 256

/**
 * Paths reserved for the emergency reset endpoint. Mirrors caddy.ResetRecoveryPaths() on the server; a unit test
 * reads the Go source and fails when the two lists differ.
 */
export const RESET_RECOVERY_PATHS: readonly string[] = [
  '/api/v1/emergency/security-reset',
  '/emergency/security-reset',
]

/** Translation keys under `proxyHosts.pathPrefix` for each rule a path prefix can break. */
export type PathPrefixErrorKey = 'errorLength' | 'errorStart' | 'errorChars' | 'errorSegments' | 'errorRecovery'

const ALLOWED_PATH_CHARACTER = /^[A-Za-z0-9\-._~!$&'()+,;=:@/]$/

function normalizeDomain(domain: string): string {
  return domain.trim().toLowerCase()
}

/**
 * Checks a Path field value against the same rules the server applies (see services.NormalizePathPrefix).
 * Returns the translation key of the first broken rule, or null when the value is valid. An empty value, or a
 * value that is only slashes, means no prefix and is valid.
 */
export function pathPrefixError(value: string): PathPrefixErrorKey | null {
  const trimmed = value.trim()
  if (trimmed === '') return null
  if (new TextEncoder().encode(trimmed).length > MAX_PATH_PREFIX_BYTES) return 'errorLength'
  if (!trimmed.startsWith('/')) return 'errorStart'
  if (![...trimmed].every(character => ALLOWED_PATH_CHARACTER.test(character))) return 'errorChars'

  const stripped = trimmed.replace(/\/+$/, '')
  if (stripped === '') return null
  if (stripped.slice(1).split('/').some(segment => segment === '' || segment === '.' || segment === '..')) {
    return 'errorSegments'
  }

  const key = stripped.toLowerCase()
  for (const recovery of RESET_RECOVERY_PATHS) {
    const recoveryKey = recovery.toLowerCase()
    if (key === recoveryKey || key.startsWith(`${recoveryKey}/`)) return 'errorRecovery'
  }
  return null
}

/** The label for a domain served at an optional path, for example `site.example.com/deploy`. */
export function hostRouteLabel(domain: string, pathPrefix?: string): string {
  return pathPrefix ? `${domain}${pathPrefix}` : domain
}

/**
 * The label for a host that lists several comma-separated domains, each served at the same optional path. Each
 * domain gets the path, so `a.com, b.com/deploy` never reads as a path on one domain only.
 */
export function hostRoutesLabel(domainNames: string, pathPrefix?: string): string {
  return domainNames
    .split(',')
    .map(domain => domain.trim())
    .filter(domain => domain !== '')
    .map(domain => hostRouteLabel(domain, pathPrefix))
    .join(', ')
}

/**
 * Finds the host-only host (no path prefix) that serves one of the given domains, so a path host can reuse its
 * HTTPS settings. When legacy data gives several matches, the most recently updated one wins. Returns null when
 * no host matches.
 */
export function findMainHost(
  hosts: readonly ProxyHost[],
  domainNames: readonly string[],
  excludeUuid?: string,
): ProxyHost | null {
  const wanted = new Set(domainNames.map(normalizeDomain).filter(domain => domain !== ''))
  let newest: ProxyHost | null = null
  for (const host of hosts) {
    if (host.uuid === excludeUuid || host.path_prefix) continue
    const sharesDomain = host.domain_names.split(',').some(domain => wanted.has(normalizeDomain(domain)))
    if (!sharesDomain) continue
    if (newest === null || Date.parse(host.updated_at) > Date.parse(newest.updated_at)) {
      newest = host
    }
  }
  return newest
}

/** True when a Path field value names a prefix. A blank value, or one that is only slashes, names none. */
export function hasPathPrefix(value: string): boolean {
  return value.trim().replace(/\/+$/, '') !== ''
}
