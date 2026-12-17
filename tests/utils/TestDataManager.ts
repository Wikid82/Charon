/**
 * TestDataManager - Manages test data with namespace isolation and automatic cleanup
 *
 * This utility provides:
 * - Unique namespace per test to avoid conflicts in parallel execution
 * - Resource tracking for automatic cleanup
 * - Cleanup in reverse order (newest first) to respect FK constraints
 *
 * @example
 * ```typescript
 * let testData: TestDataManager;
 *
 * test.beforeEach(async ({ request }, testInfo) => {
 *   testData = new TestDataManager(request, testInfo.title);
 * });
 *
 * test.afterEach(async () => {
 *   await testData.cleanup();
 * });
 *
 * test('example', async () => {
 *   const { id, domain } = await testData.createProxyHost({
 *     domain: 'app.example.com',
 *     forwardHost: '192.168.1.100',
 *     forwardPort: 3000
 *   });
 * });
 * ```
 */

import { APIRequestContext, type APIResponse, request as playwrightRequest } from '@playwright/test';
import * as crypto from 'crypto';
import { sendLoginHonoringThrottle } from './login-throttle';

const SQLITE_FULL_PATTERN = {
  fullText: 'database or disk is full',
  sqliteCode: 'sqlite_full',
  errno13: '(13)',
} as const;

let sqliteInfraFailureMessage: string | null = null;

function isSqliteFullFailure(message: string): boolean {
  const normalized = message.toLowerCase();
  const hasDbFullText = normalized.includes(SQLITE_FULL_PATTERN.fullText);
  const hasSqliteCode = normalized.includes(SQLITE_FULL_PATTERN.sqliteCode);
  const hasErrno13InSqliteContext =
    normalized.includes(SQLITE_FULL_PATTERN.errno13) && normalized.includes('sqlite');
  return hasDbFullText || hasSqliteCode || hasErrno13InSqliteContext;
}

function buildSqliteFullInfrastructureError(context: string, details: string): Error {
  const error = new Error(
    `[INFRASTRUCTURE][SQLITE_FULL] ${context}\n` +
    `Detected SQLite storage exhaustion while running Playwright test setup.\n` +
    `Root cause indicators matched: "database or disk is full" | "SQLITE_FULL" | "(13)" in SQLite context.\n` +
    `Action required:\n` +
    `1. Free disk space on the test runner and ensure the SQLite volume is writable.\n` +
    `2. Rebuild/restart the E2E test container to reset state.\n` +
    `3. Re-run the failed shard after infrastructure recovery.\n` +
    `Original error: ${details}`
  );
  error.name = 'InfrastructureSQLiteFullError';
  return error;
}

/**
 * Represents a managed resource created during tests
 */
export interface ManagedResource {
  /** Unique identifier of the resource */
  id: string;
  /** Type of resource for cleanup routing */
  type: 'proxy-host' | 'certificate' | 'access-list' | 'dns-provider' | 'user';
  /** Namespace that owns this resource */
  namespace: string;
  /** When the resource was created (for ordering cleanup) */
  createdAt: Date;
}

/**
 * Cleanup order: lower ranks are deleted first. A host must go before the
 * DNS provider, certificate, access list or user it references.
 */
const CLEANUP_RANK: Record<ManagedResource['type'], number> = {
  'proxy-host': 0,
  certificate: 1,
  'access-list': 2,
  'dns-provider': 3,
  user: 4,
};

/**
 * Data required to create a proxy host
 */
export interface ProxyHostData {
  domain: string;
  forwardHost: string;
  forwardPort: number;
  name?: string;
  scheme?: 'http' | 'https';
  websocketSupport?: boolean;
  /**
   * Optional path prefix (for example `/deploy`) that limits the host to that path. Omit it for a
   * host-only proxy host. The prefix is sent as-is; the domain is not namespaced.
   */
  pathPrefix?: string;
  /**
   * Optional custom locations, each routing one path prefix on the host to its own upstream. Sent as snake_case
   * fields; `forwardScheme` defaults to `http` on the server when omitted.
   */
  locations?: ProxyHostLocationData[];
}

/**
 * One custom location of a proxy host (see `ProxyHostData.locations`)
 */
export interface ProxyHostLocationData {
  path: string;
  forwardHost: string;
  forwardPort: number;
  forwardScheme?: 'http' | 'https';
}

