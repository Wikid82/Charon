import type { User } from '../context/AuthContextValue'

/** The `from` value RequireAuth stores in `location.state` (a react-router Location, or any Location-like object). */
export interface LocationLike {
  pathname: string
  search?: string
  hash?: string
}

/** Control characters U+0000-U+001F and U+007F, which must never appear in a redirect target. */
// eslint-disable-next-line no-control-regex
const CONTROL_CHARACTERS = /[\u0000-\u001F\u007F]/

/** Pages a signed-in user should never be sent back to after sign-in. */
const SIGN_IN_PATHS = new Set(['/login', '/setup', '/accept-invite'])

const isLocationLike = (value: unknown): value is LocationLike =>
  typeof value === 'object' &&
  value !== null &&
  typeof (value as { pathname?: unknown }).pathname === 'string'

/**
 * Returns the in-app path to open after sign-in, or null when `from` is not a safe internal destination.
 * `\` and control characters are refused as defense in depth: some browsers read `/\host` as protocol-relative.
 */
const safeInternalPath = (from: unknown): string | null => {
  if (!isLocationLike(from)) return null
  const { pathname, search = '', hash = '' } = from
  if (!pathname.startsWith('/') || pathname.startsWith('//')) return null
  if (SIGN_IN_PATHS.has(pathname)) return null
  const path = `${pathname}${search}${hash}`
  return path.includes('\\') || CONTROL_CHARACTERS.test(path) ? null : path
}

/**
 * Chooses where a signed-in user lands: the internal page they first asked for, otherwise their role's home.
 * Passthrough users get their launcher page; every other role gets the dashboard.
 */
export const postLoginPath = (from: unknown, role: User['role'] | undefined): string => {
  return safeInternalPath(from) ?? (role === 'passthrough' ? '/passthrough' : '/')
}
