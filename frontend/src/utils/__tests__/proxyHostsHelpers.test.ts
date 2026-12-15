import { vi } from 'vitest'

import {
  formatSettingLabel,
  requestFilterFields,
  requestFilterState,
  settingHelpText,
  settingKeyToField,
  applyBulkSettingsToHosts,
} from '../proxyHostsHelpers'

import type { ProxyHost } from '../../api/proxyHosts'
import type { TFunction } from 'i18next'

/** Echoes the key, so assertions read the i18n key the helper asked for. */
const t = ((key: string) => key) as unknown as TFunction

describe('proxyHostsHelpers', () => {
  describe('formatSettingLabel', () => {
    it('returns correct labels for known keys', () => {
      expect(formatSettingLabel('ssl_forced')).toBe('Force SSL')
      expect(formatSettingLabel('http2_support')).toBe('HTTP/2 Support')
      expect(formatSettingLabel('hsts_enabled')).toBe('HSTS Enabled')
      expect(formatSettingLabel('hsts_subdomains')).toBe('HSTS Subdomains')
      expect(formatSettingLabel('block_exploits')).toBe('Block Exploits')
      expect(formatSettingLabel('websocket_support')).toBe('Websockets Support')
      expect(formatSettingLabel('enable_standard_headers')).toBe('Standard Proxy Headers')
    })
    it('returns key for unknown keys', () => {
      expect(formatSettingLabel('unknown_key')).toBe('unknown_key')
    })
  })

  describe('settingHelpText', () => {
    it('returns correct help text for known keys', () => {
      expect(settingHelpText('ssl_forced', t)).toContain('Redirect all HTTP traffic')
      expect(settingHelpText('http2_support', t)).toContain('Enable HTTP/2')
      expect(settingHelpText('block_exploits', t)).toBe('proxyHosts.blockExploitsHelp')
    })
    it('translates the request filter help through the supplied translator', () => {
      const translate = vi.fn((key: string) => `translated:${key}`)
      const translator = translate as unknown as TFunction
      expect(settingHelpText('block_exploits', translator)).toBe('translated:proxyHosts.blockExploitsHelp')
      expect(translate).toHaveBeenCalledWith('proxyHosts.blockExploitsHelp')
    })
    it('returns empty string for unknown keys', () => {
      expect(settingHelpText('unknown_key', t)).toBe('')
    })
  })

  describe('settingKeyToField', () => {
    it('returns correct field for known keys', () => {
      expect(settingKeyToField('ssl_forced')).toBe('ssl_forced')
      expect(settingKeyToField('websocket_support')).toBe('websocket_support')
    })
    it('returns key for unknown keys', () => {
      expect(settingKeyToField('unknown_key')).toBe('unknown_key')
    })
  })

  describe('request filter states', () => {
    it.each([
      ['off', { block_exploits: false, block_exploits_monitor: false }],
      ['monitor', { block_exploits: true, block_exploits_monitor: true }],
      ['block', { block_exploits: true, block_exploits_monitor: false }],
    ] as const)('maps %s to its stored flags and back', (state, flags) => {
      expect(requestFilterFields(state)).toEqual(flags)
      expect(requestFilterState(flags)).toBe(state)
    })

    it('reads Off whenever block_exploits is false, even with the monitor flag set', () => {
      expect(requestFilterState({ block_exploits: false, block_exploits_monitor: true })).toBe('off')
    })
  })

  describe('applyBulkSettingsToHosts request filter', () => {
    it('changes only block_exploits and keeps each host monitor flag', async () => {
      const monitorHost = { uuid: 'm1', block_exploits: false, block_exploits_monitor: true } as unknown as ProxyHost
      const blockHost = { uuid: 'b1', block_exploits: true, block_exploits_monitor: false } as unknown as ProxyHost
      const updateHost = vi.fn().mockResolvedValue({} as ProxyHost)

      await applyBulkSettingsToHosts({
        hosts: [monitorHost, blockHost],
        hostUUIDs: ['m1', 'b1'],
        keysToApply: ['block_exploits'],
        bulkApplySettings: { block_exploits: { apply: true, value: true } },
        updateHost,
      })

      expect(updateHost).toHaveBeenCalledWith('m1', { ...monitorHost, block_exploits: true })
      expect(updateHost).toHaveBeenCalledWith('b1', { ...blockHost, block_exploits: true })
    })

    it('turning block_exploits off sets Off and leaves the stored monitor flag as it is', async () => {
      const monitorHost = { uuid: 'm1', block_exploits: true, block_exploits_monitor: true } as unknown as ProxyHost
      const updateHost = vi.fn().mockResolvedValue({} as ProxyHost)

      await applyBulkSettingsToHosts({
        hosts: [monitorHost],
        hostUUIDs: ['m1'],
        keysToApply: ['block_exploits'],
        bulkApplySettings: { block_exploits: { apply: true, value: false } },
        updateHost,
      })

      expect(updateHost).toHaveBeenCalledWith('m1', { ...monitorHost, block_exploits: false })
    })
  })

  describe('applyBulkSettingsToHosts', () => {
    const mockHosts: ProxyHost[] = [
      { uuid: 'h1', is_enabled: true } as unknown as ProxyHost,
      { uuid: 'h2', is_enabled: false } as unknown as ProxyHost
    ]
    const mockUpdateHost = vi.fn()
    const mockSetProgress = vi.fn()

    beforeEach(() => {
      vi.clearAllMocks()
    })

    it('applies settings to specified hosts', async () => {
      mockUpdateHost.mockResolvedValue({} as ProxyHost)

      const result = await applyBulkSettingsToHosts({
        hosts: mockHosts,
        hostUUIDs: ['h1'],
        keysToApply: ['ssl_forced'],
        bulkApplySettings: {
            ssl_forced: { apply: true, value: true }
        },
        updateHost: mockUpdateHost,
        setApplyProgress: mockSetProgress
      })

      expect(result).toEqual({ errors: 0, completed: 1 })
      expect(mockUpdateHost).toHaveBeenCalledWith('h1', expect.objectContaining({
          uuid: 'h1',
          ssl_forced: true
      }))
      expect(mockUpdateHost).toHaveBeenCalledTimes(1)
      expect(mockSetProgress).toHaveBeenCalled()
    })

    it('handles errors during update', async () => {
      mockUpdateHost.mockRejectedValue(new Error('Update failed'))

      const result = await applyBulkSettingsToHosts({
        hosts: mockHosts,
        hostUUIDs: ['h1'],
        keysToApply: ['ssl_forced'],
        bulkApplySettings: {
            ssl_forced: { apply: true, value: true }
        },
        updateHost: mockUpdateHost
      })

      expect(result).toEqual({ errors: 1, completed: 1 })
    })

    it('handles missing hosts', async () => {
        const result = await applyBulkSettingsToHosts({
            hosts: mockHosts,
            // h3 doesn't exist
            hostUUIDs: ['h3'],
            keysToApply: ['ssl_forced'],
            bulkApplySettings: {
                ssl_forced: { apply: true, value: true }
            },
            updateHost: mockUpdateHost
        })

        expect(result).toEqual({ errors: 1, completed: 1 })
        expect(mockUpdateHost).not.toHaveBeenCalled()
    })

    it('handles multiple hosts and settings', async () => {
        mockUpdateHost.mockResolvedValue({} as ProxyHost)

        const result = await applyBulkSettingsToHosts({
          hosts: mockHosts,
          hostUUIDs: ['h1', 'h2'],
          keysToApply: ['ssl_forced', 'http2_support'],
          bulkApplySettings: {
              ssl_forced: { apply: true, value: true },
              http2_support: { apply: true, value: false }
          },
          updateHost: mockUpdateHost,
          setApplyProgress: mockSetProgress
        })

        expect(result).toEqual({ errors: 0, completed: 2 })
        expect(mockUpdateHost).toHaveBeenCalledWith('h1', expect.objectContaining({
            uuid: 'h1',
            ssl_forced: true,
            http2_support: false
        }))
        expect(mockUpdateHost).toHaveBeenCalledWith('h2', expect.objectContaining({
            uuid: 'h2',
            ssl_forced: true,
            http2_support: false
        }))
        expect(mockUpdateHost).toHaveBeenCalledTimes(2)
      })
  })
})