/**
 * Data required to create an access list
 */
export interface AccessListData {
  name: string;
  /** Access list type - determines allow/deny behavior */
  type: 'whitelist' | 'blacklist' | 'geo_whitelist' | 'geo_blacklist';
  /** Optional description */
  description?: string;
  /** IP/CIDR rules for whitelist/blacklist types */
  ipRules?: Array<{ cidr: string; description?: string }>;
  /** Comma-separated country codes for geo types */
  countryCodes?: string;
  /** Restrict to local RFC1918 networks */
  localNetworkOnly?: boolean;
  /** Whether the access list is enabled */
  enabled?: boolean;
}

/**
 * Data required to create a certificate
 */
export interface CertificateData {
  domains: string[];
  type: 'letsencrypt' | 'custom';
  privateKey?: string;
  certificate?: string;
}

/**
 * Data required to create a DNS provider
 */
export interface DNSProviderData {
  /** Provider type identifier from backend registry */
  providerType: 'manual' | 'cloudflare' | 'route53' | 'webhook' | 'rfc2136' | string;
  /** Display name for the provider */
  name: string;
  /** Provider-specific credentials */
  credentials: Record<string, string>;
  /** Propagation timeout in seconds */
  propagationTimeout?: number;
  /** Polling interval in seconds */
  pollingInterval?: number;
  /** Whether this is the default provider */
  isDefault?: boolean;
}

/**
 * Roles accepted by the backend (models.UserRole): admin, user, passthrough.
 */
export type UserRole = 'admin' | 'user' | 'passthrough';

/**
 * Data required to create a user
 */
export interface UserData {
  name: string;
  email: string;
  password: string;
  role: UserRole;
}

/**
 * Result of creating a proxy host
 */
export interface ProxyHostResult {
  id: string;
  domain: string;
}

/**
 * Result of creating an access list
 */
export interface AccessListResult {
  id: string;
  name: string;
}

/**
 * Result of creating a certificate
 */
export interface CertificateResult {
  id: string;
  domains: string[];
}

/**
 * Result of creating a DNS provider
 */
export interface DNSProviderResult {
  id: string;
  name: string;
}

/**
 * Result of creating a user
 */
export interface UserResult {
  id: string;
  email: string;
  token: string;
}

/**
 * Manages test data lifecycle with namespace isolation
 */
export class TestDataManager {
  private resources: ManagedResource[] = [];
  private namespace: string;
  private request: APIRequestContext;
  private baseURLPromise: Promise<string> | null = null;
  private authBearerToken: string | null;

  /**
   * Creates a new TestDataManager instance
   * @param request - Playwright API request context
   * @param testName - Optional test name for namespace generation
   */
  constructor(request: APIRequestContext, testName?: string, authBearerToken?: string) {
    this.request = request;
    this.authBearerToken = authBearerToken ?? null;
    // Create unique namespace per test to avoid conflicts
    this.namespace = testName
      ? `test-${this.sanitize(testName)}-${Date.now()}`
      : `test-${crypto.randomUUID()}`;
  }

  private buildRequestHeaders(
    extra: Record<string, string> = {}
  ): Record<string, string> | undefined {
    const headers = {
      ...extra,
    };

    if (this.authBearerToken) {
      headers.Authorization = `Bearer ${this.authBearerToken}`;
    }

    return Object.keys(headers).length > 0 ? headers : undefined;
  }

  private async getBaseURL(): Promise<string> {
    if (this.baseURLPromise) {
      return await this.baseURLPromise;
    }

    this.baseURLPromise = (async () => {
      const envBaseURL = process.env.PLAYWRIGHT_BASE_URL;
      if (envBaseURL) {
        try {
          return new URL(envBaseURL).origin;
        } catch {
          return envBaseURL;
        }
      }

      try {
        const response = await this.request.get('/api/v1/health');
        return new URL(response.url()).origin;
      } catch {
        // Default matches playwright.config.js non-coverage baseURL
        return 'http://127.0.0.1:8080';
      }
    })();

    return await this.baseURLPromise;
  }

  /**
   * Sanitizes a test name for use in identifiers
   * Keeps it short to avoid overly long domain names
   */
  private sanitize(name: string): string {
    return name
      .toLowerCase()
      .replace(/[^a-z0-9]/g, '-')
      .replace(/-+/g, '-')  // Collapse multiple dashes
      .substring(0, 15);  // Keep short to avoid long domains
  }

