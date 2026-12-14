import { test, expect, APIRequestContext } from '@playwright/test';
import { EMERGENCY_TOKEN } from '../fixtures/security';
import {
  RUNNER_WHITELIST,
  WAF_ENABLE_PATH,
  createRuleSet,
  enableModule,
  callEmergencyEndpoint,
  getSecurityStatus,
  saveConfig,
  getConfigRow,
  useEligibleProxyHost,
  useSecurityStateRestore,
} from '../utils/security-settings-api';
import {
  createEnabledAllowList,
  putManagementAccess,
  readManagementAccessUuids,
} from '../utils/management-access-api';
import { deleteAccessList } from '../utils/proxy-refusal-helpers';

type SettingsMap = Record<string, string>;

const STAGE_A_LIMITS = {
  enabled: true,
  requests: 120,
  window: 60,
  burst: 20,
};

const STAGE_B_LIMITS = {
  enabled: true,
  requests: 3,
  window: 10,
  burst: 1,
};

const DEFAULT_LIMITS = {
  enabled: false,
  requests: 100,
  window: 60,
  burst: 20,
};

function parseSettingValue(value: unknown): string | number | boolean | undefined {
  if (value === null || value === undefined) {
    return undefined;
  }

  if (typeof value === 'boolean' || typeof value === 'number') {
    return value;
  }

  if (typeof value === 'string') {
    const trimmed = value.trim();
    const lowered = trimmed.toLowerCase();

    if (lowered === 'true' || lowered === 'false') {
      return lowered === 'true';
    }

    if (/^-?\d+$/.test(trimmed)) {
      return Number(trimmed);
    }

    return trimmed;
  }

  return String(value);
}

function coerceBoolean(value: unknown, fallback: boolean): boolean {
  const parsed = parseSettingValue(value);
  return typeof parsed === 'boolean' ? parsed : fallback;
}

function coerceNumber(value: unknown, fallback: number): number {
  const parsed = parseSettingValue(value);
  return typeof parsed === 'number' ? parsed : fallback;
}

function settingsMatch(settings: SettingsMap, expected: typeof STAGE_A_LIMITS): boolean {
  return (
    parseSettingValue(settings['security.rate_limit.enabled']) === expected.enabled &&
    parseSettingValue(settings['security.rate_limit.requests']) === expected.requests &&
    parseSettingValue(settings['security.rate_limit.window']) === expected.window &&
    parseSettingValue(settings['security.rate_limit.burst']) === expected.burst
  );
}

async function fetchSettings(token: string, request: APIRequestContext): Promise<SettingsMap> {
  const response = await request.get('/api/v1/settings', {
    headers: {
      Authorization: `Bearer ${token}`,
    },
  });

  expect(response.ok()).toBeTruthy();
  return response.json();
}

async function patchRateLimit(
  token: string,
  request: APIRequestContext,
  limits: typeof STAGE_A_LIMITS
): Promise<void> {
  const maxRetries = 5;
  const retryDelayMs = 1000;

  for (let attempt = 0; attempt <= maxRetries; attempt += 1) {
    const response = await request.patch('/api/v1/config', {
      headers: {
        Authorization: `Bearer ${token}`,
      },
      data: {
        security: {
          rate_limit: limits,
        },
      },
    });

    if (response.ok()) {
      return;
    }

    if (response.status() !== 429 || attempt === maxRetries) {
      expect(response.ok()).toBeTruthy();
      return;
    }

    await new Promise((resolve) => setTimeout(resolve, retryDelayMs));
  }
}

/** Reads the effective rate limit state the status endpoint reports, which is what the app resolves for an absent key. */
async function fetchRateLimitEnabled(token: string, request: APIRequestContext): Promise<boolean> {
  const response = await request.get('/api/v1/security/status', {
    headers: { Authorization: `Bearer ${token}` },
  });
  expect(response.ok()).toBeTruthy();
  const status = (await response.json()) as { rate_limit: { enabled: boolean } };
  return status.rate_limit.enabled;
}

