import { describe, expect, it } from 'vitest'

import { basicAuthInlineErrors, basicAuthSubmitProblem, type BasicAuthInput } from './basicAuthValidation'

const input = (overrides: Partial<BasicAuthInput> = {}): BasicAuthInput => ({
  enabled: false,
  username: '',
  password: '',
  passwordSet: false,
  ...overrides,
})

describe('basicAuthInlineErrors', () => {
  it('accepts a printable ASCII username', () => {
    expect(basicAuthInlineErrors(input({ username: 'alice-01_@.x' })).username).toBeNull()
  })

  it.each([
    ['a space inside the name', 'a b'],
    ['a colon', 'bob:x'],
    ['an opening brace', '{env.X}'],
    ['a closing brace', 'a}'],
    ['a non-ASCII letter', 'café'],
    ['65 characters', 'a'.repeat(65)],
  ])('rejects a username with %s', (_label, username) => {
    expect(basicAuthInlineErrors(input({ username })).username).toBe('basic_auth_username_invalid')
  })

  it('validates the trimmed username, so surrounding spaces alone do not trip the charset rule', () => {
    expect(basicAuthInlineErrors(input({ username: '  alice  ' })).username).toBeNull()
  })

  it('accepts a 64-character username', () => {
    expect(basicAuthInlineErrors(input({ username: 'a'.repeat(64) })).username).toBeNull()
  })

  it('flags a password typed while the username is empty or blank', () => {
    expect(basicAuthInlineErrors(input({ username: '  ', password: 'longenough' })).password).toBe(
      'basic_auth_username_required',
    )
  })

  it('flags a password shorter than eight characters', () => {
    expect(basicAuthInlineErrors(input({ username: 'a', password: 'seven77' })).password).toBe(
      'basic_auth_password_too_short',
    )
  })

  it('accepts exactly eight characters and exactly 72 bytes', () => {
    expect(basicAuthInlineErrors(input({ username: 'a', password: '12345678' })).password).toBeNull()
    expect(basicAuthInlineErrors(input({ username: 'a', password: 'a'.repeat(72) })).password).toBeNull()
  })

  it('counts characters by code point and bytes by UTF-8', () => {
    // Eight emoji are eight code points but 32 bytes: valid.
    expect(basicAuthInlineErrors(input({ username: 'a', password: '😀'.repeat(8) })).password).toBeNull()
    // 73 ASCII bytes is one over the limit.
    expect(basicAuthInlineErrors(input({ username: 'a', password: 'a'.repeat(73) })).password).toBe(
      'basic_auth_password_too_long',
    )
    // Accented characters: 37 of "é" are 74 bytes.
    expect(basicAuthInlineErrors(input({ username: 'a', password: 'é'.repeat(37) })).password).toBe(
      'basic_auth_password_too_long',
    )
  })

  it('reports nothing for an empty password, which means keep the stored one', () => {
    expect(basicAuthInlineErrors(input({ username: '', password: '' }))).toEqual({ username: null, password: null })
  })
})

describe('basicAuthSubmitProblem', () => {
  it('returns null when the gate is off and nothing is typed', () => {
    expect(basicAuthSubmitProblem(input())).toBeNull()
  })

  it('requires a username when the gate is on', () => {
    expect(basicAuthSubmitProblem(input({ enabled: true, passwordSet: true }))).toEqual({
      code: 'basic_auth_username_required',
      field: 'username',
    })
  })

  it('requires a password on enable when none is stored', () => {
    expect(basicAuthSubmitProblem(input({ enabled: true, username: 'alice' }))).toEqual({
      code: 'basic_auth_password_required',
      field: 'password',
    })
  })

  it('accepts an enabled host with a stored password and a blank password field', () => {
    expect(basicAuthSubmitProblem(input({ enabled: true, username: 'alice', passwordSet: true }))).toBeNull()
  })

  it('routes a password-without-username problem to the username field', () => {
    expect(basicAuthSubmitProblem(input({ password: 'longenough' }))).toEqual({
      code: 'basic_auth_username_required',
      field: 'username',
    })
  })

  it('routes a too-short password to the password field', () => {
    expect(basicAuthSubmitProblem(input({ username: 'alice', password: 'short' }))).toEqual({
      code: 'basic_auth_password_too_short',
      field: 'password',
    })
  })

  it('prefers a format problem over a missing requirement', () => {
    expect(basicAuthSubmitProblem(input({ enabled: true, username: 'bob:x' }))).toEqual({
      code: 'basic_auth_username_invalid',
      field: 'username',
    })
  })
})