  private async postWithRetry(
    url: string,
    data: Record<string, unknown>,
    options: {
      maxAttempts?: number;
      baseDelayMs?: number;
      retryStatuses?: number[];
    } = {}
  ): Promise<APIResponse> {
    const maxAttempts = options.maxAttempts ?? 4;
    const baseDelayMs = options.baseDelayMs ?? 300;
    const retryStatuses = options.retryStatuses ?? [429];

    for (let attempt = 1; attempt <= maxAttempts; attempt += 1) {
      const response = await this.request.post(url, {
        data,
        headers: this.buildRequestHeaders(),
      });
      if (!retryStatuses.includes(response.status()) || attempt === maxAttempts) {
        return response;
      }

      const retryAfterHeader = response.headers()['retry-after'];
      const retryAfterSeconds = retryAfterHeader ? Number(retryAfterHeader) : Number.NaN;
      const backoffMs = Number.isFinite(retryAfterSeconds)
        ? retryAfterSeconds * 1000
        : Math.round(baseDelayMs * Math.pow(2, attempt - 1));

      await new Promise((resolve) => setTimeout(resolve, backoffMs));
    }

    return this.request.post(url, {
      data,
      headers: this.buildRequestHeaders(),
    });
  }

  private async deleteWithRetry(
    url: string,
    options: {
      maxAttempts?: number;
      baseDelayMs?: number;
      retryStatuses?: number[];
    } = {}
  ): Promise<APIResponse> {
    const maxAttempts = options.maxAttempts ?? 4;
    const baseDelayMs = options.baseDelayMs ?? 300;
    const retryStatuses = options.retryStatuses ?? [429];

    for (let attempt = 1; attempt <= maxAttempts; attempt += 1) {
      const response = await this.request.delete(url, {
        headers: this.buildRequestHeaders(),
      });
      if (!retryStatuses.includes(response.status()) || attempt === maxAttempts) {
        return response;
      }

      const retryAfterHeader = response.headers()['retry-after'];
      const retryAfterSeconds = retryAfterHeader ? Number(retryAfterHeader) : Number.NaN;
      const backoffMs = Number.isFinite(retryAfterSeconds)
        ? retryAfterSeconds * 1000
        : Math.round(baseDelayMs * Math.pow(2, attempt - 1));

      await new Promise((resolve) => setTimeout(resolve, backoffMs));
    }

    return this.request.delete(url, {
      headers: this.buildRequestHeaders(),
    });
  }

  /**
   * Create a proxy host with automatic cleanup tracking
   * @param data - Proxy host configuration
   * @returns Created proxy host details
   */
  async createProxyHost(data: ProxyHostData): Promise<ProxyHostResult> {
    // Domain already contains uniqueness from generateDomain() in fixtures
    // Only add namespace prefix for test identification/cleanup purposes
    const namespacedDomain = `${this.namespace}.${data.domain}`;

    // Build payload matching backend ProxyHost model field names
    const payload: Record<string, unknown> = {
      domain_names: namespacedDomain,  // API expects domain_names, not domain
      forward_host: data.forwardHost,
      forward_port: data.forwardPort,
      forward_scheme: data.scheme ?? 'http',
      websocket_support: data.websocketSupport ?? false,
      enabled: true,
    };

    // Include name if provided (required for UI edits)
    if (data.name) {
      payload.name = data.name;
    }

    // Include the path prefix only when provided, so host-only creation sends the same payload as before
    if (data.pathPrefix !== undefined) {
      payload.path_prefix = data.pathPrefix;
    }

    // Include custom locations only when provided, so host-only creation keeps the same payload
    if (data.locations !== undefined) {
      payload.locations = data.locations.map((location) => ({
        path: location.path,
        forward_host: location.forwardHost,
        forward_port: location.forwardPort,
        forward_scheme: location.forwardScheme ?? 'http',
      }));
    }

    try {
      // Add explicit timeout with descriptive error for debugging
      const response = await this.request.post('/api/v1/proxy-hosts', {
        data: payload,
        timeout: 30000, // 30s timeout
        headers: this.buildRequestHeaders(),
      });

      if (!response.ok()) {
        throw new Error(`Failed to create proxy host: ${await response.text()}`);
      }

      const result = await response.json();
      this.resources.push({
        id: result.uuid || result.id,
        type: 'proxy-host',
        namespace: this.namespace,
        createdAt: new Date(),
      });

      return { id: result.uuid || result.id, domain: namespacedDomain };
    } catch (error) {
      // Provide descriptive error for timeout debugging
      if (error instanceof Error && error.message.includes('timeout')) {
        throw new Error(
          `Timeout creating proxy host for ${namespacedDomain} after 30s. ` +
          `This may indicate API bottleneck or feature flag polling overhead.`,
          { cause: error }
        );
      }
      throw error;
    }
  }

