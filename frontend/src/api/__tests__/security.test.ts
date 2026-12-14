import { describe, it, expect, vi, beforeEach } from 'vitest'

import client from '../client'
import * as security from '../security'

vi.mock('../client')

describe('STANDARD_RATE_LIMIT', () => {
  it('matches the standard thresholds written by the backend', () => {
    expect(security.STANDARD_RATE_LIMIT).toEqual({ requests: 100, windowSec: 60, burst: 20 })
  })
})

describe('security API', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  describe('getSecurityStatus', () => {
    it('should call GET /security/status', async () => {
      const mockData: security.SecurityStatus = {
        cerberus: { enabled: true },
        crowdsec: { mode: 'local', api_url: 'http://localhost:8080', enabled: true },
        waf: { mode: 'enabled', enabled: true },
        rate_limit: { mode: 'enabled', enabled: true },
        acl: { enabled: true }
      }
      vi.mocked(client.get).mockResolvedValue({ data: mockData })

      const result = await security.getSecurityStatus()

      expect(client.get).toHaveBeenCalledWith('/security/status')
      expect(result).toEqual(mockData)
    })
  })

  describe('getSecurityConfig', () => {
    it('should call GET /security/config', async () => {
      const mockData = { config: { admin_whitelist: '10.0.0.0/8' } }
      vi.mocked(client.get).mockResolvedValue({ data: mockData })

      const result = await security.getSecurityConfig()

      expect(client.get).toHaveBeenCalledWith('/security/config')
      expect(result).toEqual(mockData)
    })
  })

  describe('updateSecurityConfig', () => {
    it('should call POST /security/config with payload', async () => {
      const payload: security.SecurityConfigPayload = {
        name: 'test',
        enabled: true,
        admin_whitelist: '10.0.0.0/8'
      }
      const mockData = { success: true }
      vi.mocked(client.post).mockResolvedValue({ data: mockData })

      const result = await security.updateSecurityConfig(payload)

      expect(client.post).toHaveBeenCalledWith('/security/config', payload)
      expect(result).toEqual(mockData)
    })

    it('should post a single-key payload as exactly that key', async () => {
      vi.mocked(client.post).mockResolvedValue({ data: { success: true } })

      await security.updateSecurityConfig({ name: 'default', admin_whitelist: '' })

      const [, body] = vi.mocked(client.post).mock.calls[0]
      expect(body).toStrictEqual({ name: 'default', admin_whitelist: '' })
    })

    it('should handle all payload fields', async () => {
      const payload: security.SecurityConfigPayload = {
        name: 'test',
        enabled: true,
        admin_whitelist: '10.0.0.0/8',
        crowdsec_mode: 'local',
        crowdsec_api_url: 'http://localhost:8080',
        waf_mode: 'enabled',
        waf_rules_source: 'coreruleset',
        waf_learning: true,
        rate_limit_enable: true,
        rate_limit_burst: 10,
        rate_limit_requests: 100,
        rate_limit_window_sec: 60
      }
      const mockData = { success: true }
      vi.mocked(client.post).mockResolvedValue({ data: mockData })

      const result = await security.updateSecurityConfig(payload)

      expect(client.post).toHaveBeenCalledWith('/security/config', payload)
      expect(result).toEqual(mockData)
    })
  })

  describe('generateBreakGlassToken', () => {
    it('should call POST /security/breakglass/generate', async () => {
      const mockData = { token: 'abc123' }
      vi.mocked(client.post).mockResolvedValue({ data: mockData })

      const result = await security.generateBreakGlassToken()

      expect(client.post).toHaveBeenCalledWith('/security/breakglass/generate')
      expect(result).toEqual(mockData)
    })
  })

  describe('enableCerberus', () => {
    it('should call POST /security/enable with payload', async () => {
      const payload = { mode: 'full' }
      const mockData = { success: true }
      vi.mocked(client.post).mockResolvedValue({ data: mockData })

      const result = await security.enableCerberus(payload)

      expect(client.post).toHaveBeenCalledWith('/security/enable', payload)
      expect(result).toEqual(mockData)
    })

    it('should call POST /security/enable with empty object when no payload', async () => {
      const mockData = { success: true }
      vi.mocked(client.post).mockResolvedValue({ data: mockData })

      const result = await security.enableCerberus()

      expect(client.post).toHaveBeenCalledWith('/security/enable', {})
      expect(result).toEqual(mockData)
    })
  })

  describe('disableCerberus', () => {
    it('should call POST /security/disable with payload', async () => {
      const payload = { reason: 'maintenance' }
      const mockData = { success: true }
      vi.mocked(client.post).mockResolvedValue({ data: mockData })

      const result = await security.disableCerberus(payload)

      expect(client.post).toHaveBeenCalledWith('/security/disable', payload)
      expect(result).toEqual(mockData)
    })

    it('should call POST /security/disable with empty object when no payload', async () => {
      const mockData = { success: true }
      vi.mocked(client.post).mockResolvedValue({ data: mockData })

      const result = await security.disableCerberus()

      expect(client.post).toHaveBeenCalledWith('/security/disable', {})
      expect(result).toEqual(mockData)
    })
  })

  describe('getDecisions', () => {
    it('should call GET /security/decisions with default limit', async () => {
      const mockData = { decisions: [] }
      vi.mocked(client.get).mockResolvedValue({ data: mockData })

      const result = await security.getDecisions()

      expect(client.get).toHaveBeenCalledWith('/security/decisions?limit=50')
      expect(result).toEqual(mockData)
    })

    it('should call GET /security/decisions with custom limit', async () => {
      const mockData = { decisions: [] }
      vi.mocked(client.get).mockResolvedValue({ data: mockData })

      const result = await security.getDecisions(100)

      expect(client.get).toHaveBeenCalledWith('/security/decisions?limit=100')
      expect(result).toEqual(mockData)
    })
  })

  describe('createDecision', () => {
    it('should call POST /security/decisions with payload', async () => {
      const payload = { value: '1.2.3.4', duration: '4h', type: 'ban' }
      const mockData = { success: true }
      vi.mocked(client.post).mockResolvedValue({ data: mockData })

      const result = await security.createDecision(payload)

      expect(client.post).toHaveBeenCalledWith('/security/decisions', payload)
      expect(result).toEqual(mockData)
    })
  })

  describe('getRuleSets', () => {
    it('should call GET /security/rulesets', async () => {
      const mockData: security.RuleSetsResponse = {
        rulesets: [
          {
            uuid: 'abc-123',
            name: 'OWASP CRS',
            source_url: 'https://example.com/rules',
            mode: 'blocking',
            last_updated: '2025-12-04T00:00:00Z',
            content: 'rule content'
          }
        ]
      }
      vi.mocked(client.get).mockResolvedValue({ data: mockData })

      const result = await security.getRuleSets()

      expect(client.get).toHaveBeenCalledWith('/security/rulesets')
      expect(result).toEqual(mockData)
    })
  })

  describe('upsertRuleSet', () => {
    it('should call POST /security/rulesets with create payload', async () => {
      const payload: security.UpsertRuleSetPayload = {
        name: 'Custom Rules',
        content: 'rule content',
        mode: 'blocking'
      }
      const mockData = { success: true }
      vi.mocked(client.post).mockResolvedValue({ data: mockData })

      const result = await security.upsertRuleSet(payload)

      expect(client.post).toHaveBeenCalledWith('/security/rulesets', payload)
      expect(result).toEqual(mockData)
    })

    it('should call POST /security/rulesets with update payload', async () => {
      const payload: security.UpsertRuleSetPayload = {
        name: 'Updated Rules',
        source_url: 'https://example.com/rules',
        mode: 'detection'
      }
      const mockData = { success: true }
      vi.mocked(client.post).mockResolvedValue({ data: mockData })

      const result = await security.upsertRuleSet(payload)

      expect(client.post).toHaveBeenCalledWith('/security/rulesets', payload)
      expect(result).toEqual(mockData)
    })
  })

  describe('deleteRuleSet', () => {
    it('should call DELETE /security/rulesets/:uuid', async () => {
      const mockData = { success: true }
      vi.mocked(client.delete).mockResolvedValue({ data: mockData })

      const result = await security.deleteRuleSet('abc-123')

      expect(client.delete).toHaveBeenCalledWith('/security/rulesets/abc-123')
      expect(result).toEqual(mockData)
    })

    it('encodes the uuid in the path', async () => {
      vi.mocked(client.delete).mockResolvedValue({ data: {} })

      await security.deleteRuleSet('a/b c')

      expect(client.delete).toHaveBeenCalledWith('/security/rulesets/a%2Fb%20c')
    })
  })

  describe('GeoIP database', () => {
    it('getGeoIPStatus reads the card status', async () => {
      const status = { source: 'bundled', can_replace: true }
      vi.mocked(client.get).mockResolvedValue({ data: status })

      await expect(security.getGeoIPStatus()).resolves.toEqual(status)
      expect(client.get).toHaveBeenCalledWith('/security/geoip/status')
    })

    it('reloadGeoIP posts a reload', async () => {
      vi.mocked(client.post).mockResolvedValue({ data: { message: 'ok' } })

      await expect(security.reloadGeoIP()).resolves.toEqual({ message: 'ok' })
      expect(client.post).toHaveBeenCalledWith('/security/geoip/reload')
    })

    it('lookupGeoIP sends the address as ip_address', async () => {
      const answer = { ip_address: '8.8.8.8', country_code: 'US', found: true }
      vi.mocked(client.post).mockResolvedValue({ data: answer })

      await expect(security.lookupGeoIP('8.8.8.8')).resolves.toEqual(answer)
      expect(client.post).toHaveBeenCalledWith('/security/geoip/lookup', { ip_address: '8.8.8.8' })
    })

    it('replaceGeoIPDatabase uploads the file as the single part named file', async () => {
      const change = { status: { source: 'data' }, replaced_previous: false }
      vi.mocked(client.post).mockResolvedValue({ data: change })
      const file = new File(['mmdb'], 'GeoLite2-Country.mmdb')

      await expect(security.replaceGeoIPDatabase(file)).resolves.toEqual(change)
      const [url, body] = vi.mocked(client.post).mock.calls[0]
      expect(url).toBe('/security/geoip/database')
      expect(body).toBeInstanceOf(FormData)
      expect([...(body as FormData).keys()]).toEqual(['file'])
      expect((body as FormData).get('file')).toBeInstanceOf(File)
    })

    it('removeGeoIPDatabase deletes the data-folder copy', async () => {
      const change = { status: { source: 'bundled' } }
      vi.mocked(client.delete).mockResolvedValue({ data: change })

      await expect(security.removeGeoIPDatabase()).resolves.toEqual(change)
      expect(client.delete).toHaveBeenCalledWith('/security/geoip/database')
    })
  })
})

