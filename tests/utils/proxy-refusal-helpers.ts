/**
 * Helpers for security E2E cases that send requests through the Caddy proxy hop and check refused responses
 * (403 from an access list, 429 from rate limiting).
 *
 * The proxy hop is reached on PLAYWRIGHT_CADDY_PROXY_PORT (default 80) with a Host header, so a case can target a
 * proxy host it created without DNS. The shared setup keeps proxy hosts, header profiles and country lists in one
 * place for the ACL, security headers and rate limit specs.
 */

import { expect, type APIRequestContext, type APIResponse } from '@playwright/test';
import { PROXY_HOSTS_PATH, withRateLimitRetry } from './security-settings-api';

const APP_BASE_URL = process.env.PLAYWRIGHT_BASE_URL || 'http://127.0.0.1:8080';
const ACCESS_LISTS_PATH = '/api/v1/access-lists';
const SECURITY_HEADER_PROFILES_PATH = '/api/v1/security/headers/profiles';

/**
 * Response headers that a profile created by createHeaderProfile() must produce.
 * Playwright lowercases response header names.
 */
export const PROFILE_HEADER_EXPECTATIONS = {
  'x-frame-options': 'DENY',
  'x-content-type-options': 'nosniff',
  'referrer-policy': 'no-referrer',
};

export interface HeaderProfile {
  uuid: string;
}

export interface ProxyHostOptions {
  domain: string;
  forwardPort: number;
  name: string;
  accessListUuid?: string;
  headerProfileUuid?: string;
}

/** Origin of the Caddy proxy hop, derived from the app URL the same way the route handling cases do. */
export function proxyOrigin(): string {
  const url = new URL(APP_BASE_URL);
  return `${url.protocol}//${url.hostname}:${process.env.PLAYWRIGHT_CADDY_PROXY_PORT || '80'}`;
}

/** Sends one request through the proxy hop with the given Host header. Refused statuses are returned, not thrown. */
export async function fetchThroughProxy(
  context: APIRequestContext,
  domain: string,
  path: string,
  method = 'GET'
): Promise<APIResponse> {
  return context.fetch(`${proxyOrigin()}${path}`, {
    method,
    headers: { Host: domain },
    data: method === 'POST' ? {} : undefined,
    failOnStatusCode: false,
    maxRedirects: 0,
  });
}

/**
 * Creates an allow-list that admits only the given countries. Returns its uuid.
 *
 * `exclude_local_network` is sent only when `excludeLocalNetwork` is given, so the server default applies otherwise.
 */
export async function createCountryAllowList(
  request: APIRequestContext,
  name: string,
  countryCodes = 'US',
  options: { excludeLocalNetwork?: boolean } = {}
): Promise<string> {
  const excludeField =
    options.excludeLocalNetwork === undefined ? {} : { exclude_local_network: options.excludeLocalNetwork };
  const response = await withRateLimitRetry(() =>
    request.post(ACCESS_LISTS_PATH, {
      data: { name, type: 'geo_whitelist', country_codes: countryCodes, enabled: true, ...excludeField },
    }),
  );
  expect(response.ok(), `create country allow list: ${response.status()}`).toBe(true);
  return (await response.json()).uuid;
}

/** Creates an IP block-list that refuses the single CIDR given. Returns its uuid. */
export async function createIpBlockList(request: APIRequestContext, name: string, cidr: string): Promise<string> {
  const response = await withRateLimitRetry(() =>
    request.post(ACCESS_LISTS_PATH, {
      data: {
        name,
        type: 'blacklist',
        ip_rules: JSON.stringify([{ cidr, description: name }]),
        enabled: true,
      },
    }),
  );
  expect(response.ok(), `create IP block-list ${name}: ${response.status()}`).toBe(true);
  return (await response.json()).uuid;
}

export async function deleteAccessList(request: APIRequestContext, uuid: string): Promise<void> {
  await withRateLimitRetry(() => request.delete(`${ACCESS_LISTS_PATH}/${uuid}`));
}