  /**
   * Create an access list with automatic cleanup tracking
   * @param data - Access list configuration
   * @returns Created access list details
   */
  async createAccessList(data: AccessListData): Promise<AccessListResult> {
    const namespacedName = `${this.namespace}-${data.name}`;

    // Build payload matching backend AccessList model
    const payload: Record<string, unknown> = {
      name: namespacedName,
      type: data.type,
      description: data.description ?? '',
      enabled: data.enabled ?? true,
      local_network_only: data.localNetworkOnly ?? false,
    };

    // Convert ipRules array to JSON string for ip_rules field
    if (data.ipRules && data.ipRules.length > 0) {
      payload.ip_rules = JSON.stringify(data.ipRules);
    }

    // Add country codes for geo types
    if (data.countryCodes) {
      payload.country_codes = data.countryCodes;
    }

    const response = await this.postWithRetry('/api/v1/access-lists', payload, {
      maxAttempts: 4,
      baseDelayMs: 300,
      retryStatuses: [429],
    });

    if (!response.ok()) {
      throw new Error(`Failed to create access list: ${await response.text()}`);
    }

    const result = await response.json();
    this.resources.push({
      id: result.id?.toString() ?? result.uuid,
      type: 'access-list',
      namespace: this.namespace,
      createdAt: new Date(),
    });

    return { id: result.id?.toString() ?? result.uuid, name: namespacedName };
  }

  /**
   * Create a certificate with automatic cleanup tracking
   * @param data - Certificate configuration
   * @returns Created certificate details
   */
  async createCertificate(data: CertificateData): Promise<CertificateResult> {
    const namespacedDomains = data.domains.map((d) => `${this.namespace}.${d}`);
    const namespaced = {
      ...data,
      domains: namespacedDomains,
    };

    const response = await this.request.post('/api/v1/certificates', {
      data: namespaced,
      headers: this.buildRequestHeaders(),
    });

    if (!response.ok()) {
      throw new Error(`Failed to create certificate: ${await response.text()}`);
    }

    const result = await response.json();
    this.resources.push({
      id: result.id,
      type: 'certificate',
      namespace: this.namespace,
      createdAt: new Date(),
    });

    return { id: result.id, domains: namespacedDomains };
  }

  /**
   * Create a DNS provider with automatic cleanup tracking
   * @param data - DNS provider configuration
   * @returns Created DNS provider details
   */
  async createDNSProvider(data: DNSProviderData): Promise<DNSProviderResult> {
    const namespacedName = `${this.namespace}-${data.name}`;

    // Build payload matching backend CreateDNSProviderRequest struct
    const payload: Record<string, unknown> = {
      name: namespacedName,
      provider_type: data.providerType,
      credentials: data.credentials,
    };

    // Add optional fields if provided
    if (data.propagationTimeout !== undefined) {
      payload.propagation_timeout = data.propagationTimeout;
    }
    if (data.pollingInterval !== undefined) {
      payload.polling_interval = data.pollingInterval;
    }
    if (data.isDefault !== undefined) {
      payload.is_default = data.isDefault;
    }

    const response = await this.request.post('/api/v1/dns-providers', {
      data: payload,
      headers: this.buildRequestHeaders(),
    });

    if (!response.ok()) {
      throw new Error(`Failed to create DNS provider: ${await response.text()}`);
    }

    const result = await response.json();

    // DNS provider IDs must be numeric (backend uses strconv.ParseUint)
    const id = result.id;
    if (id !== undefined && typeof id !== 'number') {
      console.warn(`DNS provider returned non-numeric ID: ${id} (type: ${typeof id}), using as-is`);
    }
    const resourceId = String(id ?? result.uuid);

    this.resources.push({
      id: resourceId,
      type: 'dns-provider',
      namespace: this.namespace,
      createdAt: new Date(),
    });

    return { id: resourceId, name: namespacedName };
  }

