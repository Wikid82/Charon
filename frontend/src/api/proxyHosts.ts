import { isAxiosError } from 'axios';

import client from './client';
import { getApiErrorCode } from './errorBody';

import type { IconView } from './hostIconTypes';

export interface Location {
  uuid?: string;
  path: string;
  forward_scheme: string;
  forward_host: string;
  forward_port: number;
}

export interface Certificate {
  id?: number;
  uuid: string;
  name: string;
  provider: string;
  domains: string;
  expires_at: string;
}

export type ApplicationPreset = 'none' | 'plex' | 'jellyfin' | 'emby' | 'homeassistant' | 'nextcloud' | 'vaultwarden';

export interface ProxyHost {
  uuid: string;
  name: string;
  domain_names: string;
  /** Optional path the host serves (for example `/deploy`). Empty or omitted means the whole domain. */
  path_prefix?: string;
  forward_scheme: string;
  forward_host: string;
  forward_port: number;
  ssl_forced: boolean;
  http2_support: boolean;
  hsts_enabled: boolean;
  hsts_subdomains: boolean;
  block_exploits: boolean;
  /** With block_exploits on: true records matching requests (Monitor) instead of refusing them (Block). */
  block_exploits_monitor: boolean;
  websocket_support: boolean;
  enable_standard_headers?: boolean;
  forward_auth_enabled?: boolean;
  basic_auth_enabled?: boolean;
  basic_auth_username?: string;
  /** Read-only. True when a password hash is stored; the password itself is never returned. */
  basic_auth_password_set?: boolean;
  /** Write-only. Sent only when the user typed a new password; never present in responses. */
  basic_auth_password?: string;
  waf_disabled?: boolean;
  application: ApplicationPreset;
  locations: Location[];
  /** Caddy config. Omitted for standard users; `has_advanced_config` tells them whether one is set. */
  advanced_config?: string;
  advanced_config_backup?: string;
  has_advanced_config?: boolean;
  /** False when the last successful apply left this host out of the configuration. Omitted (active) otherwise. */
  active_config?: boolean;
  enabled: boolean;
  /** Host icon for the list view; null or omitted when the host has none. */
  icon?: IconView | null;
  certificate_id?: number | string | null;
  certificate?: Certificate | null;
  access_list_id?: number | string | null;
  access_list?: {
    uuid: string;
    name: string;
    description: string;
    type: string;
  } | null;
  proxy_group_id?: number | string | null;
  proxy_group?: {
    uuid: string;
    name: string;
    color: string;
  } | null;
  security_header_profile_id?: number | string | null;
  dns_provider_id?: number | string | null;
  dns_provider?: {
    uuid: string;
    name: string;
    provider_type: string;
    is_default: boolean;
  } | null;
  security_header_profile?: {
    id?: number;
    uuid: string;
    name: string;
    description: string;
    security_score: number;
    is_preset: boolean;
  } | null;
  created_at: string;
  updated_at: string;
}

/**
 * Fetches all proxy hosts from the API.
 * @returns Promise resolving to array of ProxyHost objects
 * @throws {AxiosError} If the request fails
 */
export const getProxyHosts = async (): Promise<ProxyHost[]> => {
  const { data } = await client.get<ProxyHost[]>('/proxy-hosts');
  return data;
};

/**
 * Fetches a single proxy host by UUID.
 * @param uuid - The unique identifier of the proxy host
 * @returns Promise resolving to the ProxyHost object
 * @throws {AxiosError} If the request fails or host not found
 */
export const getProxyHost = async (uuid: string): Promise<ProxyHost> => {
  const { data } = await client.get<ProxyHost>(`/proxy-hosts/${uuid}`);
  return data;
};

/**
 * Creates a new proxy host.
 * @param host - Partial ProxyHost object with configuration
 * @returns Promise resolving to the created ProxyHost
 * @throws {AxiosError} If the request fails or validation errors occur
 */
export const createProxyHost = async (host: Partial<ProxyHost>): Promise<ProxyHost> => {
  const { data } = await client.post<ProxyHost>('/proxy-hosts', host);
  return data;
};

/**
 * Updates an existing proxy host.
 * @param uuid - The unique identifier of the proxy host to update
 * @param host - Partial ProxyHost object with fields to update
 * @returns Promise resolving to the updated ProxyHost
 * @throws {AxiosError} If the request fails or host not found
 */
export const updateProxyHost = async (uuid: string, host: Partial<ProxyHost>): Promise<ProxyHost> => {
  const { data } = await client.put<ProxyHost>(`/proxy-hosts/${uuid}`, host);
  return data;
};

/**
 * Deletes a proxy host.
 * @param uuid - The unique identifier of the proxy host to delete
 * @param deleteUptime - Optional flag to also delete associated uptime monitors
 * @throws {AxiosError} If the request fails or host not found
 */
export const deleteProxyHost = async (uuid: string, deleteUptime?: boolean): Promise<void> => {
  const url = `/proxy-hosts/${uuid}${deleteUptime ? '?delete_uptime=true' : ''}`;
  await client.delete(url);
};

