import type { SettingsMap } from '../api/settings'

/**
 * Returns the string value stored under `key`, or undefined when the key is missing or holds a boolean flag
 * (`<key>.has_value` / `<key>.has_secret`).
 * @param map - The settings map, or undefined while the settings are loading
 * @param key - The setting key to read
 */
export function settingString(map: SettingsMap | undefined, key: string): string | undefined {
  const value = map?.[key]
  return typeof value === 'string' ? value : undefined
}