  /**
   * Create a test user with automatic cleanup tracking
   * @param data - User configuration
   * @param options.useNamespace - Namespace the email to avoid cross-test collisions (default: true)
   * @param options.suppressChangelog - Opt the new user out of the "What's
   *   New" changelog modal immediately after creation (default: true). The
   *   modal is a blocking dialog (see `WhatsNewModal.tsx`) that every fresh
   *   test user is otherwise eligible to see (`last_seen_version` defaults
   *   to `""`), which stalls unrelated UI interactions across the whole
   *   suite once the E2E image embeds real changelog data (see
   *   `tests/fixtures/changelog-fixture.json` injection in CI). Pass
   *   `false` only for specs that deliberately test the modal itself
   *   (`tests/settings/whats-new-changelog.spec.ts`'s `regularUser`).
   * @returns Created user details including auth token
   */
  async createUser(
    data: UserData,
    options: { useNamespace?: boolean; suppressChangelog?: boolean } = {}
  ): Promise<UserResult> {
    if (sqliteInfraFailureMessage) {
      throw new Error(sqliteInfraFailureMessage);
    }

    const useNamespace = options.useNamespace !== false;
    const suppressChangelog = options.suppressChangelog !== false;
    const namespacedEmail = useNamespace ? `${this.namespace}+${data.email}` : data.email;
    const namespaced = {
      name: data.name,
      email: namespacedEmail,
      password: data.password,
      role: data.role,
    };

    let response: APIResponse;
    try {
      response = await this.postWithRetry('/api/v1/users', namespaced, {
        maxAttempts: 4,
        baseDelayMs: 300,
        retryStatuses: [429],
      });
    } catch (error) {
      const rawMessage = error instanceof Error ? error.message : String(error);
      if (isSqliteFullFailure(rawMessage)) {
        const infraError = buildSqliteFullInfrastructureError(
          'Failed to create user in TestDataManager.createUser()',
          rawMessage
        );
        sqliteInfraFailureMessage = infraError.message;
        throw infraError;
      }
      throw error;
    }

    if (!response.ok()) {
      const responseText = await response.text();
      if (isSqliteFullFailure(responseText)) {
        const infraError = buildSqliteFullInfrastructureError(
          'Failed to create user in TestDataManager.createUser()',
          responseText
        );
        sqliteInfraFailureMessage = infraError.message;
        throw infraError;
      }
      throw new Error(`Failed to create user: ${responseText}`);
    }

    const result = await response.json();
    this.resources.push({
      id: result.id,
      type: 'user',
      namespace: this.namespace,
      createdAt: new Date(),
    });

    // Automatically log in the user and return token.
    //
    // IMPORTANT: Do NOT log in using the manager's request context.
    // The request context is expected to remain admin-authenticated so later
    // operations (and automatic cleanup) can delete resources regardless of
    // the created user's role.
    const loginContext = await playwrightRequest.newContext({
      baseURL: await this.getBaseURL(),
      extraHTTPHeaders: {
        Accept: 'application/json',
        'Content-Type': 'application/json',
      },
    });

    try {
      // Retry on 401 with backoff: the POST /api/v1/users call just above
      // has already returned successfully, but this fresh, unauthenticated
      // `loginContext` can occasionally still race the just-created user row
      // becoming visible to a login query (same eventual-consistency race
      // documented on postLoginWithRetry in tests/fixtures/auth-fixtures.ts).
      // Without this retry, a 401 here causes createUser() to silently skip
      // the changelog-suppression ack below (token stays ''), which lets the
      // blocking "What's New" modal appear unexpectedly for what call sites
      // assume is a fully-suppressed fixture user.
      //
      // A 429 (sign-in throttled) is waited out once via Retry-After; if it
      // persists, sendLoginHonoringThrottle throws so an exhausted budget
      // fails loudly rather than returning an empty token.
      const postLogin = () =>
        sendLoginHonoringThrottle(() =>
          loginContext.post('/api/v1/auth/login', {
            data: { email: namespacedEmail, password: data.password },
          })
        );
      let loginResponse = await postLogin();
      for (let attempt = 1; loginResponse.status() === 401 && attempt < 4; attempt += 1) {
        await new Promise((resolve) => setTimeout(resolve, Math.round(250 * Math.pow(2, attempt - 1))));
        loginResponse = await postLogin();
      }

      if (!loginResponse.ok()) {
        // User created but login failed (other than a persistent 429) - still return user info
        console.warn(`User created but login failed: ${await loginResponse.text()}`);
        return { id: result.id, email: namespacedEmail, token: '' };
      }

      const { token } = await loginResponse.json();

      if (suppressChangelog && token) {
        // Best-effort: use the existing self-service ack endpoint to opt
        // this user out of the changelog modal forever, rather than
        // seeding the DB directly. A failure here must not fail user
        // creation — worst case the modal appears for this test user.
        try {
          const ackResponse = await loginContext.post('/api/v1/changelog/ack', {
            headers: { Authorization: `Bearer ${token}` },
            data: { action: 'dismiss_permanent', opt_out: true },
          });
          if (!ackResponse.ok()) {
            console.warn(
              `Failed to suppress changelog modal for ${namespacedEmail}: ${ackResponse.status()}`
            );
          }
        } catch (error) {
          console.warn(`Failed to suppress changelog modal for ${namespacedEmail}:`, error);
        }
      }

      return { id: result.id, email: namespacedEmail, token };
    } finally {
      await loginContext.dispose();
    }
  }

