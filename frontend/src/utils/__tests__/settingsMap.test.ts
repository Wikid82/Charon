import { describe, it, expect } from 'vitest'

import { settingString } from '../settingsMap'

import type { SettingsMap } from '../../api/settings'

describe('settingString', () => {
  it('returns the string value stored under the key', () => {
    expect(settingString({ 'ui.theme': 'dark' }, 'ui.theme')).toBe('dark')
  })

  it('returns undefined when the key is missing or the map is undefined', () => {
    expect(settingString({}, 'ui.theme')).toBeUndefined()
    expect(settingString(undefined, 'ui.theme')).toBeUndefined()
  })

  it('returns undefined for a has_value flag instead of the boolean', () => {
    const map: SettingsMap = { 'security.admin_allow_list.has_value': true }
    expect(settingString(map, 'security.admin_allow_list.has_value')).toBeUndefined()
  })

  it('returns undefined for a has_secret flag and keeps the masked value of its key', () => {
    const map: SettingsMap = {
      'mail.password': '********',
      'mail.password.has_secret': false,
    }
    expect(settingString(map, 'mail.password.has_secret')).toBeUndefined()
    expect(settingString(map, 'mail.password')).toBe('********')
  })

  it('returns undefined when a plain key holds a boolean', () => {
    expect(settingString({ 'ui.logo_url': true }, 'ui.logo_url')).toBeUndefined()
  })
})
