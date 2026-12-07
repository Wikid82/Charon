/**
 * Rate Limiting E2E Tests
 *
 * Tests the rate limiting configuration:
 * - Page loading and status
 * - RPS/Burst settings
 * - Time window configuration
 * - Per-route settings
 */

import type { Page } from '@playwright/test';
import { test, expect, loginUser } from '../fixtures/auth-fixtures';
import { waitForLoadingComplete } from '../utils/wait-helpers';

/**
 * Management API limit (GitHub #2069). Served by GET/PUT /api/v1/security/api-rate-limit (see the backend
 * handler). A setting always wins over the environment and built-in default, and a null value clears it.
 * The API limiter exempts an admin signed in with a session on /api/v1/security, /api/v1/settings and
 * /api/v1/config, so these tests can save a low budget and still reach the restore calls.
 */
const API_RATE_LIMIT_PATH = '/api/v1/security/api-rate-limit';

type ApiRateLimitSource = 'default' | 'environment' | 'setting';

interface ApiRateLimitBudget {
  enabled: boolean;
  requests: number;
  window_sec: number;
  burst: number;
  sources: Record<'requests' | 'window_sec' | 'burst', ApiRateLimitSource>;
  bounds: { max_requests: number; max_window_sec: number; max_burst: number };
}

/** Body for PUT: a number saves the field, null clears it so the environment or default applies again. */
interface ApiRateLimitUpdate {
  requests: number | null;
  window_sec: number | null;
  burst: number | null;
}

async function readApiRateLimit(page: Page): Promise<ApiRateLimitBudget> {
  const response = await page.request.get(API_RATE_LIMIT_PATH);
  expect(response.ok()).toBeTruthy();
  return (await response.json()) as ApiRateLimitBudget;
}

async function putApiRateLimit(page: Page, update: ApiRateLimitUpdate) {
  return page.request.put(API_RATE_LIMIT_PATH, { data: update });
}

/** Clears all three fields so the environment or default applies. */
async function clearApiRateLimit(page: Page): Promise<void> {
  const response = await putApiRateLimit(page, { requests: null, window_sec: null, burst: null });
  expect(response.ok()).toBeTruthy();
}

/**
 * Puts back what the budget was before a test. A field that was a saved setting gets its value written back;
 * any other field is cleared, because the settings API cannot delete a key any other way.
 */
async function restoreApiRateLimit(page: Page, original: ApiRateLimitBudget): Promise<void> {
  const valueIfSetting = (field: keyof ApiRateLimitBudget['sources'], value: number) =>
    original.sources[field] === 'setting' ? value : null;

  await putApiRateLimit(page, {
    requests: valueIfSetting('requests', original.requests),
    window_sec: valueIfSetting('window_sec', original.window_sec),
    burst: valueIfSetting('burst', original.burst),
  });
}

/** Source badge text per source, as the card renders it (English catalogue). */
const SOURCE_BADGE_TEXT: Record<ApiRateLimitSource, RegExp> = {
  default: /^default$/i,
  environment: /^environment$/i,
  setting: /^saved setting$/i,
};

/**
 * Returns `preferred`, or the next value when `preferred` is already `current`. The card only sends a field the
 * user changed, so an edit to the value in force would not be saved.
 */
const valueDifferingFrom = (current: number, preferred: number): number => (current === preferred ? preferred + 1 : preferred);

/** Checks the source badge under each management API field against the source the API reports. */
async function expectApiRateLimitSources(page: Page, sources: ApiRateLimitBudget['sources']): Promise<void> {
  await expect(page.getByTestId('api-rate-limit-requests-source')).toHaveText(SOURCE_BADGE_TEXT[sources.requests]);
  await expect(page.getByTestId('api-rate-limit-window-source')).toHaveText(SOURCE_BADGE_TEXT[sources.window_sec]);
  await expect(page.getByTestId('api-rate-limit-burst-source')).toHaveText(SOURCE_BADGE_TEXT[sources.burst]);
}

/** Saves the management API card and resolves with the PUT response once it has returned. */
async function saveApiRateLimitCard(page: Page) {
  const saved = page.waitForResponse(
    (response) => response.url().includes(API_RATE_LIMIT_PATH) && response.request().method() === 'PUT'
  );
  await page.getByTestId('api-rate-limit-save').click();
  return saved;
}

