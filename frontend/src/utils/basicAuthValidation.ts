import type { BASIC_AUTH_HOST_CODE_KEYS } from '../api/errorBody'

/**
 * Client-side checks for the per-host password prompt, mirroring the server rules (spec 3.3.3). The server stays
 * authoritative; these checks only give immediate feedback and decide where focus goes on a refused save.
 */

export const BASIC_AUTH_USERNAME_MAX_LENGTH = 64
export const BASIC_AUTH_PASSWORD_MIN_RUNES = 8
export const BASIC_AUTH_PASSWORD_MAX_BYTES = 72

/** Error codes the password prompt can report, matching the keys of BASIC_AUTH_HOST_CODE_KEYS. */
export type BasicAuthErrorCode = keyof typeof BASIC_AUTH_HOST_CODE_KEYS

export type BasicAuthField = 'username' | 'password'

export interface BasicAuthProblem {
  code: BasicAuthErrorCode
  field: BasicAuthField
}

export interface BasicAuthInput {
  enabled: boolean
  username: string
  /** Typed password only; empty means "keep the stored password". */
  password: string
  /** True when the loaded host already has a stored password hash. */
  passwordSet: boolean
}

/** Printable ASCII except colon (forbidden in Basic credentials) and the braces Caddy reads as placeholders. */
const USERNAME_PATTERN = /^[\x21-\x7E]+$/
const USERNAME_FORBIDDEN = /[:{}]/

function isValidUsername(trimmed: string): boolean {
  return USERNAME_PATTERN.test(trimmed) && !USERNAME_FORBIDDEN.test(trimmed) && trimmed.length <= BASIC_AUTH_USERNAME_MAX_LENGTH
}

/** Field-level problems that show inline as the user types or leaves a field. */
export interface BasicAuthInlineErrors {
  username: BasicAuthErrorCode | null
  password: BasicAuthErrorCode | null
}

export function basicAuthInlineErrors({ username, password }: Pick<BasicAuthInput, 'username' | 'password'>): BasicAuthInlineErrors {
  const trimmedUsername = username.trim()
  const usernameError: BasicAuthErrorCode | null =
    trimmedUsername !== '' && !isValidUsername(trimmedUsername) ? 'basic_auth_username_invalid' : null

  let passwordError: BasicAuthErrorCode | null = null
  if (password !== '') {
    if (trimmedUsername === '') {
      passwordError = 'basic_auth_username_required'
    } else if ([...password].length < BASIC_AUTH_PASSWORD_MIN_RUNES) {
      passwordError = 'basic_auth_password_too_short'
    } else if (new TextEncoder().encode(password).length > BASIC_AUTH_PASSWORD_MAX_BYTES) {
      passwordError = 'basic_auth_password_too_long'
    }
  }
  return { username: usernameError, password: passwordError }
}

/**
 * The first problem that would make the server refuse the save, or null when the gate fields look valid.
 * Checks run in the server's order: field format first, then the requirements of an enabled gate.
 */
export function basicAuthSubmitProblem(input: BasicAuthInput): BasicAuthProblem | null {
  const inline = basicAuthInlineErrors(input)
  if (inline.username) return { code: inline.username, field: 'username' }
  if (inline.password) {
    const field: BasicAuthField = inline.password === 'basic_auth_username_required' ? 'username' : 'password'
    return { code: inline.password, field }
  }
  if (input.enabled && input.username.trim() === '') return { code: 'basic_auth_username_required', field: 'username' }
  if (input.enabled && !input.passwordSet && input.password === '') {
    return { code: 'basic_auth_password_required', field: 'password' }
  }
  return null
}