describe('trusted proxies API', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  const response: security.TrustedProxiesResponse = {
    proxies: ['10.0.0.0/8'],
    source: 'setting',
    dropped_entries: [],
    always_trusted: ['127.0.0.1/32', '::1/128'],
    api_layer: [],
    warnings: [],
  }

  it('GETs /security/trusted-proxies', async () => {
    vi.mocked(client.get).mockResolvedValue({ data: response })

    await expect(security.getTrustedProxies()).resolves.toEqual(response)
    expect(client.get).toHaveBeenCalledWith('/security/trusted-proxies')
  })

  it('PUTs the entries under proxies', async () => {
    vi.mocked(client.put).mockResolvedValue({ data: response })

    await expect(security.saveTrustedProxies(['10.0.0.0/8'])).resolves.toEqual(response)
    expect(client.put).toHaveBeenCalledWith('/security/trusted-proxies', { proxies: ['10.0.0.0/8'] })
  })

  it('DELETEs /security/trusted-proxies to clear the saved list', async () => {
    vi.mocked(client.delete).mockResolvedValue({ data: response })

    await expect(security.resetTrustedProxies()).resolves.toEqual(response)
    expect(client.delete).toHaveBeenCalledWith('/security/trusted-proxies')
  })
})

describe('management access API', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('GETs /security/management-access', async () => {
    const body: security.ManagementAccessResponse = {
      lists: [{ uuid: 'list-1', name: 'Office', type: 'whitelist', enabled: true }],
      enforced: true,
    }
    vi.mocked(client.get).mockResolvedValue({ data: body })

    await expect(security.getManagementAccess()).resolves.toEqual(body)
    expect(client.get).toHaveBeenCalledWith('/security/management-access')
  })

  it('PUTs the chosen list UUIDs under list_uuids', async () => {
    const body: security.ManagementAccessResponse = { lists: [], enforced: false }
    vi.mocked(client.put).mockResolvedValue({ data: body })

    await expect(security.saveManagementAccess(['list-1'])).resolves.toEqual(body)
    expect(client.put).toHaveBeenCalledWith('/security/management-access', { list_uuids: ['list-1'] })
  })
})

describe('management API rate limit API', () => {
  const budget: security.ApiRateLimitBudget = {
    enabled: true,
    requests: 120,
    window_sec: 60,
    burst: 20,
    sources: { requests: 'setting', window_sec: 'default', burst: 'environment' },
    bounds: { max_requests: 100000, max_window_sec: 86400, max_burst: 10000 },
  }

  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('GETs /security/api-rate-limit', async () => {
    vi.mocked(client.get).mockResolvedValue({ data: budget })

    await expect(security.getApiRateLimit()).resolves.toEqual(budget)
    expect(client.get).toHaveBeenCalledWith('/security/api-rate-limit')
  })

  it('PUTs the update as given, keeping null to clear a field', async () => {
    vi.mocked(client.put).mockResolvedValue({ data: budget })

    await expect(security.updateApiRateLimit({ requests: 120, burst: null })).resolves.toEqual(budget)
    expect(client.put).toHaveBeenCalledWith('/security/api-rate-limit', { requests: 120, burst: null })
  })
})
