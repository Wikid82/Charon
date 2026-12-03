import { describe, it, expect, vi, beforeEach } from 'vitest';

import { accessListsApi, selfCheckAccessList, type AccessList, type AccessListSelfCheckDraft } from '../accessLists';
import client from '../client';


// Mock the client module
vi.mock('../client', () => ({
  default: {
    get: vi.fn(),
    post: vi.fn(),
    put: vi.fn(),
    delete: vi.fn(),
  },
}));

describe('accessListsApi', () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  describe('list', () => {
    it('should fetch all access lists', async () => {
      const mockLists: AccessList[] = [
        {
          uuid: 'test-uuid',
          name: 'Test ACL',
          description: 'Test description',
          type: 'whitelist',
          ip_rules: '[{"cidr":"192.168.1.0/24"}]',
          country_codes: '',
          local_network_only: false,
          exclude_local_network: false,
          enabled: true,
          created_at: '2024-01-01T00:00:00Z',
          updated_at: '2024-01-01T00:00:00Z',
        },
      ];

      vi.mocked(client.get).mockResolvedValueOnce({ data: mockLists });

      const result = await accessListsApi.list();

      expect(client.get).toHaveBeenCalledWith<[string]>('/access-lists');
      expect(result).toEqual(mockLists);
    });
  });

  describe('get', () => {
    it('should fetch access list by UUID', async () => {
      const mockList: AccessList = {
        uuid: 'test-uuid',
        name: 'Test ACL',
        description: 'Test description',
        type: 'whitelist',
        ip_rules: '[{"cidr":"192.168.1.0/24"}]',
        country_codes: '',
        local_network_only: false,
        exclude_local_network: false,
        enabled: true,
        created_at: '2024-01-01T00:00:00Z',
        updated_at: '2024-01-01T00:00:00Z',
      };

      vi.mocked(client.get).mockResolvedValueOnce({ data: mockList });

      const result = await accessListsApi.get('test-uuid');

      expect(client.get).toHaveBeenCalledWith<[string]>('/access-lists/test-uuid');
      expect(result).toEqual(mockList);
    });
  });

  describe('create', () => {
    it('should create a new access list', async () => {
      const newList = {
        name: 'New ACL',
        description: 'New description',
        type: 'whitelist' as const,
        ip_rules: '[{"cidr":"10.0.0.0/8"}]',
        enabled: true,
      };

      const mockResponse: AccessList = {
        uuid: 'new-uuid',
        ...newList,
        country_codes: '',
        local_network_only: false,
        exclude_local_network: false,
        created_at: '2024-01-01T00:00:00Z',
        updated_at: '2024-01-01T00:00:00Z',
      };

      vi.mocked(client.post).mockResolvedValueOnce({ data: mockResponse });

      const result = await accessListsApi.create(newList);

      expect(client.post).toHaveBeenCalledWith<[string, typeof newList]>('/access-lists', newList);
      expect(result).toEqual(mockResponse);
    });
  });

  describe('update', () => {
    it('should update an access list', async () => {
      const updates = {
        name: 'Updated ACL',
        enabled: false,
      };

      const mockResponse: AccessList = {
        uuid: 'test-uuid',
        name: 'Updated ACL',
        description: 'Test description',
        type: 'whitelist',
        ip_rules: '[{"cidr":"192.168.1.0/24"}]',
        country_codes: '',
        local_network_only: false,
        exclude_local_network: false,
        enabled: false,
        created_at: '2024-01-01T00:00:00Z',
        updated_at: '2024-01-01T00:00:00Z',
      };

      vi.mocked(client.put).mockResolvedValueOnce({ data: mockResponse });

      const result = await accessListsApi.update('test-uuid', updates);

      expect(client.put).toHaveBeenCalledWith<[string, typeof updates]>('/access-lists/test-uuid', updates);
      expect(result).toEqual(mockResponse);
    });
  });

  describe('delete', () => {
    it('should delete an access list', async () => {
      vi.mocked(client.delete).mockResolvedValueOnce({ data: undefined });

      await accessListsApi.delete('test-uuid');

      expect(client.delete).toHaveBeenCalledWith<[string]>('/access-lists/test-uuid');
    });
  });

  describe('testIP', () => {
    it('should test an IP against an access list', async () => {
      const mockResponse = {
        allowed: true,
        reason: 'IP matches whitelist rule',
      };

      vi.mocked(client.post).mockResolvedValueOnce({ data: mockResponse });

      const result = await accessListsApi.testIP('test-uuid', '192.168.1.100');

      expect(client.post).toHaveBeenCalledWith<[string, { ip_address: string }]>('/access-lists/test-uuid/test', {
        ip_address: '192.168.1.100',
      });
      expect(result).toEqual(mockResponse);
    });
  });

  describe('getTemplates', () => {
    it('should fetch access list templates', async () => {
      const mockTemplates = [
        {
          name: 'Private Networks',
          description: 'RFC1918 private networks',
          type: 'whitelist' as const,
          ip_rules: '[{"cidr":"10.0.0.0/8"},{"cidr":"172.16.0.0/12"},{"cidr":"192.168.0.0/16"}]',
        },
      ];

      vi.mocked(client.get).mockResolvedValueOnce({ data: mockTemplates });

      const result = await accessListsApi.getTemplates();

      expect(client.get).toHaveBeenCalledWith<[string]>('/access-lists/templates');
      expect(result).toEqual(mockTemplates);
    });
  });
});

describe('selfCheckAccessList', () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it('posts the unsaved draft and returns the decision', async () => {
    const draft: AccessListSelfCheckDraft = {
      type: 'geo_blacklist',
      country_codes: 'RU,CN',
      ip_rules: '',
      local_network_only: false,
      exclude_local_network: false,
      enabled: true,
    };
    const decision = {
      ip_address: '203.0.113.7',
      country_code: 'RU',
      allowed: false,
      admin_exempt: false,
      geoip_available: true,
      reason: 'country_blocked',
    };
    vi.mocked(client.post).mockResolvedValueOnce({ data: decision });

    const result = await selfCheckAccessList(draft);

    expect(client.post).toHaveBeenCalledWith<[string, AccessListSelfCheckDraft]>('/access-lists/self-check', draft);
    expect(result).toEqual(decision);
  });

  it('sends exclude_local_network unchanged so the self-check uses the unsaved choice', async () => {
    const draft: AccessListSelfCheckDraft = {
      type: 'geo_whitelist',
      country_codes: 'US',
      ip_rules: '',
      local_network_only: false,
      exclude_local_network: true,
      enabled: true,
    };
    vi.mocked(client.post).mockResolvedValueOnce({
      data: { ip_address: '127.0.0.1', country_code: '', allowed: false, admin_exempt: false, geoip_available: true, reason: 'no_country' },
    });

    await selfCheckAccessList(draft);

    expect(client.post).toHaveBeenCalledWith('/access-lists/self-check', expect.objectContaining({ exclude_local_network: true }));
  });

  it('propagates a refused request', async () => {
    vi.mocked(client.post).mockRejectedValueOnce(new Error('forbidden'));

    await expect(
      selfCheckAccessList({ type: 'geo_whitelist', country_codes: 'DE', ip_rules: '', local_network_only: false, exclude_local_network: false, enabled: true })
    ).rejects.toThrow('forbidden');
  });
});
