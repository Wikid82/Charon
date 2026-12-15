import type { ProxyHost } from '../api/proxyHosts'
import type { TFunction } from 'i18next'

/** The request filter states a proxy host can be in, in the order the form lists them. */
export const REQUEST_FILTER_STATES = ['off', 'monitor', 'block'] as const

/** The request filter states a proxy host can be in. */
export type RequestFilterState = (typeof REQUEST_FILTER_STATES)[number]

/** The two stored flags behind the request filter state. */
export interface RequestFilterFlags {
  block_exploits: boolean
  block_exploits_monitor: boolean
}

/**
 * Reads the request filter state from the two stored flags. With `block_exploits` off the state is Off, whatever
 * the monitor flag says. With it on, the monitor flag chooses between Monitor (log only) and Block.
 */
export function requestFilterState(flags: RequestFilterFlags): RequestFilterState {
  if (!flags.block_exploits) return 'off'
  return flags.block_exploits_monitor ? 'monitor' : 'block'
}

/** Returns the two stored flags for a request filter state. Off clears both flags. */
export function requestFilterFields(state: RequestFilterState): RequestFilterFlags {
  switch (state) {
    case 'off':
      return { block_exploits: false, block_exploits_monitor: false }
    case 'monitor':
      return { block_exploits: true, block_exploits_monitor: true }
    case 'block':
      return { block_exploits: true, block_exploits_monitor: false }
  }
}

export function formatSettingLabel(key: string) {
  switch (key) {
    case 'ssl_forced':
      return 'Force SSL'
    case 'http2_support':
      return 'HTTP/2 Support'
    case 'hsts_enabled':
      return 'HSTS Enabled'
    case 'hsts_subdomains':
      return 'HSTS Subdomains'
    case 'block_exploits':
      return 'Block Exploits'
    case 'websocket_support':
      return 'Websockets Support'
    case 'enable_standard_headers':
      return 'Standard Proxy Headers'
    default:
      return key
  }
}

export function settingHelpText(key: string, t?: TFunction) {
  switch (key) {
    case 'ssl_forced':
      return 'Redirect all HTTP traffic to HTTPS.'
    case 'http2_support':
      return 'Enable HTTP/2 for improved performance.'
    case 'hsts_enabled':
      return 'Send HSTS header to enforce HTTPS.'
    case 'hsts_subdomains':
      return 'Include subdomains in HSTS policy.'
    case 'block_exploits':
      return t ? t('proxyHosts.blockExploitsHelp') : ''
    case 'websocket_support':
      return 'Enable websocket proxying support.'
    case 'enable_standard_headers':
      return 'Add X-Real-IP and X-Forwarded-* headers for client IP detection.'
    default:
      return ''
  }
}

export function settingKeyToField(key: string) {
  switch (key) {
    case 'ssl_forced':
      return 'ssl_forced'
    case 'http2_support':
      return 'http2_support'
    case 'hsts_enabled':
      return 'hsts_enabled'
    case 'hsts_subdomains':
      return 'hsts_subdomains'
    case 'block_exploits':
      return 'block_exploits'
    case 'websocket_support':
      return 'websocket_support'
    case 'enable_standard_headers':
      return 'enable_standard_headers'
    default:
      return key
  }
}

export async function applyBulkSettingsToHosts(options: {
  hosts: ProxyHost[]
  hostUUIDs: string[]
  keysToApply: string[]
  bulkApplySettings: Record<string, { apply: boolean; value: boolean }>
  updateHost: (uuid: string, data: Partial<ProxyHost>) => Promise<ProxyHost>
  setApplyProgress?: (p: { current: number; total: number } | null) => void
}) {
  const { hosts, hostUUIDs, keysToApply, bulkApplySettings, updateHost, setApplyProgress } = options
  let completed = 0
  let errors = 0
  setApplyProgress?.({ current: 0, total: hostUUIDs.length })

  for (const uuid of hostUUIDs) {
    const patch: Partial<ProxyHost> = {}
    for (const key of keysToApply) {
      const field = settingKeyToField(key) as keyof ProxyHost
      ;(patch as unknown as Record<string, unknown>)[field as string] = bulkApplySettings[key].value
    }

    const host = hosts.find(h => h.uuid === uuid)
    if (!host) {
      errors++
      completed++
      setApplyProgress?.({ current: completed, total: hostUUIDs.length })
      continue
    }

    const merged: Partial<ProxyHost> = { ...host, ...patch }
    try {
      await updateHost(uuid, merged)
    } catch {
      errors++
    }

    completed++
    setApplyProgress?.({ current: completed, total: hostUUIDs.length })
  }

  setApplyProgress?.(null)
  return { errors, completed }
}

export default {}