async function waitForSettings(
  token: string,
  request: APIRequestContext,
  expected: typeof STAGE_A_LIMITS
): Promise<void> {
  const maxDurationMs = 65000;
  const intervalMs = 2000;
  const deadline = Date.now() + maxDurationMs;

  while (Date.now() < deadline) {
    const settings = await fetchSettings(token, request);
    if (settingsMatch(settings, expected)) {
      return;
    }

    await new Promise((resolve) => setTimeout(resolve, intervalMs));
  }

  const lastSettings = await fetchSettings(token, request);
  throw new Error(`Rate limit settings did not propagate: ${JSON.stringify(lastSettings)}`);
}

test.describe('Emergency Access & Rate Limiting', () => {
  test.describe.configure({ mode: 'serial' });

  let token: string;
  let originalSettings: SettingsMap = {};
  // Effective rate limit state before Stage A. It restores the switch when the stored key was absent.
  let originalRateLimitEnabled = DEFAULT_LIMITS.enabled;

  test.beforeAll(async ({ request }) => {
    const email = process.env.E2E_TEST_EMAIL || 'e2e-test@example.com';
    const password = process.env.E2E_TEST_PASSWORD || 'TestPassword123!';

    await test.step('Authenticate admin user', async () => {
      const loginResponse = await request.post('/api/v1/auth/login', {
        data: {
          email,
          password,
        },
      });

      expect(loginResponse.ok()).toBeTruthy();
      const loginBody = await loginResponse.json();
      token = loginBody.token;
    });

    await test.step('Capture original settings and apply Stage A limits', async () => {
      originalSettings = await fetchSettings(token, request);
      originalRateLimitEnabled = await fetchRateLimitEnabled(token, request);
      await patchRateLimit(token, request, STAGE_A_LIMITS);
      await waitForSettings(token, request, STAGE_A_LIMITS);
    });

    await test.step('Security status reports rate limiting enabled (Stage A only)', async () => {
      // The rate limit change is applied asynchronously, so the status is polled rather than read once.
      await expect
        .poll(
          async () => {
            const statusResponse = await request.get('/api/v1/security/status', {
              headers: { Authorization: `Bearer ${token}` },
            });
            if (!statusResponse.ok()) {
              return undefined;
            }
            const status = await statusResponse.json();
            return status?.rate_limit?.enabled;
          },
          {
            timeout: 30_000,
            message: 'rate limiting should be reported as enabled after Stage A',
          }
        )
        .toBe(true);
    });
  });

  test.afterAll(async ({ request }) => {
    // An absent key cannot be written back as absent, so it is restored to the effective state read before Stage A.
    const storedEnabled = originalSettings['security.rate_limit.enabled'];
    const restore = {
      enabled:
        storedEnabled === undefined || storedEnabled === ''
          ? originalRateLimitEnabled
          : coerceBoolean(storedEnabled, DEFAULT_LIMITS.enabled),
      requests: coerceNumber(
        originalSettings['security.rate_limit.requests'],
        DEFAULT_LIMITS.requests
      ),
      window: coerceNumber(
        originalSettings['security.rate_limit.window'],
        DEFAULT_LIMITS.window
      ),
      burst: coerceNumber(
        originalSettings['security.rate_limit.burst'],
        DEFAULT_LIMITS.burst
      ),
    };

    await patchRateLimit(token, request, restore);
  });

  test('Emergency endpoint is not rate limited while other endpoints are', async ({ request }) => {
    let stageBBurstUsed = 0;

    await test.step('Emergency endpoint call before Stage B', async () => {
      const emergencyResponse = await request.post('/api/v1/emergency/security-reset', {
        headers: {
          'X-Emergency-Token': EMERGENCY_TOKEN,
        },
      });

      expect(emergencyResponse.ok()).toBeTruthy();
    });

    await test.step('Apply Stage B limits and verify once', async () => {
      await patchRateLimit(token, request, STAGE_B_LIMITS);

      const settings = await fetchSettings(token, request);
      expect(settingsMatch(settings, STAGE_B_LIMITS)).toBe(true);
      stageBBurstUsed = 1;
    });

    await test.step('Burst until rate limit hits 429', async () => {
      // GET /api/v1/auth/me is exempt from the management API budget (api_budget_exempt.go), so the burst uses a
      // read that the budget counts for a bearer-authenticated admin.
      const maxAttempts = 10;
      let attempts = stageBBurstUsed;
      let rateLimitHit = false;

      while (attempts < maxAttempts) {
        const response = await request.get('/api/v1/proxy-hosts', {
          headers: {
            Authorization: `Bearer ${token}`,
          },
        });

        attempts += 1;
        const status = response.status();

        if (status === 429) {
          rateLimitHit = true;
          break;
        }

        expect(status).toBe(200);
      }

      expect(rateLimitHit).toBeTruthy();
    });
  });
});