  /**
   * Clean up all resources in reverse order (respects FK constraints)
   * Resources are deleted newest-first to handle dependencies
   */
  async cleanup(): Promise<void> {
    // Referencing rows go first: hosts hold DNS provider, certificate, access
    // list and user references, so they must be deleted before those parents.
    // Creation time (newest first) breaks ties within a type.
    const sortedResources = [...this.resources].sort(
      (a, b) =>
        CLEANUP_RANK[a.type] - CLEANUP_RANK[b.type] ||
        b.createdAt.getTime() - a.createdAt.getTime()
    );

    const errors: Error[] = [];

    for (const resource of sortedResources) {
      try {
        await this.deleteResource(resource);
      } catch (error) {
        errors.push(error as Error);
        console.error(`Failed to cleanup ${resource.type}:${resource.id}:`, error);
      }
    }

    this.resources = [];

    if (errors.length > 0) {
      console.warn(`Cleanup completed with ${errors.length} errors`);
    }
  }

  /**
   * Delete a single managed resource
   */
  private async deleteResource(resource: ManagedResource): Promise<void> {
    const endpoints: Record<ManagedResource['type'], string> = {
      'proxy-host': `/api/v1/proxy-hosts/${resource.id}`,
      certificate: `/api/v1/certificates/${resource.id}`,
      'access-list': `/api/v1/access-lists/${resource.id}`,
      'dns-provider': `/api/v1/dns-providers/${resource.id}`,
      user: `/api/v1/users/${resource.id}`,
    };

    const endpoint = endpoints[resource.type];
    const response = await this.deleteWithRetry(endpoint, {
      maxAttempts: 4,
      baseDelayMs: 300,
      retryStatuses: [429],
    });

    // 404 is acceptable - resource may have been deleted by another test
    if (!response.ok() && response.status() !== 404) {
      const errorText = await response.text();
      // Skip "Cannot delete your own account" errors - the test user is logged in
      // and will be cleaned up when the auth session ends or by admin cleanup
      if (resource.type === 'user' && errorText.includes('Cannot delete your own account')) {
        return; // Silently skip - this is expected for the authenticated test user
      }
      throw new Error(`Failed to delete ${resource.type}: ${errorText}`);
    }
  }

  /**
   * Get all resources created in this namespace
   * @returns Copy of the resources array
   */
  getResources(): ManagedResource[] {
    return [...this.resources];
  }

  /**
   * Get namespace identifier
   * @returns The unique namespace for this test
   */
  getNamespace(): string {
    return this.namespace;
  }