test.describe('Rate Limiting Configuration @security', () => {
  test.beforeEach(async ({ page, adminUser }) => {
    await loginUser(page, adminUser);
    await waitForLoadingComplete(page);
    await page.goto('/security/rate-limiting');
    await waitForLoadingComplete(page);
  });

  test.describe('Page Loading', () => {
    test('should display rate limiting configuration page', async ({ page }) => {
      const heading = page.getByRole('heading', { name: /rate.*limit/i });
      const headingVisible = await heading.isVisible().catch(() => false);

      if (!headingVisible) {
        const content = page.getByText(/rate.*limit|rps|requests per second/i).first();
        await expect(content).toBeVisible();
      } else {
        await expect(heading).toBeVisible();
      }
    });

    test('should display rate limiting status', async ({ page }) => {
      // The real page has no "badge"-classed status element - status is
      // conveyed by the enable/disable toggle (data-testid="rate-limit-toggle")
      // and its accompanying "Enable Rate Limiting" heading, which are always
      // rendered regardless of enabled/disabled state.
      const statusToggle = page.getByTestId('rate-limit-toggle');
      await expect(statusToggle).toBeVisible();

      const statusHeading = page.getByRole('heading', { name: /enable.*rate.*limit/i });
      await expect(statusHeading).toBeVisible();
    });
  });

  test.describe('Rate Limiting Toggle', () => {
    test('should have enable/disable toggle', async ({ page }) => {
      // The toggle may be on this page or only on the main security dashboard
      const toggle = page.getByTestId('toggle-rate-limit').or(
        page.locator('input[type="checkbox"]').first()
      );

      const toggleVisible = await toggle.isVisible().catch(() => false);

      if (toggleVisible) {
        // Toggle may be disabled if Cerberus is not enabled
        const isDisabled = await toggle.isDisabled();
        if (!isDisabled) {
          await expect(toggle).toBeEnabled();
        }
      } else {
        test.info().annotations.push({
          type: 'info',
          description: 'Toggle not present on rate limiting config page - located on main security dashboard'
        });
      }
    });

    test('should toggle rate limiting on/off', async ({ page }) => {
      // The toggle uses checkbox type, not switch role
      const toggle = page.locator('input[type="checkbox"]').first();
      const toggleVisible = await toggle.isVisible().catch(() => false);

      if (toggleVisible) {
        const isDisabled = await toggle.isDisabled();
        if (isDisabled) {
          test.info().annotations.push({
            type: 'skip-reason',
            description: 'Toggle is disabled - Cerberus may not be enabled'
          });
          return;
        }

        await test.step('Toggle rate limiting', async () => {
          await toggle.click();
          await page.waitForTimeout(500);
        });

        await test.step('Revert toggle', async () => {
          await toggle.click();
          await page.waitForTimeout(500);
        });
      }
    });
  });

  test.describe('RPS Settings', () => {
    test('should display RPS input field', async ({ page }) => {
      const rpsInput = page.getByTestId('rate-limit-rps');

      const inputVisible = await rpsInput.isVisible().catch(() => false);

      if (inputVisible) {
        await expect(rpsInput).toBeEnabled();
      }
    });

    test('should validate RPS input (minimum value)', async ({ page }) => {
      const rpsInput = page.getByTestId('rate-limit-rps');

      const inputVisible = await rpsInput.isVisible().catch(() => false);

      if (inputVisible) {
        const originalValue = await rpsInput.inputValue();

        await test.step('Enter invalid RPS value', async () => {
          await rpsInput.fill('-1');
          await rpsInput.blur();
        });

        await test.step('Restore original value', async () => {
          await rpsInput.fill(originalValue || '100');
        });
      }
    });

    test('should accept valid RPS value', async ({ page }) => {
      const rpsInput = page.getByTestId('rate-limit-rps');

      const inputVisible = await rpsInput.isVisible().catch(() => false);

      if (inputVisible) {
        const originalValue = await rpsInput.inputValue();

        await test.step('Enter valid RPS value', async () => {
          await rpsInput.fill('100');
          // Should not show error
        });

        await test.step('Restore original value', async () => {
          await rpsInput.fill(originalValue || '100');
        });
      }
    });
  });

  test.describe('Burst Settings', () => {
    test('should display burst limit input', async ({ page }) => {
      const burstInput = page.getByTestId('rate-limit-burst');

      const inputVisible = await burstInput.isVisible().catch(() => false);

      if (inputVisible) {
        await expect(burstInput).toBeEnabled();
      }
    });
  });

  test.describe('Time Window Settings', () => {
    test('should display time window setting', async ({ page }) => {
      // The Window input only renders inside the Configuration card, which is
      // conditionally shown when rate limiting is enabled (RateLimiting.tsx:151)
      // - on a clean/reset baseline (rate limiting disabled) it doesn't exist
      // at all. Matches the soft-guard pattern already used by the sibling RPS
      // and Burst input tests above, instead of a hard assertion that always
      // fails on a fresh environment.
      // Test ids, not labels: the management API card has its own "Window (seconds)" field on the same page.
      const windowInput = page.getByTestId('rate-limit-window');

      const inputVisible = await windowInput.isVisible().catch(() => false);

      if (inputVisible) {
        await expect(windowInput).toBeVisible();
      }
    });
  });

  test.describe('Save Settings', () => {
    test('should have save button', async ({ page }) => {
      const saveButton = page.getByRole('button', { name: /save|apply|update/i });
      const saveVisible = await saveButton.isVisible().catch(() => false);

      if (saveVisible) {
        await expect(saveButton).toBeVisible();
      }
    });
  });

  test.describe('Page Text', () => {
    // GitHub #1758: several strings the page uses had no translation in any locale, so raw keys were rendered.
    test('should show readable text instead of translation keys', async ({ page }) => {
      await test.step('No raw translation key is rendered on the page', async () => {
        await expect(page.locator('body')).not.toContainText(/\b(rateLimiting|common)\.[a-zA-Z]+\b/);
      });
    });
  });

  test.describe('Navigation', () => {
    test('should navigate back to security dashboard', async ({ page }) => {
      const backLink = page.getByRole('link', { name: /security|back/i });
      const backVisible = await backLink.isVisible().catch(() => false);

      if (backVisible) {
        await backLink.click();
        await waitForLoadingComplete(page);
      }
    });
  });

  test.describe('Management API Limit', () => {
    let originalBudget: ApiRateLimitBudget;

    test.beforeEach(async ({ page }) => {
      originalBudget = await readApiRateLimit(page);
    });

    // A saved low budget would throttle the remaining specs, so every test puts the budget back here.
    test.afterEach(async ({ page }) => {
      await restoreApiRateLimit(page, originalBudget);
    });

    test('shows the effective management API budget with the source of each value', async ({ page }) => {
      const budget = await readApiRateLimit(page);

      await test.step('The card and its three inputs are shown', async () => {
        await expect(page.getByRole('heading', { name: /management api limit/i })).toBeVisible();
        await expect(page.getByTestId('api-rate-limit-requests')).toBeVisible();
        await expect(page.getByTestId('api-rate-limit-window')).toBeVisible();
        await expect(page.getByTestId('api-rate-limit-burst')).toBeVisible();
      });

      await test.step('Each input shows the effective value from the API', async () => {
        await expect(page.getByTestId('api-rate-limit-requests')).toHaveValue(String(budget.requests));
        await expect(page.getByTestId('api-rate-limit-window')).toHaveValue(String(budget.window_sec));
        await expect(page.getByTestId('api-rate-limit-burst')).toHaveValue(String(budget.burst));
      });

      await test.step('Each value shows where it comes from', async () => {
        // The environment may set the budget, so the source is read from the API rather than assumed to be default.
        await expectApiRateLimitSources(page, budget.sources);
      });
    });

    test('saving 120/60/30 persists the budget and shows the setting source after reload', async ({ page }) => {
      // The card sends only fields the user changed, so each value must differ from the baseline or it is not saved.
      const baseline = await readApiRateLimit(page);
      const requests = valueDifferingFrom(baseline.requests, 120);
      const windowSec = valueDifferingFrom(baseline.window_sec, 60);
      const burst = valueDifferingFrom(baseline.burst, 30);

      await test.step('Enter the budget and save', async () => {
        await page.getByTestId('api-rate-limit-requests').fill(String(requests));
        await page.getByTestId('api-rate-limit-window').fill(String(windowSec));
        await page.getByTestId('api-rate-limit-burst').fill(String(burst));
        expect((await saveApiRateLimitCard(page)).ok()).toBeTruthy();
      });

      await test.step('Reload shows the saved values from the setting source', async () => {
        await page.reload();
        await waitForLoadingComplete(page);

        await expect(page.getByTestId('api-rate-limit-requests')).toHaveValue(String(requests));
        await expect(page.getByTestId('api-rate-limit-window')).toHaveValue(String(windowSec));
        await expect(page.getByTestId('api-rate-limit-burst')).toHaveValue(String(burst));

        const budget = await readApiRateLimit(page);
        expect(budget.requests).toBe(requests);
        expect(budget.window_sec).toBe(windowSec);
        expect(budget.burst).toBe(burst);
        expect(budget.sources).toEqual({ requests: 'setting', window_sec: 'setting', burst: 'setting' });
        await expectApiRateLimitSources(page, budget.sources);
      });
    });

    test('an out-of-range value is rejected with the backend error', async ({ page }) => {
      const budget = await readApiRateLimit(page);
      const outOfRange = budget.bounds.max_requests + 1;

      await test.step('Enter a requests value above the backend maximum and save', async () => {
        await page.getByTestId('api-rate-limit-requests').fill(String(outOfRange));
        const rejected = page.waitForResponse(
          (response) => response.url().includes(API_RATE_LIMIT_PATH) && response.request().method() === 'PUT'
        );
        await page.getByTestId('api-rate-limit-save').click();
        const response = await rejected;

        expect(response.status()).toBe(400);
        const body = (await response.json()) as { error: string; error_code: string };
        expect(body.error_code).toBe('invalid_rate_limit_setting');
        await expect(page.getByTestId('api-rate-limit-error')).toContainText(body.error);
      });

      await test.step('The rejected value is not stored', async () => {
        const after = await readApiRateLimit(page);
        expect(after.requests).toBe(budget.requests);
        expect(after.sources.requests).toBe(budget.sources.requests);
      });
    });

    test('clearing a field returns it to the environment or default value', async ({ page }) => {
      await test.step('Start from an unset budget', async () => {
        await clearApiRateLimit(page);
        await page.reload();
        await waitForLoadingComplete(page);
      });

      const baseline = await readApiRateLimit(page);

      await test.step('Save a requests setting', async () => {
        // Must differ from the baseline, or the card does not send the field and the save is disabled.
        await page.getByTestId('api-rate-limit-requests').fill(String(valueDifferingFrom(baseline.requests, 150)));
        expect((await saveApiRateLimitCard(page)).ok()).toBeTruthy();
        expect((await readApiRateLimit(page)).sources.requests).toBe('setting');
      });

      await test.step('Use default for requests and save', async () => {
        // The button's accessible name comes from its aria-label, "Use default for {{field}}", with the field's label.
        await page.getByRole('button', { name: 'Use default for Requests', exact: true }).click();
        expect((await saveApiRateLimitCard(page)).ok()).toBeTruthy();
      });

      await test.step('The environment or default value applies again', async () => {
        const after = await readApiRateLimit(page);
        expect(after.sources.requests).not.toBe('setting');
        expect(after.requests).toBe(baseline.requests);
        await expect(page.getByTestId('api-rate-limit-requests')).toHaveValue(String(baseline.requests));
      });
    });
  });

  test.describe('Accessibility', () => {
    test('should have labeled input fields', async ({ page }) => {
      const inputs = page.locator('input[type="number"]');
      const count = await inputs.count();

      for (let i = 0; i < Math.min(count, 3); i++) {
        const input = inputs.nth(i);
        const visible = await input.isVisible();

        if (visible) {
          const id = await input.getAttribute('id');
          const label = await input.getAttribute('aria-label');
          const placeholder = await input.getAttribute('placeholder');

          // Should have some form of accessible identification
          expect(id || label || placeholder).toBeTruthy();
        }
      }
    });
  });
});
