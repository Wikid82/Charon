import { AxiosError, type AxiosResponse } from 'axios'
import { describe, expect, it } from 'vitest'

import { basicAuthHostErrorMessage } from '../errorBody'

import type { TFunction } from 'i18next'

// Echoes the key so assertions name the message used.
const t = ((key: string) => `translated:${key}`) as unknown as TFunction

const axiosError = (data: unknown): AxiosError => {
  const response = { status: 400, statusText: 'Bad Request', headers: {}, config: {}, data } as AxiosResponse
  return new AxiosError('Request failed', 'ERR_BAD_REQUEST', undefined, undefined, response)
}

describe('basicAuthHostErrorMessage', () => {
  it.each([
    ['basic_auth_username_required', 'proxyHosts.basicAuth.errors.usernameRequired'],
    ['basic_auth_username_invalid', 'proxyHosts.basicAuth.errors.usernameInvalid'],
    ['basic_auth_password_required', 'proxyHosts.basicAuth.errors.passwordRequired'],
    ['basic_auth_password_too_short', 'proxyHosts.basicAuth.errors.passwordTooShort'],
    ['basic_auth_password_too_long', 'proxyHosts.basicAuth.errors.passwordTooLong'],
    ['basic_auth_forward_auth_conflict', 'proxyHosts.basicAuth.errors.forwardAuthConflict'],
    ['basic_auth_self_upstream', 'proxyHosts.basicAuth.errors.selfUpstream'],
  ])('maps %s to its translated text', (code, key) => {
    expect(basicAuthHostErrorMessage(axiosError({ error_code: code }), t)).toBe(`translated:${key}`)
  })

  it('returns null for a refusal from another feature', () => {
    expect(basicAuthHostErrorMessage(axiosError({ error_code: 'forward_auth_not_ready' }), t)).toBeNull()
  })

  it('returns null for a plain error without a code', () => {
    expect(basicAuthHostErrorMessage(new Error('network'), t)).toBeNull()
    expect(basicAuthHostErrorMessage(axiosError({ error: 'no code here' }), t)).toBeNull()
  })
});