/**
 * Error codes the duplicate endpoint attaches to a 409 refusal. A 404 (unknown host) carries no code.
 */
export const PROXY_HOST_DUPLICATE_ERROR_CODES = [
  'duplicate_name_unavailable',
  'duplicate_source_domain_invalid',
  'duplicate_source_changed',
] as const;

export type ProxyHostDuplicateErrorCode = (typeof PROXY_HOST_DUPLICATE_ERROR_CODES)[number];

/** What a failed duplicate request refused: a 409 error code, or 'not_found' for a 404. */
export type ProxyHostDuplicateFailure = ProxyHostDuplicateErrorCode | 'not_found';

/**
 * Reads why a duplicate request was refused.
 * @param err - The value thrown by duplicateProxyHost
 * @returns The 409 error code, 'not_found' for a 404, or undefined for any other failure
 */
export function getProxyHostDuplicateFailure(err: unknown): ProxyHostDuplicateFailure | undefined {
  const code = getApiErrorCode(err, PROXY_HOST_DUPLICATE_ERROR_CODES);
  if (code) return code;
  if (isAxiosError(err) && err.response?.status === 404) return 'not_found';
  return undefined;
}

/**
 * Copies a proxy host into a new, disabled host on a placeholder domain (`copy.<domain>`).
 * @param uuid - The unique identifier of the host to copy
 * @param name - Optional name for the copy. Omitted, the server keeps the source name.
 * @returns Promise resolving to the new host, in the same shape as getProxyHost
 * @throws {AxiosError} 404 for an unknown host, 409 with an error code in PROXY_HOST_DUPLICATE_ERROR_CODES
 */
export const duplicateProxyHost = async (uuid: string, name?: string): Promise<ProxyHost> => {
  const body = name !== undefined ? { name } : {};
  const { data } = await client.post<ProxyHost>(`/proxy-hosts/${uuid}/duplicate`, body);
  return data;
};

/**
 * Tests connectivity to a backend host.
 * @param host - The hostname or IP address to test
 * @param port - The port number to test
 * @throws {AxiosError} If the connection test fails
 */
export const testProxyHostConnection = async (host: string, port: number): Promise<void> => {
  await client.post('/proxy-hosts/test', { forward_host: host, forward_port: port });
};

export interface BulkUpdateACLRequest {
  host_uuids: string[];
  access_list_id: number | null;
}

export interface BulkUpdateACLResponse {
  updated: number;
  errors: { uuid: string; error: string }[];
}

/**
 * Bulk updates access control list assignments for multiple proxy hosts.
 * @param hostUUIDs - Array of proxy host UUIDs to update
 * @param accessListID - The access list ID to assign, or null to remove
 * @returns Promise resolving to the bulk update result with success/error counts
 * @throws {AxiosError} If the request fails
 */
export const bulkUpdateACL = async (
  hostUUIDs: string[],
  accessListID: number | null
): Promise<BulkUpdateACLResponse> => {
  const { data } = await client.put<BulkUpdateACLResponse>('/proxy-hosts/bulk-update-acl', {
    host_uuids: hostUUIDs,
    access_list_id: accessListID,
  });
  return data;
};

export interface BulkUpdateSecurityHeadersRequest {
  host_uuids: string[];
  security_header_profile_id: string | null;
}

export interface BulkUpdateSecurityHeadersResponse {
  updated: number;
  errors: { uuid: string; error: string }[];
}

/**
 * Bulk updates security header profile assignments for multiple proxy hosts.
 * @param hostUUIDs - Array of proxy host UUIDs to update
 * @param securityHeaderProfileUuid - The UUID of the security header profile to assign, or null to remove
 * @returns Promise resolving to the bulk update result with success/error counts
 * @throws {AxiosError} If the request fails
 */
export const bulkUpdateSecurityHeaders = async (
  hostUUIDs: string[],
  securityHeaderProfileUuid: string | null
): Promise<BulkUpdateSecurityHeadersResponse> => {
  const { data } = await client.put<BulkUpdateSecurityHeadersResponse>(
    '/proxy-hosts/bulk-update-security-headers',
    {
      host_uuids: hostUUIDs,
      security_header_profile_id: securityHeaderProfileUuid,
    }
  );
  return data;
};

export interface BulkUpdateGroupRequest {
  host_uuids: string[]
  proxy_group_id: string | null
}

export interface BulkUpdateGroupResponse {
  updated: number
  errors: { uuid: string; error: string }[]
}

export const bulkUpdateGroup = async (
  hostUUIDs: string[],
  proxyGroupId: string | null,
): Promise<BulkUpdateGroupResponse> => {
  const { data } = await client.put<BulkUpdateGroupResponse>(
    '/proxy-hosts/bulk-update-group',
    { host_uuids: hostUUIDs, proxy_group_id: proxyGroupId },
  );
  return data;
};