test.describe('Security settings saved with all module switches off', () => {
  test.describe.configure({ mode: 'serial' });
  useSecurityStateRestore();
  useEligibleProxyHost();

  const RULE_SET_NAME = `emergency-followup-${Date.now()}`;

  test(
    'Config save with block mode and all module switches off reports the WAF as applied',
    async ({ request }) => {
      await test.step('Create a rule set', async () => {
        await createRuleSet(request, RULE_SET_NAME);
      });

      await test.step('Run the emergency endpoint to reach the all-switches-off state', async () => {
        await callEmergencyEndpoint(request);
      });

      await test.step('Save block mode with the rule set chosen', async () => {
        await saveConfig(request, {
          name: 'default',
          admin_whitelist: RUNNER_WHITELIST,
          enabled: true,
          waf_mode: 'block',
          waf_rules_source: RULE_SET_NAME,
        });
      });

      await test.step('Status reports the WAF as applied and the stored row holds block mode', async () => {
        const status = await getSecurityStatus(request);
        expect(status.waf.enabled).toBe(true);
        expect(status.waf.enforced).toBe(true);

        const row = await getConfigRow(request);
        expect(row).toMatchObject({ waf_mode: 'block' });
      });
    },
  );

  test(
    'WAF toggled on with all module switches off and a rule set selected reports the WAF as applied',
    async ({ request }) => {
      await test.step('Create a rule set and choose it', async () => {
        await createRuleSet(request, RULE_SET_NAME);
        await saveConfig(request, {
          name: 'default',
          admin_whitelist: RUNNER_WHITELIST,
          waf_rules_source: RULE_SET_NAME,
        });
      });

      await test.step('Run the emergency endpoint to reach the all-switches-off state', async () => {
        await callEmergencyEndpoint(request);
      });

      await test.step('Turn the WAF on through its toggle', async () => {
        await enableModule(request, WAF_ENABLE_PATH);
      });

      await test.step('Status reports the WAF as applied and the stored row holds block mode', async () => {
        const status = await getSecurityStatus(request);
        expect(status.waf.enabled).toBe(true);
        expect(status.waf.enforced).toBe(true);

        const row = await getConfigRow(request);
        expect(row).toMatchObject({ waf_mode: 'block' });
      });
    },
  );
});

test.describe('Emergency reset and the management access choice', () => {
  test.describe.configure({ mode: 'serial' });
  useSecurityStateRestore();

  test(
    'Emergency reset clears the lists chosen for Charon\'s own interface',
    async ({ request }) => {
      let listUuid: string | undefined;

      try {
        await test.step('Choose an enabled list for Charon\'s own interface', async () => {
          listUuid = await createEnabledAllowList(request, `Reset Management Choice ${Date.now()}`, '127.0.0.1/32');
          const chosen = await putManagementAccess(request, [listUuid]);
          expect(chosen.ok(), `choose management list: ${chosen.status()}`).toBe(true);
          expect(await readManagementAccessUuids(request)).toEqual([listUuid]);
        });

        await test.step('Run the emergency reset', async () => {
          await callEmergencyEndpoint(request);
        });

        await test.step('No list is chosen for Charon\'s own interface after the reset', async () => {
          expect(await readManagementAccessUuids(request)).toEqual([]);
        });
      } finally {
        if (listUuid) {
          await deleteAccessList(request, listUuid);
        }
      }
    },
  );
});
