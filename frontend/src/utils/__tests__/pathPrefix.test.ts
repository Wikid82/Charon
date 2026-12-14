import { describe, expect, it } from 'vitest'

import { mockProxyHosts } from '../../test/mockData'
import {
  MAX_PATH_PREFIX_BYTES,
  RESET_RECOVERY_PATHS,
  findMainHost,
  hostRouteLabel,
  hostRoutesLabel,
  pathPrefixError,
} from '../pathPrefix'

import type { ProxyHost } from '../../api/proxyHosts'

/** A host fixture with the given overrides. The base comes from the shared mock list, so every required field is set. */
const makeHost = (overrides: Partial<ProxyHost> & Pick<ProxyHost, 'uuid' | 'domain_names'>): ProxyHost => ({
  ...mockProxyHosts[0],
  name: 'Host',
  ...overrides,
})

describe('pathPrefixError', () => {
  it.each([
    ['empty value', ''],
    ['whitespace only', '   '],
    ['a lone slash, which means no prefix', '/'],
    ['only slashes', '//'],
    ['a plain prefix', '/deploy'],
    ['a prefix with a trailing slash', '/deploy/'],
    ['surrounding whitespace', '  /deploy  '],
    ['mixed case', '/Deploy/Hook'],
    ['every allowed punctuation mark', "/a-b_c.d~e!$&'()+,;=:@"],
    ['the longest accepted length', `/${'a'.repeat(MAX_PATH_PREFIX_BYTES - 1)}`],
    ['a prefix above a recovery path', '/emergency'],
    ['a path that only shares the recovery text', '/emergency/security-resetx'],
  ])('accepts %s', (_label, value) => {
    expect(pathPrefixError(value)).toBeNull()
  })

  it.each([
    ['no leading slash', 'deploy', 'errorStart'],
    ['a scheme', 'https://example.com/deploy', 'errorStart'],
    ['a percent-encoded character', '/deploy%2Fwebhook', 'errorChars'],
    ['a query string', '/deploy?x=1', 'errorChars'],
    ['a fragment', '/deploy#top', 'errorChars'],
    ['a non-ASCII letter', '/café', 'errorChars'],
    ['a space inside the path', '/a b', 'errorChars'],
    ['an empty middle segment', '/a//b', 'errorSegments'],
    ['a dot segment', '/a/./b', 'errorSegments'],
    ['a dot-dot segment', '/a/../b', 'errorSegments'],
    ['one byte over the length limit', `/${'a'.repeat(MAX_PATH_PREFIX_BYTES)}`, 'errorLength'],
    ['the exact recovery path', '/emergency/security-reset', 'errorRecovery'],
    ['a path under the recovery path', '/emergency/security-reset/x', 'errorRecovery'],
    ['the recovery path in another case', '/API/V1/Emergency/Security-Reset', 'errorRecovery'],
    ['the API recovery path', '/api/v1/emergency/security-reset', 'errorRecovery'],
  ])('rejects %s', (_label, value, key) => {
    expect(pathPrefixError(value)).toBe(key)
  })

  it('counts the length limit in bytes, not characters', () => {
    // Each "é" is two bytes: 128 of them plus the slash is 257 bytes, over the limit, while only 129 characters.
    expect(pathPrefixError(`/${'é'.repeat(128)}`)).toBe('errorLength')
  })
})

/** The server source that defines the reset recovery paths, loaded as raw text at build time. */
const serverConfigSource = Object.values(
  import.meta.glob('../../../../backend/internal/caddy/config.go', { query: '?raw', import: 'default', eager: true }),
)[0] as string

describe('RESET_RECOVERY_PATHS', () => {
  it('matches the server list in backend/internal/caddy/config.go', () => {
    const serverBlock = /var resetRecoveryPaths = \[\]string\{([\s\S]*?)\}/.exec(serverConfigSource)?.[1] ?? ''
    const serverPaths = [...serverBlock.matchAll(/"([^"]+)"/g)].map(match => match[1])

    expect(serverPaths.length).toBeGreaterThan(0)
    expect([...RESET_RECOVERY_PATHS]).toEqual(serverPaths)
  })
})

describe('hostRouteLabel', () => {
  it('returns the domain alone when there is no prefix', () => {
    expect(hostRouteLabel('site.example.com')).toBe('site.example.com')
    expect(hostRouteLabel('site.example.com', '')).toBe('site.example.com')
  })

  it('appends the prefix to the domain', () => {
    expect(hostRouteLabel('site.example.com', '/deploy')).toBe('site.example.com/deploy')
  })
})

describe('hostRoutesLabel', () => {
  it('appends the path to every domain of a multi-domain host', () => {
    expect(hostRoutesLabel('a.example.com, b.example.com', '/deploy')).toBe('a.example.com/deploy, b.example.com/deploy')
  })

  it('lists the domains alone when there is no prefix', () => {
    expect(hostRoutesLabel('a.example.com,b.example.com')).toBe('a.example.com, b.example.com')
  })
})

describe('findMainHost', () => {
  const main = makeHost({ uuid: 'main', domain_names: 'site.example.com', updated_at: '2025-01-01T00:00:00Z' })
  const deploy = makeHost({
    uuid: 'deploy',
    domain_names: 'site.example.com',
    path_prefix: '/deploy',
    updated_at: '2025-06-01T00:00:00Z',
  })
  const other = makeHost({ uuid: 'other', domain_names: 'other.example.com', updated_at: '2025-06-01T00:00:00Z' })

  it('finds the host-only host that serves one of the domains', () => {
    expect(findMainHost([main, deploy, other], ['site.example.com'])).toBe(main)
  })

  it('matches domains regardless of case and surrounding spaces', () => {
    expect(findMainHost([main], ['  SITE.example.com '])).toBe(main)
  })

  it('ignores hosts that carry a path prefix', () => {
    expect(findMainHost([deploy], ['site.example.com'])).toBeNull()
  })

  it('excludes the host being edited', () => {
    expect(findMainHost([main], ['site.example.com'], 'main')).toBeNull()
  })

  it('returns null when no host shares a domain', () => {
    expect(findMainHost([main, other], ['unknown.example.com'])).toBeNull()
    expect(findMainHost([main], [])).toBeNull()
  })

  it('picks the most recently updated host when legacy data gives several matches', () => {
    const older = makeHost({ uuid: 'older', domain_names: 'site.example.com', updated_at: '2024-01-01T00:00:00Z' })
    const newer = makeHost({ uuid: 'newer', domain_names: 'site.example.com', updated_at: '2025-03-01T00:00:00Z' })
    expect(findMainHost([older, newer], ['site.example.com'])?.uuid).toBe('newer')
    expect(findMainHost([newer, older], ['site.example.com'])?.uuid).toBe('newer')
  })
})
