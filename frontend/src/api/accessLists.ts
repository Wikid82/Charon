import client from './client';

export interface AccessListRule {
  cidr: string;
  description: string;
}

export interface AccessList {
  /**
   * @deprecated The backend omits this field from JSON responses
   * (`json:"-"` on `models.AccessList.ID`) — UUIDs are the public identifier
   * convention for this resource. Never read this field; use `uuid` instead.
   */
  id?: number;
  uuid: string;
  name: string;
  description: string;
  type: 'whitelist' | 'blacklist' | 'geo_whitelist' | 'geo_blacklist';
  ip_rules: string; // JSON string of AccessListRule[]
  country_codes: string; // Comma-separated
  local_network_only: boolean;
  /** Geo allow-lists only: when true, local network visitors are refused instead of admitted. */
  exclude_local_network: boolean;
  enabled: boolean;
  created_at: string;
  updated_at: string;
}

export interface CreateAccessListRequest {
  name: string;
  description?: string;
  type: 'whitelist' | 'blacklist' | 'geo_whitelist' | 'geo_blacklist';
  ip_rules?: string;
  country_codes?: string;
  local_network_only?: boolean;
  exclude_local_network?: boolean;
  enabled?: boolean;
}

export interface TestIPRequest {
  ip_address: string;
}

export interface TestIPResponse {
  allowed: boolean;
  reason: string;
}

export interface AccessListTemplate {
  name: string;
  description: string;
  type: string;
  local_network_only?: boolean;
  country_codes?: string;
}

export const accessListsApi = {
  /**
   * Fetches all access lists.
   * @returns Promise resolving to array of AccessList objects
   * @throws {AxiosError} If the request fails
   */
  async list(): Promise<AccessList[]> {
    const response = await client.get<AccessList[]>('/access-lists');
    return response.data;
  },

  /**
   * Gets a single access list by UUID.
   * @param uuid - The access list UUID
   * @returns Promise resolving to the AccessList object
   * @throws {AxiosError} If the request fails or access list not found
   */
  async get(uuid: string): Promise<AccessList> {
    const response = await client.get<AccessList>(`/access-lists/${uuid}`);
    return response.data;
  },

  /**
   * Creates a new access list.
   * @param data - CreateAccessListRequest with access list configuration
   * @returns Promise resolving to the created AccessList
   * @throws {AxiosError} If creation fails or validation errors occur
   */
  async create(data: CreateAccessListRequest): Promise<AccessList> {
    const response = await client.post<AccessList>('/access-lists', data);
    return response.data;
  },

  /**
   * Updates an existing access list.
   * @param uuid - The access list UUID to update
   * @param data - Partial CreateAccessListRequest with fields to update
   * @returns Promise resolving to the updated AccessList
   * @throws {AxiosError} If update fails or access list not found
   */
  async update(uuid: string, data: Partial<CreateAccessListRequest>): Promise<AccessList> {
    const response = await client.put<AccessList>(`/access-lists/${uuid}`, data);
    return response.data;
  },

  /**
   * Deletes an access list.
   * @param uuid - The access list UUID to delete
   * @throws {AxiosError} If deletion fails or access list not found
   */
  async delete(uuid: string): Promise<void> {
    await client.delete(`/access-lists/${uuid}`);
  },

  /**
   * Tests if an IP address would be allowed or blocked by an access list.
   * @param uuid - The access list UUID to test against
   * @param ipAddress - The IP address to test
   * @returns Promise resolving to TestIPResponse with allowed status and reason
   * @throws {AxiosError} If test fails or access list not found
   */
  async testIP(uuid: string, ipAddress: string): Promise<TestIPResponse> {
    const response = await client.post<TestIPResponse>(`/access-lists/${uuid}/test`, {
      ip_address: ipAddress,
    });
    return response.data;
  },

  /**
   * Gets predefined access list templates.
   * @returns Promise resolving to array of AccessListTemplate objects
   * @throws {AxiosError} If the request fails
   */
  async getTemplates(): Promise<AccessListTemplate[]> {
    const response = await client.get<AccessListTemplate[]>('/access-lists/templates');
    return response.data;
  },
};

/** Unsaved access list settings sent to the self-check; same shape as the create and update payloads. */
export interface AccessListSelfCheckDraft {
  type: AccessList['type'];
  country_codes: string;
  ip_rules: string;
  local_network_only: boolean;
  exclude_local_network: boolean;
  enabled: boolean;
}

/** Decision the proxy would make for the viewer's current address under the draft. */
export interface AccessListSelfCheckResult {
  ip_address: string;
  country_code: string;
  allowed: boolean;
  admin_exempt: boolean;
  geoip_available: boolean;
  reason: string;
}

/**
 * Checks whether an unsaved access list would refuse the address the viewer is using now (admin only).
 * Nothing is persisted.
 * @param draft - The list settings as they are currently edited
 * @returns Promise resolving to the self-check decision
 * @throws {AxiosError} If the request fails or the caller is not an admin
 */
export async function selfCheckAccessList(draft: AccessListSelfCheckDraft): Promise<AccessListSelfCheckResult> {
  const response = await client.post<AccessListSelfCheckResult>('/access-lists/self-check', draft);
  return response.data;
}