/** Creates a security header profile whose values match PROFILE_HEADER_EXPECTATIONS. */
export async function createHeaderProfile(request: APIRequestContext, name: string): Promise<HeaderProfile> {
  const response = await withRateLimitRetry(() =>
    request.post(SECURITY_HEADER_PROFILES_PATH, {
      data: {
        name,
        hsts_enabled: false,
        csp_enabled: false,
        x_frame_options: 'DENY',
        x_content_type_options: true,
        referrer_policy: 'no-referrer',
        xss_protection: false,
        cache_control_no_store: false,
      },
    }),
  );
  expect(response.ok(), `create header profile: ${response.status()}`).toBe(true);
  const { profile } = (await response.json()) as { profile: HeaderProfile };
  return { uuid: profile.uuid };
}

/**
 * Deletes a header profile by its uuid. The API answers no numeric id, so the uuid is the only address.
 * 404 is accepted because a case may already have deleted the profile through the UI; cleanup must not fail then.
 */
export async function deleteHeaderProfile(request: APIRequestContext, profile: HeaderProfile): Promise<void> {
  const response = await withRateLimitRetry(() =>
    request.delete(`${SECURITY_HEADER_PROFILES_PATH}/${profile.uuid}`),
  );
  expect([200, 404], `delete header profile ${profile.uuid}: ${response.status()}`).toContain(response.status());
}

/** Creates an enabled proxy host that forwards to a local port, optionally with an access list and header profile. */
export async function createProxyHost(request: APIRequestContext, options: ProxyHostOptions): Promise<string> {
  const response = await withRateLimitRetry(() =>
    request.post(PROXY_HOSTS_PATH, {
      data: {
        domain_names: options.domain,
        forward_host: '127.0.0.1',
        forward_port: options.forwardPort,
        forward_scheme: 'http',
        websocket_support: false,
        enabled: true,
        name: options.name,
        access_list_id: options.accessListUuid,
        security_header_profile_id: options.headerProfileUuid,
      },
    }),
  );
  expect(response.ok(), `create proxy host ${options.domain}: ${response.status()}`).toBe(true);
  const body = await response.json();
  return body.uuid ?? body.id;
}

/**
 * Turns the request filter off (`block_exploits: false`) on the proxy host whose `domain_names` lists the domain.
 * Cases that prove another stage (WAF, ACL, rate limit, auth) call this right after the host is saved, so a 403 from
 * the request filter cannot stand in for the stage under test. The update is partial, so only that flag is sent.
 */
export async function disableRequestFilter(request: APIRequestContext, domain: string): Promise<void> {
  const listResponse = await withRateLimitRetry(() => request.get(PROXY_HOSTS_PATH));
  expect(listResponse.ok(), `list proxy hosts: ${listResponse.status()}`).toBe(true);
  const hosts = (await listResponse.json()) as Array<{ uuid: string; domain_names: string }>;
  const match = hosts.find((host) => host.domain_names.split(',').includes(domain));
  if (!match) {
    throw new Error(`no proxy host lists ${domain}; create it before disabling the request filter`);
  }
  const response = await withRateLimitRetry(() =>
    request.put(`${PROXY_HOSTS_PATH}/${match.uuid}`, { data: { block_exploits: false } }),
  );
  expect(response.ok(), `disable request filter on ${domain}: ${response.status()}`).toBe(true);
}

export async function deleteProxyHost(request: APIRequestContext, uuid: string): Promise<void> {
  await withRateLimitRetry(() => request.delete(`${PROXY_HOSTS_PATH}/${uuid}`));
}

/**
 * Deletes the proxy host whose `domain_names` equals the given domain. A no-op when none matches.
 * A failed list request throws: cleanup must not report success when it could not look the host up.
 */
export async function deleteProxyHostByDomain(request: APIRequestContext, domain: string): Promise<void> {
  const listResponse = await withRateLimitRetry(() => request.get(PROXY_HOSTS_PATH));
  expect(listResponse.ok(), `list proxy hosts for cleanup: ${listResponse.status()}`).toBe(true);
  const hosts = (await listResponse.json()) as Array<{ uuid: string; domain_names: string }>;
  const match = hosts.find((host) => host.domain_names === domain);
  if (match) {
    await deleteProxyHost(request, match.uuid);
  }
}
