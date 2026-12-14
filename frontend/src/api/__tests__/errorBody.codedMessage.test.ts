import { AxiosError, type AxiosResponse } from 'axios'
import { describe, expect, it } from 'vitest'

import { basicAuthHostErrorMessage, codedErrorMessage } from '../errorBody'

import type { TFunction } from 'i18next'

// Echoes the key so assertions name the message used.
const t = ((key: string) => `translated:${key}`) as unknown as TFunction

const axiosError = (data: unknown): AxiosError => {
  const response = { status: 400, statusText: 'Bad Request', headers: {}, config: {}, data } as AxiosResponse
  return new AxiosError('Request failed', 'ERR_BAD_REQUEST', undefined, undefined, response)
}

const KEYS = {
  first_code: 'test.first',
  second_code: 'test.second',
} as const

describe('codedErrorMessage', () => {
  it('translates a code that is a key of the map', () => {
    expect(codedErrorMessage(axiosError({ error_code: 'second_code' }), t, KEYS)).toBe('translated:test.second')
  })

  it('returns null for a code outside the map', () => {
    expect(codedErrorMessage(axiosError({ error_code: 'unknown_code' }), t, KEYS)).toBeNull()
  })

  it('returns null when the error has no error_code', () => {
    expect(codedErrorMessage(axiosError({ error: 'plain message' }), t, KEYS)).toBeNull()
  })

  it('returns null for a value that is not an axios error', () => {
    expect(codedErrorMessage(new Error('boom'), t, KEYS)).toBeNull()
    expect(codedErrorMessage(undefined, t, KEYS)).toBeNull()
  })

  it('does not treat inherited object properties as codes', () => {
    expect(codedErrorMessage(axiosError({ error_code: 'toString' }), t, KEYS)).toBeNull()
  })
})

describe('basicAuthHostErrorMessage', () => {
  it.each([
    ['basic_auth_username_required', 'translated:proxyHosts.basicAuth.errors.usernameRequired'],
    ['basic_auth_username_invalid', 'translated:proxyHosts.basicAuth.errors.usernameInvalid'],
    ['basic_auth_password_required', 'translated:proxyHosts.basicAuth.errors.passwordRequired'],
    ['basic_auth_password_too_short', 'translated:proxyHosts.basicAuth.errors.passwordTooShort'],
    ['basic_auth_password_too_long', 'translated:proxyHosts.basicAuth.errors.passwordTooLong'],
    ['basic_auth_forward_auth_conflict', 'translated:proxyHosts.basicAuth.errors.forwardAuthConflict'],
    ['basic_auth_self_upstream', 'translated:proxyHosts.basicAuth.errors.selfUpstream'],
  ])('maps %s to its translated text', (code, expected) => {
    expect(basicAuthHostErrorMessage(axiosError({ error_code: code }), t)).toBe(expected)
  })

  it('returns null for an unrelated refusal', () => {
    expect(basicAuthHostErrorMessage(axiosError({ error_code: 'forward_auth_self_upstream' }), t)).toBeNull()
  })
})
