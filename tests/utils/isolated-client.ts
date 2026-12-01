/**
 * Per-client isolation helpers for API throttle specs.
 *
 * Sign-in and password re-check budgets are keyed on the client address that
 * the trusted proxy resolves from X-Forwarded-For. Specs that need their own
 * budget present a random address from the benchmarking range, and call
 * `requireIsolatableStack` first so they skip on stacks that cannot isolate
 * clients instead of failing.
 */

import { randomInt } from 'crypto';
import {
  test,
  request as playwrightRequest,
  type APIRequestContext,
  type APIResponse,
} from '@playwright/test';
import { STORAGE_STATE } from '../constants';

export const LOGIN_PROTECTION_PATH = '/api/v1/security/login-protection';
export const PLAYWRIGHT_COMPOSE_FILES =
  '.docker/compose/docker-compose.playwright-local.yml / docker-compose.playwright-ci.yml';
const DEFAULT_FLOOD_BATCH_SIZE = 25;

/** Result of a flood: statuses seen, and the first 429 if one arrived. */
export interface ExhaustResult {
  /** Statuses of every response received before (and including) the first 429. */
  statuses: number[];
  /** The first 429 response, or null if the cap was reached without one. */
  throttled: APIResponse | null;
}

/**
 * Send concurrent batches of requests until the first 429, capped at `cap`
 * attempts. Each batch is awaited in full so every answer is recorded.
 */
export async function floodUntilThrottled(
  send: () => Promise<APIResponse>,
  cap: number,
  batchSize: number = DEFAULT_FLOOD_BATCH_SIZE
): Promise<ExhaustResult> {
  const statuses: number[] = [];
  for (let sent = 0; sent < cap; sent += batchSize) {
    const batch = await Promise.all(Array.from({ length: batchSize }, () => send()));
    const throttled = batch.find((response) => response.status() === 429) ?? null;
    statuses.push(...batch.map((response) => response.status()));
    if (throttled) {
      return { statuses, throttled };
    }
  }
  return { statuses, throttled: null };
}

/** Shape of GET /api/v1/security/login-protection. */
export interface LoginProtectionStatus {
  enabled: boolean;
  login: { requests: number; window_seconds: number };
  session: { requests: number; window_seconds: number };
  trusted_proxy_count: number;
  caller_client_key: string;
  caller_client_scope: string;
  untrusted_forwarded_headers: {
    local: UntrustedForwardedRecord;
    public: UntrustedForwardedRecord;
  };
}

export interface UntrustedForwardedRecord {
  count: number;
  last_seen: string | null;
  last_peer: string;
  last_peer_scope: string;
}

/**
 * A random address in 198.18.0.0/15 (RFC 2544 benchmarking range), so each
 * test gets its own throttle bucket that no real client can share.
 */
export function isolatedClientIp(): string {
  return `198.${randomInt(18, 20)}.${randomInt(0, 256)}.${randomInt(1, 255)}`;
}

/** A request context with no session, optionally presenting a forwarded client address. */
export async function anonymousContext(baseURL: string, clientIp?: string): Promise<APIRequestContext> {
  return playwrightRequest.newContext({
    baseURL,
    storageState: { cookies: [], origins: [] },
    extraHTTPHeaders: {
      Accept: 'application/json',
      ...(clientIp ? { 'X-Forwarded-For': clientIp } : {}),
    },
  });
}

/** A request context carrying the admin session cookie from auth.setup.ts, optionally with a forwarded address. */
export async function adminContext(baseURL: string, clientIp?: string): Promise<APIRequestContext> {
  return playwrightRequest.newContext({
    baseURL,
    storageState: STORAGE_STATE,
    extraHTTPHeaders: {
      Accept: 'application/json',
      ...(clientIp ? { 'X-Forwarded-For': clientIp } : {}),
    },
  });
}

/**
 * Effectiveness probe: skip unless the stack under test has login protection
 * on, a fast enough refill for E2E, and honors X-Forwarded-For end to end.
 * Returns the reported status so callers can size their floods from the budgets.
 */
export async function requireIsolatableStack(baseURL: string): Promise<LoginProtectionStatus> {
  const probeIp = isolatedClientIp();
  const ctx = await adminContext(baseURL, probeIp);
  try {
    const response = await ctx.get(LOGIN_PROTECTION_PATH);
    const status = response.ok() ? ((await response.json()) as LoginProtectionStatus) : null;
    const isolatable =
      status !== null &&
      status.enabled &&
      status.login.window_seconds > 0 &&
      status.login.requests / status.login.window_seconds >= 1 &&
      status.caller_client_key === probeIp;

    test.skip(
      !isolatable,
      `Login protection is not isolatable on this stack (GET ${LOGIN_PROTECTION_PATH} → ` +
        `${response.status()}). Configure the E2E auth budgets and trusted proxies in ${PLAYWRIGHT_COMPOSE_FILES}.`
    );
    return status as LoginProtectionStatus;
  } finally {
    await ctx.dispose();
  }
}