  /**
   * Assert that ACL and rate limiting are disabled before proceeding with ACL-dependent operations.
   * Fails fast with actionable error if security is still enabled.
   * Use this before tests that create/modify resources (proxy hosts, certificates, etc.)
   * to prevent 403 errors from security modules.
   *
   * @throws Error if ACL or rate limiting is enabled
   */
  async assertSecurityDisabled(): Promise<void> {
    try {
      const response = await this.request.get('/api/v1/security/config', { timeout: 3000 });
      if (!response.ok()) {
        // Endpoint might not exist or requires different auth - skip check
        return;
      }

      const config = await response.json();
      const aclEnabled = config.acl?.enabled === true;
      const rateLimitEnabled = config.rateLimit?.enabled === true;

      if (aclEnabled || rateLimitEnabled) {
        throw new Error(
          `\n❌ SECURITY MODULES ARE ENABLED - OPERATION WILL FAIL\n` +
          `   ACL: ${aclEnabled}, Rate Limiting: ${rateLimitEnabled}\n` +
          `   Cannot proceed with resource creation.\n` +
          `   Check: global-setup.ts emergency reset completed successfully\n`
        );
      }
    } catch (error) {
      // Re-throw if it's our security error
      if (error instanceof Error && error.message.includes('SECURITY MODULES ARE ENABLED')) {
        throw error;
      }
      // Otherwise, skip check (endpoint might not exist in this environment)
    }
  }

  /**
   * Force cleanup all test-created resources by pattern matching.
   * This is a nuclear option for cleaning up orphaned test data from previous runs.
   * Use sparingly - prefer the regular cleanup() method.
   *
   * @param request - Playwright API request context
   * @returns Object with counts of deleted resources
   */
  static async forceCleanupAll(request: APIRequestContext): Promise<{
    proxyHosts: number;
    redirectionHosts: number;
    accessLists: number;
    dnsProviders: number;
    certificates: number;
  }> {
    const results = {
      proxyHosts: 0,
      redirectionHosts: 0,
      accessLists: 0,
      dnsProviders: 0,
      certificates: 0,
    };

    // Pattern to match test-created resources (namespace starts with 'test-')
    const testPattern = /^test-/;

    try {
      // Clean up proxy and redirection hosts first: both reference DNS
      // providers, which are deleted further down. The API field is
      // `domain_names` (comma-separated), not `domain`.
      const hostEndpoints: Array<{ list: string; delete: string; counter: 'proxyHosts' | 'redirectionHosts' }> = [
        { list: '/api/v1/proxy-hosts', delete: '/api/v1/proxy-hosts', counter: 'proxyHosts' },
        { list: '/api/v1/redirection-hosts', delete: '/api/v1/redirection-hosts', counter: 'redirectionHosts' },
      ];
      for (const endpoint of hostEndpoints) {
        const hostsResponse = await request.get(endpoint.list);
        if (!hostsResponse.ok()) {
          continue;
        }
        const hosts = await hostsResponse.json();
        for (const host of hosts) {
          if (typeof host.domain_names === 'string' && testPattern.test(host.domain_names)) {
            const deleteResponse = await request.delete(`${endpoint.delete}/${host.uuid || host.id}`);
            if (deleteResponse.ok() || deleteResponse.status() === 404) {
              results[endpoint.counter]++;
            }
          }
        }
      }

      // Clean up access lists
      const aclResponse = await request.get('/api/v1/access-lists');
      if (aclResponse.ok()) {
        const acls = await aclResponse.json();
        for (const acl of acls) {
          if (acl.name && testPattern.test(acl.name)) {
            const deleteResponse = await request.delete(`/api/v1/access-lists/${acl.id}`);
            if (deleteResponse.ok() || deleteResponse.status() === 404) {
              results.accessLists++;
            }
          }
        }
      }

      // Clean up DNS providers
      const dnsResponse = await request.get('/api/v1/dns-providers');
      if (dnsResponse.ok()) {
        const providers = await dnsResponse.json();
        for (const provider of providers) {
          if (provider.name && testPattern.test(provider.name)) {
            const deleteResponse = await request.delete(`/api/v1/dns-providers/${provider.id}`);
            if (deleteResponse.ok() || deleteResponse.status() === 404) {
              results.dnsProviders++;
            }
          }
        }
      }

      // Clean up certificates
      const certResponse = await request.get('/api/v1/certificates');
      if (certResponse.ok()) {
        const certs = await certResponse.json();
        for (const cert of certs) {
          // Check if any domain matches test pattern
          const domains = cert.domains || [];
          const isTestCert = domains.some((d: string) => testPattern.test(d));
          if (isTestCert) {
            const deleteResponse = await request.delete(`/api/v1/certificates/${cert.id}`);
            if (deleteResponse.ok() || deleteResponse.status() === 404) {
              results.certificates++;
            }
          }
        }
      }
    } catch (error) {
      console.error('Error during force cleanup:', error);
    }

    console.log(`Force cleanup completed: ${JSON.stringify(results)}`);
    return results;
  }
}
