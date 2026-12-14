import { describe, expect, it } from 'vitest'

import { postLoginPath } from './postLoginPath'

describe('postLoginPath', () => {
  it('honours an internal from path, including search and hash', () => {
    expect(postLoginPath({ pathname: '/certificates' }, 'admin')).toBe('/certificates')
    expect(postLoginPath({ pathname: '/proxy-hosts', search: '?q=a', hash: '#top' }, 'user')).toBe('/proxy-hosts?q=a#top')
  })

  it('honours an internal from path for a passthrough user', () => {
    expect(postLoginPath({ pathname: '/settings' }, 'passthrough')).toBe('/settings')
  })

  it.each([
    ['protocol-relative //host', { pathname: '//evil.example.org' }],
    ['backslash-prefixed /\\host', { pathname: '/\\evil.example.org' }],
    ['backslash in the query', { pathname: '/ok', search: '?x=\\y' }],
    ['carriage return', { pathname: '/ok\r' }],
    ['line feed in the hash', { pathname: '/ok', hash: '#a\nb' }],
    ['NUL character', { pathname: '/ok\u0000' }],
    ['DEL character', { pathname: '/ok\u007F' }],
    ['absolute URL', { pathname: 'https://evil.example.org/' }],
    ['relative path', { pathname: 'proxy-hosts' }],
    ['sign-in page', { pathname: '/login', search: '?x' }],
    ['setup page', { pathname: '/setup' }],
    ['accept-invite page', { pathname: '/accept-invite' }],
  ])('rejects %s and falls back to the role home', (_label, from) => {
    expect(postLoginPath(from, 'admin')).toBe('/')
    expect(postLoginPath(from, 'passthrough')).toBe('/passthrough')
  })

  it.each([
    ['undefined', undefined],
    ['null', null],
    ['a string', '/certificates'],
    ['an object without pathname', { search: '?x' }],
    ['a non-string pathname', { pathname: 42 }],
  ])('ignores %s as from', (_label, from) => {
    expect(postLoginPath(from, 'user')).toBe('/')
  })

  it('sends admins and users to the dashboard and passthrough users to their page', () => {
    expect(postLoginPath(undefined, 'admin')).toBe('/')
    expect(postLoginPath(undefined, 'user')).toBe('/')
    expect(postLoginPath(undefined, 'passthrough')).toBe('/passthrough')
  })

  it('falls back to the dashboard when the role is unknown', () => {
    expect(postLoginPath(undefined, undefined)).toBe('/')
  })
})
