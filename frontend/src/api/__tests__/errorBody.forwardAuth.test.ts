import { AxiosError, type AxiosResponse } from 'axios'
import { describe, expect, it } from 'vitest'

import {
  forwardAuthHostErrorMessage,
  forwardAuthMismatchHostNames,
  forwardAuthSettingsErrorMessage,
} from '../errorBody'

import type { TFunction } from 'i18next'

// Echoes the key and its interpolated values so assertions name the message used.
const t = ((key: string, options?: { hosts?: string }) => `translated:${key}:${options?.hosts ?? ''}`) as unknown as TFunction

const axiosError = (data: unknown): AxiosError => {
  const response = { status: 409, statusText: 'Conflict', headers: {}, config: {}, data } as AxiosResponse
  return new AxiosError('Request failed', 'ERR_BAD_REQUEST', undefined, undefined, response)
}

describe('forwardAuthSettingsErrorMessage', () => {
  it.each([
    ['invalid_cookie_domain', 'translated:security.forwardAuth.errors.invalidCookieDomain:'],
    ['forward_auth_hosts_enabled', 'translated:security.forwardAuth.errors.hostsEnabled:'],
  ])('maps %s to its translated text', (code, expected) => {
    expect(forwardAuthSettingsErrorMessage(axiosError({ error_code: code }), t)).toBe(expected)
  })

  it('names the blocking hosts for a domain mismatch', () => {
    const err = axiosError({
      error_code: 'forward_auth_domain_mismatch',
      hosts: [{ uuid: 'a', name: 'app' }, { uuid: 'b', name: 'wiki' }],
    })
    expect(forwardAuthSettingsErrorMessage(err, t)).toBe(
      'translated:security.forwardAuth.errors.domainMismatch:app, wiki',
    )
  })

  it('returns null for an unrelated error', () => {
    expect(forwardAuthSettingsErrorMessage(axiosError({ error_code: 'other' }), t)).toBeNull()
    expect(forwardAuthSettingsErrorMessage(new Error('network'), t)).toBeNull()
  })
})

describe('forwardAuthHostErrorMessage', () => {
  it.each([
    ['forward_auth_not_ready', 'translated:proxyHosts.forwardAuth.errors.notReady:'],
    ['forward_auth_ip_domain', 'translated:proxyHosts.forwardAuth.errors.ipDomain:'],
    ['forward_auth_domain_outside_cookie_domain', 'translated:proxyHosts.forwardAuth.errors.outsideCookieDomain:'],
    ['forward_auth_self_upstream', 'translated:proxyHosts.forwardAuth.errors.selfUpstream:'],
  ])('maps %s to its translated text', (code, expected) => {
    expect(forwardAuthHostErrorMessage(axiosError({ error_code: code }), t)).toBe(expected)
  })

  it('returns null for an unrelated refusal', () => {
    expect(forwardAuthHostErrorMessage(axiosError({ error_code: 'forward_target_refused' }), t)).toBeNull()
  })
});

describe('forwardAuthMismatchHostNames', () => {
  it('ignores entries without a usable name', () => {
    const err = axiosError({ hosts: [{ name: 'app' }, { name: 42 }, {}] })
    expect(forwardAuthMismatchHostNames(err)).toEqual(['app'])
  })

  it('returns an empty list when the refusal carries no hosts', () => {
    expect(forwardAuthMismatchHostNames(axiosError({ error_code: 'forward_auth_domain_mismatch' }))).toEqual([])
    expect(forwardAuthMismatchHostNames(undefined)).toEqual([])
  })
})
