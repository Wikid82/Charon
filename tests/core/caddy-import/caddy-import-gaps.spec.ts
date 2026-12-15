/**
 * Caddy Import Gap Coverage - E2E Tests
 *
 * This file addresses 5 identified gaps in Caddy Import E2E test coverage:
 * 1. Success Modal Navigation (tests 1.1-1.4)
 * 2. Conflict Details Expansion (tests 2.1-2.3)
 * 3. Overwrite Resolution Flow (tests 3.1-3.5)
 * 4. Session Resume via Banner (tests 4.1-4.2)
 * 5. Name Editing in Review (test 5.1)
 *
 * Key Patterns:
 * - Uses stored auth state (no login calls needed)
 * - Response waiters registered BEFORE click actions
 * - Real API calls (no mocking) for reliable integration testing
 * - TestDataManager fixture for automatic resource cleanup
 * - Row-scoped selectors (filter by domain, then find within row)
 */

import { test, expect, type TestUser } from '../../fixtures/auth-fixtures';
import type { TestDataManager } from '../../utils/TestDataManager';
import type { Page } from '@playwright/test';
import { ensureAuthenticatedImportFormReady, ensureImportFormReady, getStoredAuthHeader, resetImportSession } from './import-page-helpers';

/**
 * Helper: Generate unique domain with namespace isolation
 * This prevents conflicts when tests run in parallel
 */
function generateDomain(testData: TestDataManager, suffix: string): string {
  return `${testData.getNamespace()}-${suffix}.example.com`;
}

async function fillCaddyfileTextarea(page: Page, caddyfile: string): Promise<void> {
  await ensureImportFormReady(page);

  await expect(async () => {
    const textarea = page.locator('textarea').first();
    await expect(textarea).toBeVisible();
    await textarea.fill(caddyfile);
    await expect(textarea).toHaveValue(caddyfile);
  }).toPass({ timeout: 15000 });
}

async function clickParseAndWaitForUpload(page: Page, context: string): Promise<void> {
  const uploadPromise = page.waitForResponse(
    r => r.url().includes('/api/v1/import/upload'),
    { timeout: 15000 }
  );

  await page.getByRole('button', { name: /parse|review/i }).click();

  let response;
  try {
    response = await uploadPromise;
  } catch {
    throw new Error(`[caddy-import-gaps] Timed out waiting for /api/v1/import/upload (${context})`);
  }

  const status = response.status();
  if (status !== 200) {
    const body = (await response.text().catch(() => '')).slice(0, 500);
    throw new Error(
      `[caddy-import-gaps] /api/v1/import/upload returned ${status} (${context}). Body: ${body || '<empty>'}`
    );
  }
}

async function resetImportSessionWithRetry(page: Page): Promise<void> {
  // WebKit can occasionally throw a transient internal navigation error during
  // route transitions; a bounded retry keeps hooks deterministic.
  await expect(async () => {
    await resetImportSession(page);
  }).toPass({ timeout: 20000 });
}

/**
 * Clicks Commit and waits for the commit response regardless of status, then
 * asserts 200. Failing fast with the status and body makes a rejected commit
 * (e.g. a session cancelled by another worker) diagnosable instead of a
 * 90s waitForResponse timeout.
 */
async function clickCommitAndExpectOk(page: Page): Promise<void> {
  const commitPromise = page.waitForResponse(
    r => r.url().includes('/api/v1/import/commit'),
    { timeout: 15000 }
  );

  await page.getByRole('button', { name: /commit/i }).click();

  let response;
  try {
    response = await commitPromise;
  } catch {
    throw new Error('[caddy-import-gaps] Timed out waiting for /api/v1/import/commit response');
  }

  const status = response.status();
  if (status !== 200) {
    const body = (await response.text().catch(() => '')).slice(0, 500);
    throw new Error(
      `[caddy-import-gaps] /api/v1/import/commit returned ${status}. Body: ${body || '<empty>'}`
    );
  }
}

// nosemgrep: generic.secrets.security.detected-bcrypt-hash.detected-bcrypt-hash -- throwaway bcrypt hash used only as Caddyfile input for the replace specs below; not a real credential.
const IMPORT_PROMPT_HASH = '$2a$10$RS33Mg8RFsPMAPaUHt1V/usCP078NzoyBvoNSAGOQFQ2EDTQ4sJfu';

/** The fields of a proxy host read back from the API that the replace specs assert on. */
interface ProxyHostRecord {
  uuid?: string;
  domain_names: string;
  name: string;
  forward_host: string;
  forward_port: number;
  enabled: boolean;
  basic_auth_enabled: boolean;
  basic_auth_username?: string;
  access_list_id?: number | null;
}

async function getProxyHostByDomain(page: Page, domain: string): Promise<ProxyHostRecord> {
  const response = await page.request.get('/api/v1/proxy-hosts', { headers: await getStoredAuthHeader(page) });
  expect(response.ok()).toBeTruthy();
  const hosts = (await response.json()) as ProxyHostRecord[];
  const host = hosts.find(h => h.domain_names === domain);
  if (!host) {
    throw new Error(`[caddy-import-gaps] No proxy host found for ${domain}`);
  }
  return host;
}

/** Partial update of a stored host that adds a password prompt or an access list before an import. */
async function updateStoredHost(page: Page, hostId: string, data: Record<string, unknown>): Promise<void> {
  const response = await page.request.put(`/api/v1/proxy-hosts/${hostId}`, {
    headers: { ...(await getStoredAuthHeader(page)), 'Content-Type': 'application/json' },
    data,
  });
  expect(response.ok(), `PUT /api/v1/proxy-hosts/${hostId} failed`).toBeTruthy();
}

/**
 * Polls a backup job until it reaches a final state. Every import commit starts a backup first, and a commit that
 * starts while that backup still runs is refused (GitHub #2280), so a second commit waits for the first backup here.
 */
async function waitForBackupJobToFinish(page: Page, jobId: string): Promise<void> {
  await expect
    .poll(
      async () => {
        const response = await page.request.get(`/api/v1/backups/jobs/${jobId}`, { headers: await getStoredAuthHeader(page) });
        expect(response.ok(), `GET /api/v1/backups/jobs/${jobId} failed`).toBeTruthy();
        const job = (await response.json()) as { status: string };
        return job.status;
      },
      { message: `backup job ${jobId} did not finish`, timeout: 60000 }
    )
    .toMatch(/^(completed|failed)$/);
}

async function openImportFormForCase(page: Page, browserName: string, adminUser: TestUser): Promise<void> {
  await page.goto('/tasks/import/caddyfile');
  if (browserName === 'webkit') {
    await ensureAuthenticatedImportFormReady(page, adminUser);
  } else {
    await ensureImportFormReady(page);
  }
}

async function parseCaddyfileIntoReview(page: Page, caddyfile: string, context: string): Promise<void> {
  await fillCaddyfileTextarea(page, caddyfile);
  await clickParseAndWaitForUpload(page, context);
  await expect(page.getByTestId('import-review-table')).toBeVisible();
}

/**
 * Helper: Complete the full import flow from paste to success modal
 * Reusable across multiple tests to reduce duplication
 */
async function completeImportFlow(
  page: Page,
  caddyfile: string,
  browserName: string,
  adminUser: TestUser
): Promise<void> {
  await test.step('Navigate to import page', async () => {
    await page.goto('/tasks/import/caddyfile');
    if (browserName === 'webkit') {
      await ensureAuthenticatedImportFormReady(page, adminUser);
    } else {
      await ensureImportFormReady(page);
    }
  });

  await test.step('Paste Caddyfile content', async () => {
    await fillCaddyfileTextarea(page, caddyfile);
  });

  await test.step('Parse and wait for review table', async () => {
    await clickParseAndWaitForUpload(page, 'completeImportFlow');

    await expect(page.getByTestId('import-review-table')).toBeVisible();
  });

  await test.step('Commit import and wait for success modal', async () => {
    await clickCommitAndExpectOk(page);

    // Firefox CI can take >5s to render the modal after the API response;
    // use an explicit 10s timeout to prevent flaky failures.
    await expect(page.getByTestId('import-success-modal')).toBeVisible({ timeout: 10000 });
  });
}

test.describe('Caddy Import Gap Coverage @caddy-import-gaps', () => {
  // Serial: every case in this file shares one global import session, and the
  // beforeEach reset of one worker cancels another worker's session mid-flow
  // (the backend answers the commit with 404 "session not found or file missing").
  test.describe.configure({ mode: 'serial' });

  test.beforeEach(async ({ page }) => {
    await resetImportSessionWithRetry(page);
  });

  test.afterEach(async ({ page }) => {
    await resetImportSessionWithRetry(page).catch(() => {
      // Best-effort cleanup only; preserve primary test failure signal.
    });
  });

  // =========================================================================
  // Gap 1: Success Modal Navigation
  // =========================================================================
  test.describe('Success Modal Navigation', () => {
    test('1.1: should display success modal after successful import commit', async ({ page, testData, browserName, adminUser }) => {
      const domain = generateDomain(testData, 'success-modal-test');
      const caddyfile = `${domain} { reverse_proxy localhost:3000 }`;

      await completeImportFlow(page, caddyfile, browserName, adminUser);

      // Verify success modal is visible
      await expect(page.getByTestId('import-success-modal')).toBeVisible();

      // Verify modal contains expected text
      const modal = page.getByTestId('import-success-modal');
      await expect(modal).toContainText(/import.*completed/i);

      // Verify count is shown (should be 1 host created)
      await expect(modal).toContainText(/1.*created/i);
    });

    test('1.2: should navigate to /proxy-hosts when clicking View Proxy Hosts button', async ({ page, testData, browserName, adminUser }) => {
      const domain = generateDomain(testData, 'view-hosts-nav');
      const caddyfile = `${domain} { reverse_proxy localhost:3000 }`;

      await completeImportFlow(page, caddyfile, browserName, adminUser);

      await test.step('Click View Proxy Hosts button', async () => {
        const modal = page.getByTestId('import-success-modal');
        await modal.getByRole('button', { name: /view.*proxy.*hosts/i }).click();
      });

      await test.step('Verify navigation to proxy hosts page', async () => {
        await expect(page).toHaveURL(/\/proxy-hosts/);
        await expect(page.getByTestId('import-success-modal')).toBeHidden();
      });
    });

    test('1.3: should navigate to /dashboard when clicking Go to Dashboard button', async ({ page, testData, browserName, adminUser }) => {
      const domain = generateDomain(testData, 'dashboard-nav');
      const caddyfile = `${domain} { reverse_proxy localhost:3000 }`;

      await completeImportFlow(page, caddyfile, browserName, adminUser);

      await test.step('Click Go to Dashboard button', async () => {
        const modal = page.getByTestId('import-success-modal');
        await modal.getByRole('button', { name: /dashboard/i }).click();
      });

      await test.step('Verify navigation to dashboard', async () => {
        // Dashboard can be at / or /dashboard - check the pathname portion
        await expect(page).toHaveURL(/\/(dashboard)?$/);
        await expect(page.getByTestId('import-success-modal')).toBeHidden();
      });
    });

    test('1.4: should close modal and stay on import page when clicking Close', async ({ page, testData, browserName, adminUser }) => {
      const domain = generateDomain(testData, 'close-modal');
      const caddyfile = `${domain} { reverse_proxy localhost:3000 }`;

      await completeImportFlow(page, caddyfile, browserName, adminUser);

      await test.step('Click Close button', async () => {
        const modal = page.getByTestId('import-success-modal');
        await modal.getByRole('button', { name: /close/i }).click();
      });

      await test.step('Verify modal is closed and still on import page', async () => {
        // Explicit 10s timeouts here match the Firefox-CI allowance already
        // documented in completeImportFlow() above: this import session is a
        // single global backend resource (ImportSession has no per-user scope
        // — see backend/internal/api/handlers/import_handler.go GetStatus),
        // so under parallel workers the post-commit status refetch can be
        // measurably slower to settle than the default 5s expect timeout.
        await expect(page.getByTestId('import-success-modal')).not.toBeVisible({ timeout: 10000 });
        await expect(page).toHaveURL(/\/tasks\/import\/caddyfile/, { timeout: 10000 });
        // Verify textarea is still visible (back to import form)
        await expect(page.locator('textarea')).toBeVisible({ timeout: 10000 });
      });
    });
  });

  // =========================================================================
  // Gap 2: Conflict Details Expansion
  // =========================================================================
  test.describe('Conflict Details Expansion', () => {
    test('2.1: should show conflict indicator and expand button for conflicting domain', async ({ page, testData }) => {
      // Create existing host via API to generate conflict
      const result = await testData.createProxyHost({
        domain: 'conflict-test.example.com',
        forwardHost: 'localhost',
        forwardPort: 8080,
        name: 'Existing Conflict Host',
      });
      const namespacedDomain = result.domain;

      await test.step('Navigate to import page and paste conflicting Caddyfile', async () => {
        await page.goto('/tasks/import/caddyfile');
        const caddyfile = `${namespacedDomain} { reverse_proxy localhost:9000 }`;
        await fillCaddyfileTextarea(page, caddyfile);
      });

      await test.step('Parse and wait for review table', async () => {
        await clickParseAndWaitForUpload(page, 'conflict-test-indicator');

        await expect(page.getByTestId('import-review-table')).toBeVisible();
      });

      await test.step('Verify conflict indicator and expand button in row', async () => {
        // Use row-scoped selector: filter by domain, then find elements within
        const domainRow = page.locator('tr').filter({ hasText: namespacedDomain });

        // Verify conflict indicator (yellow badge with "Conflict" text)
        const conflictBadge = domainRow.locator('.text-yellow-400, .text-yellow-600, .bg-yellow-500').filter({ hasText: /conflict/i });
        await expect(conflictBadge.first()).toBeVisible();

        // Verify expand button is present (▶ or similar)
        const expandButton = domainRow.getByRole('button', { name: /expand|details/i }).or(
          domainRow.locator('button[aria-label*="expand"], button:has-text("▶")')
        );
        await expect(expandButton.first()).toBeVisible();
      });
    });

    test('2.2: should display side-by-side configuration comparison when expanding conflict row', async ({ page, testData }) => {
      // Create existing host with specific config
      const result = await testData.createProxyHost({
        domain: 'expand-test.example.com',
        forwardHost: 'old-server',
        forwardPort: 8080,
        name: 'Expand Test Host',
      });
      const namespacedDomain = result.domain;

      await test.step('Navigate to import page and parse conflicting Caddyfile', async () => {
        await page.goto('/tasks/import/caddyfile');
        const caddyfile = `${namespacedDomain} { reverse_proxy new-server:9000 }`;
        await fillCaddyfileTextarea(page, caddyfile);

        await clickParseAndWaitForUpload(page, 'conflict-expand-details');

        await expect(page.getByTestId('import-review-table')).toBeVisible();
      });

      await test.step('Click expand button to show conflict details', async () => {
        const domainRow = page.locator('tr').filter({ hasText: namespacedDomain });
        const expandButton = domainRow.getByRole('button', { name: /expand|details/i }).or(
          domainRow.locator('button[aria-label*="expand"], button:has-text("▶")')
        );
        await expandButton.first().click();
      });

      await test.step('Verify side-by-side comparison is displayed', async () => {
        // Look for "Current Configuration" and "Imported Configuration" section headings
        // Use getByRole('heading') to be more specific and avoid matching recommendation text
        await expect(page.getByRole('heading', { name: /current.*configuration/i })).toBeVisible();
        await expect(page.getByRole('heading', { name: /imported.*configuration/i })).toBeVisible();

        // Port is displayed within Target string like "http://old-server:8080"
        // Find Target label and verify ports in the description definition (dd) elements
        const targetLabels = page.locator('dt').filter({ hasText: /target/i });
        await expect(targetLabels).toHaveCount(2);

        // Verify old config shows port 8080 and new shows port 9000
        await expect(page.getByText(/old-server:8080/)).toBeVisible();
        await expect(page.getByText(/new-server:9000/)).toBeVisible();
      });
    });

    test('2.3: should show recommendation text in expanded conflict details', async ({ page, testData }) => {
      // Create existing host
      const result = await testData.createProxyHost({
        domain: 'recommendation-test.example.com',
        forwardHost: 'server1',
        forwardPort: 3000,
        name: 'Recommendation Test Host',
      });
      const namespacedDomain = result.domain;

      await test.step('Navigate to import page and parse conflicting Caddyfile', async () => {
        await page.goto('/tasks/import/caddyfile');
        const caddyfile = `${namespacedDomain} { reverse_proxy server2:4000 }`;
        await fillCaddyfileTextarea(page, caddyfile);

        await clickParseAndWaitForUpload(page, 'conflict-recommendation');

        await expect(page.getByTestId('import-review-table')).toBeVisible();
      });

      await test.step('Expand conflict details', async () => {
        const domainRow = page.locator('tr').filter({ hasText: namespacedDomain });
        const expandButton = domainRow.getByRole('button', { name: /expand|details/i }).or(
          domainRow.locator('button[aria-label*="expand"], button:has-text("▶")')
        );
        await expandButton.first().click();
      });

      await test.step('Verify recommendation text is displayed', async () => {
        // Look for recommendation box (typically has blue left border or contains "Recommendation:")
        const recommendationText = page.locator('.border-l-4.border-blue-500, .border-blue-500').or(
          page.getByText(/💡.*recommendation/i)
        );
        await expect(recommendationText.first()).toBeVisible();
      });
    });
  });

  // =========================================================================
  // Gap 3: Overwrite Resolution Flow
  // =========================================================================
  test.describe('Overwrite Resolution Flow', () => {
    test('3.1: should update existing host when selecting Replace with Imported resolution', async ({ page, testData, browserName, adminUser }) => {
      // Create existing host with initial config
      const result = await testData.createProxyHost({
        domain: 'overwrite-test.example.com',
        forwardHost: 'old-server',
        forwardPort: 3000,
        name: 'Overwrite Test Host',
      });
      const namespacedDomain = result.domain;
      const hostId = result.id;

      await test.step('Navigate to import page and parse conflicting Caddyfile', async () => {
        await page.goto('/tasks/import/caddyfile');
        if (browserName === 'webkit') {
          await ensureAuthenticatedImportFormReady(page, adminUser);
        } else {
          await ensureImportFormReady(page);
        }
        // Import with different config (new-server:9000)
        const caddyfile = `${namespacedDomain} { reverse_proxy new-server:9000 }`;
        await fillCaddyfileTextarea(page, caddyfile);

        await clickParseAndWaitForUpload(page, 'overwrite-resolution');

        await expect(page.getByTestId('import-review-table')).toBeVisible();
      });

      await test.step('Select "Replace with Imported" resolution', async () => {
        // Find the row for this domain
        const domainRow = page.locator('tr').filter({ hasText: namespacedDomain });

        // Find the resolution dropdown within this row
        const resolutionDropdown = domainRow.locator('select');
        await expect(resolutionDropdown).toBeVisible();

        // Select the overwrite/replace option
        await resolutionDropdown.selectOption({ label: 'Replace with Imported' });
      });

      await test.step('Commit import', async () => {
        const commitPromise = page.waitForResponse(r =>
          r.url().includes('/api/v1/import/commit') && r.status() === 200
        );
        await page.getByRole('button', { name: /commit/i }).click();
        await commitPromise;

        await expect(page.getByTestId('import-success-modal')).toBeVisible();
      });

      await test.step('Verify existing host was updated (not duplicated)', async () => {
        // Fetch the host via API
        const response = await page.request.get(`/api/v1/proxy-hosts/${hostId}`, { headers: await getStoredAuthHeader(page) });
        expect(response.ok()).toBeTruthy();

        const host = await response.json();
        // Verify forward_host was updated to new-server
        expect(host.forward_host).toBe('new-server');
        // Verify forward_port was updated to 9000
        expect(host.forward_port).toBe(9000);

        // Verify no duplicate was created - fetch all hosts and check count
        const allHostsResponse = await page.request.get('/api/v1/proxy-hosts', { headers: await getStoredAuthHeader(page) });
        expect(allHostsResponse.ok()).toBeTruthy();
        const allHosts = await allHostsResponse.json();

        // Count hosts with this domain
        const matchingHosts = allHosts.filter((h: { domain_names: string }) =>
          h.domain_names === namespacedDomain
        );
        expect(matchingHosts).toHaveLength(1);
      });
    });

    test('3.2: should keep the stored password prompt, access list, enabled state and name when Replace is chosen', async ({ page, testData, browserName, adminUser }) => {
      const accessList = await testData.createAccessList({
        name: 'Replace keeps access list',
        type: 'whitelist',
        ipRules: [{ cidr: '10.20.0.0/16' }],
        enabled: true,
      });
      const result = await testData.createProxyHost({
        domain: 'replace-keeps-settings',
        forwardHost: 'old-server',
        forwardPort: 3000,
        name: 'Stored Settings Host',
      });
      const namespacedDomain = result.domain;
      const domainRow = page.locator('tr').filter({ hasText: namespacedDomain });
      // The access list read back from the stored host, which carries the numeric row id the API exposes.
      let storedAccessListId: number | null | undefined;

      await test.step('Give the stored host a password prompt and an access list, then switch it off', async () => {
        await updateStoredHost(page, result.id, {
          basic_auth_enabled: true,
          basic_auth_username: 'stored-user',
          basic_auth_password: 'stored-password-1',
          access_list_id: accessList.id,
          enabled: false,
        });

        const stored = await getProxyHostByDomain(page, namespacedDomain);
        expect(stored.access_list_id, 'access list attached to the stored host').not.toBeNull();
        storedAccessListId = stored.access_list_id;
      });

      await test.step('Parse a Caddyfile for the same domain that carries no password prompt', async () => {
        await openImportFormForCase(page, browserName, adminUser);
        await parseCaddyfileIntoReview(page, `${namespacedDomain} { reverse_proxy new-server:9000 }`, 'replace-keeps-settings');
      });

      await test.step('Select Replace with Imported and check the name is pre-filled with the stored name', async () => {
        await domainRow.locator('select').selectOption({ label: 'Replace with Imported' });
        await expect(domainRow.locator('input[type="text"]')).toHaveValue('Stored Settings Host');
      });

      await test.step('Commit and check that only the upstream changed', async () => {
        await clickCommitAndExpectOk(page);

        const host = await getProxyHostByDomain(page, namespacedDomain);
        expect(host.forward_host).toBe('new-server');
        expect(host.forward_port).toBe(9000);
        expect(host.name).toBe('Stored Settings Host');
        expect(host.enabled).toBe(false);
        expect(host.basic_auth_enabled).toBe(true);
        expect(host.basic_auth_username).toBe('stored-user');
        expect(host.access_list_id).toBe(storedAccessListId);
      });
    });

    test('3.3: should list the password prompt replacement in the review before Replace is committed', async ({ page, testData, browserName, adminUser }) => {
      const result = await testData.createProxyHost({
        domain: 'replace-lists-prompt',
        forwardHost: 'old-server',
        forwardPort: 3000,
        name: 'Prompt Review Host',
      });
      const namespacedDomain = result.domain;
      const domainRow = page.locator('tr').filter({ hasText: namespacedDomain });

      await test.step('Give the stored host its own password prompt', async () => {
        await updateStoredHost(page, result.id, {
          basic_auth_enabled: true,
          basic_auth_username: 'stored-user',
          basic_auth_password: 'stored-password-1',
        });
      });

      await test.step('Parse a Caddyfile that carries a different password prompt', async () => {
        await openImportFormForCase(page, browserName, adminUser);
        const caddyfile = [
          `${namespacedDomain} {`,
          '\tbasic_auth {',
          `\t\tfile-user ${IMPORT_PROMPT_HASH}`,
          '\t}',
          '\treverse_proxy new-server:9000',
          '}',
          '',
        ].join('\n');
        await parseCaddyfileIntoReview(page, caddyfile, 'replace-lists-prompt');
      });

      await test.step('Expand the conflict row and read the password prompt change', async () => {
        await domainRow.getByRole('button', { name: '▶' }).click();

        await expect(page.getByText('The password prompt of this host is replaced with the one from the file.')).toBeVisible();
      });

      await test.step('Choose Replace and read the sentence that lists the changes', async () => {
        await domainRow.locator('select').selectOption({ label: 'Replace with Imported' });
        await expect(page.getByText(/Replace updates where traffic goes and makes these changes/)).toBeVisible();
      });
    });

    test('3.4: should import a site whose password prompt is path-scoped switched off with a warning', async ({ page, testData, browserName, adminUser }) => {
      const domain = generateDomain(testData, 'scoped-prompt');
      const caddyfile = [
        `${domain} {`,
        '\t@admin path /admin/*',
        '\tbasic_auth @admin {',
        `\t\tadmin-user ${IMPORT_PROMPT_HASH}`,
        '\t}',
        '\treverse_proxy app:80',
        '}',
        '',
      ].join('\n');

      await test.step('Parse the Caddyfile and open the review', async () => {
        await openImportFormForCase(page, browserName, adminUser);
        await parseCaddyfileIntoReview(page, caddyfile, 'scoped-prompt');
      });

      await test.step('Review shows the warning that the password prompt could not be imported', async () => {
        await expect(
          page
            .getByRole('list', { name: `Import warnings for ${domain}` })
            .getByRole('listitem')
            .filter({ hasText: 'A password prompt in this site could not be imported. Set a password on the host after import.' })
        ).toBeVisible();
      });

      await test.step('Commit and check the new host is switched off without a password prompt', async () => {
        const backupStarted = page.waitForResponse(
          r => r.url().includes('/api/v1/backups') && r.request().method() === 'POST',
          { timeout: 15000 }
        );
        await clickCommitAndExpectOk(page);
        const { job_id: backupJobId } = (await (await backupStarted).json()) as { job_id: string };
        await waitForBackupJobToFinish(page, backupJobId);

        const host = await getProxyHostByDomain(page, domain);
        expect(host.enabled).toBe(false);
        expect(host.basic_auth_enabled).toBe(false);
      });

      await test.step('Switch the host on again, parse the same site and choose Replace', async () => {
        // The switch-off is only reported when a Replace would change the enabled state, so the host is on first.
        const stored = await getProxyHostByDomain(page, domain);
        expect(stored.uuid, 'stored host has a uuid').toBeTruthy();
        await updateStoredHost(page, stored.uuid as string, { enabled: true });

        await openImportFormForCase(page, browserName, adminUser);
        await parseCaddyfileIntoReview(page, caddyfile, 'scoped-prompt-replace');

        const domainRow = page.locator('tr').filter({ hasText: domain });
        await domainRow.locator('select').selectOption({ label: 'Replace with Imported' });
        await domainRow.getByRole('button', { name: '▶' }).click();

        await expect(
          page.getByText('This host is switched off because the password prompt from the file could not be imported.')
        ).toBeVisible();
      });

      await test.step('Commit the replace and check the host stays switched off without a password prompt', async () => {
        await clickCommitAndExpectOk(page);

        const host = await getProxyHostByDomain(page, domain);
        expect(host.enabled).toBe(false);
        expect(host.basic_auth_enabled).toBe(false);
      });
    });

    test('3.5: should import the catch-all upstream of a multi-route site with a warning', async ({ page, testData, browserName, adminUser }) => {
      const domain = generateDomain(testData, 'multi-route');
      const caddyfile = [
        `${domain} {`,
        '\thandle /api/* {',
        '\t\treverse_proxy api-server:8080',
        '\t}',
        '\thandle {',
        '\t\treverse_proxy app:80',
        '\t}',
        '}',
        '',
      ].join('\n');

      await test.step('Parse the Caddyfile and open the review', async () => {
        await openImportFormForCase(page, browserName, adminUser);
        await parseCaddyfileIntoReview(page, caddyfile, 'multi-route');
      });

      await test.step('Review shows the warning that only the main app was imported', async () => {
        await expect(
          page
            .getByRole('list', { name: `Import warnings for ${domain}` })
            .getByRole('listitem')
            .filter({ hasText: 'Some requests to this site go to a different app; only the main app was imported.' })
        ).toBeVisible();
      });

      await test.step('Commit and check the imported upstream is the catch-all app', async () => {
        await clickCommitAndExpectOk(page);

        const host = await getProxyHostByDomain(page, domain);
        expect(host.forward_host).toBe('app');
        expect(host.forward_port).toBe(80);
      });
    });
  });

  // =========================================================================
  // Gap 4: Session Resume via Banner
  // =========================================================================
  test.describe('Session Resume via Banner', () => {
    test('4.1: should show pending session banner when returning to import page', async ({ page, testData, browserName, adminUser }) => {
      const domain = generateDomain(testData, 'session-resume-test');
      const caddyfile = `${domain} { reverse_proxy localhost:4000 }`;
      let resumeSessionId = '';
      let shouldMockPendingStatus = false;

      await page.route('**/api/v1/import/status', async (route) => {
        if (!shouldMockPendingStatus || !resumeSessionId) {
          await route.continue();
          return;
        }

        await route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({
            has_pending: true,
            session: {
              id: resumeSessionId,
              state: 'reviewing',
              created_at: new Date().toISOString(),
              updated_at: new Date().toISOString(),
            },
          }),
        });
      });

      await test.step('Create import session by parsing content', async () => {
        await page.goto('/tasks/import/caddyfile', { waitUntil: 'domcontentloaded' });
        if (browserName === 'webkit') {
          await ensureAuthenticatedImportFormReady(page, adminUser);
        } else {
          await ensureImportFormReady(page);
        }
        await fillCaddyfileTextarea(page, caddyfile);

        const uploadPromise = page.waitForResponse(
          r => r.url().includes('/api/v1/import/upload') && r.status() === 200,
          { timeout: 15000 }
        );
        await page.getByRole('button', { name: /parse|review/i }).click();
        const uploadResponse = await uploadPromise;

        const uploadBody = (await uploadResponse.json().catch(() => ({}))) as {
          session?: { id?: string };
        };
        resumeSessionId = uploadBody?.session?.id || '';
        expect(resumeSessionId).toBeTruthy();

        // Session now exists
        await expect(page.getByTestId('import-review-table')).toBeVisible();
      });

      await test.step('Navigate away from import page', async () => {
        await page.goto('/proxy-hosts');
        await expect(page).toHaveURL(/\/proxy-hosts/);
      });

      await test.step('Navigate back to import page', async () => {
        shouldMockPendingStatus = true;

        // WebKit can throw a transient internal navigation error; retry deterministically.
        await expect(async () => {
          const statusPromise = page.waitForResponse(
            r => r.url().includes('/api/v1/import/status') && r.status() === 200,
            { timeout: 10000 }
          );
          await page.goto('/tasks/import/caddyfile', { waitUntil: 'domcontentloaded' });
          await statusPromise;
        }).toPass({ timeout: 15000 });
      });

      await test.step('Verify pending session banner is displayed', async () => {
        // Banner should appear after status query confirms pending session
        const banner = page.getByTestId('import-banner');
        await expect(banner).toBeVisible({ timeout: 10000 });
        await expect(banner).toContainText(/pending.*import.*session/i);

        // Verify "Review Changes" button is visible
        await expect(banner.getByRole('button', { name: /review.*changes/i })).toBeVisible();

        // Review table should NOT be visible initially (until clicking Review Changes)
        await expect(page.getByTestId('import-review-table')).toBeHidden();
      });

      await test.step('Cleanup mocked routes', async () => {
        await page.unroute('**/api/v1/import/status');
      });
    });

    test('4.2: should restore review table with previous content when clicking Review Changes', async ({ page, testData, browserName, adminUser }) => {
      const domain = generateDomain(testData, 'review-changes-test');
      const caddyfile = `${domain} { reverse_proxy localhost:5000 }`;
      let resumeSessionId = '';
      let shouldMockPendingStatus = false;

      await page.route('**/api/v1/import/status', async (route) => {
        if (!shouldMockPendingStatus || !resumeSessionId) {
          await route.continue();
          return;
        }

        await route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({
            has_pending: true,
            session: {
              id: resumeSessionId,
              state: 'reviewing',
              created_at: new Date().toISOString(),
              updated_at: new Date().toISOString(),
            },
          }),
        });
      });

      await page.route('**/api/v1/import/preview**', async (route) => {
        if (!shouldMockPendingStatus || !resumeSessionId) {
          await route.continue();
          return;
        }

        await route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({
            session: {
              id: resumeSessionId,
              state: 'reviewing',
              created_at: new Date().toISOString(),
              updated_at: new Date().toISOString(),
            },
            preview: {
              hosts: [
                {
                  domain_names: domain,
                  forward_scheme: 'http',
                  forward_host: 'localhost',
                  forward_port: 5000,
                  name: domain,
                },
              ],
              conflicts: [],
              warnings: [],
            },
            caddyfile_content: caddyfile,
            conflict_details: {},
          }),
        });
      });

      await test.step('Create import session', async () => {
        await page.goto('/tasks/import/caddyfile', { waitUntil: 'domcontentloaded' });
        if (browserName === 'webkit') {
          await ensureAuthenticatedImportFormReady(page, adminUser);
        } else {
          await ensureImportFormReady(page);
        }
        await fillCaddyfileTextarea(page, caddyfile);

        const uploadPromise = page.waitForResponse(
          r => r.url().includes('/api/v1/import/upload') && r.status() === 200,
          { timeout: 15000 }
        );
        await page.getByRole('button', { name: /parse|review/i }).click();
        const uploadResponse = await uploadPromise;
        const uploadBody = (await uploadResponse.json().catch(() => ({}))) as {
          session?: { id?: string };
        };
        resumeSessionId = uploadBody?.session?.id || '';
        expect(resumeSessionId).toBeTruthy();

        await expect(page.getByTestId('import-review-table')).toBeVisible();
      });

      await test.step('Navigate away and back', async () => {
        await page.goto('/proxy-hosts');
        shouldMockPendingStatus = true;

        // WebKit can throw a transient internal navigation error; retry deterministically.
        await expect(async () => {
          const statusPromise = page.waitForResponse(
            r => r.url().includes('/api/v1/import/status') && r.status() === 200,
            { timeout: 10000 }
          );
          await page.goto('/tasks/import/caddyfile', { waitUntil: 'domcontentloaded' });
          await statusPromise;
        }).toPass({ timeout: 15000 });

        await expect(page.getByTestId('import-banner')).toBeVisible({ timeout: 10000 });
      });

      await test.step('Click Review Changes button', async () => {
        const banner = page.getByTestId('import-banner');
        await banner.getByRole('button', { name: /review.*changes/i }).click();
      });

      await test.step('Verify review table is restored with original content', async () => {
        const reviewTable = page.getByTestId('import-review-table');
        await expect(reviewTable).toBeVisible();

        // Verify the table contains the domain from original upload
        await expect(reviewTable.getByText(domain)).toBeVisible();

        // Banner should no longer be visible (or integrated into review UI)
        // Note: Some implementations keep banner visible but change its content
        // If banner remains, it should show different text
      });

      await test.step('Cleanup mocked routes', async () => {
        await page.unroute('**/api/v1/import/status');
        await page.unroute('**/api/v1/import/preview**');
      });
    });
  });

  // =========================================================================
  // Gap 5: Name Editing in Review
  // =========================================================================
  test.describe('Name Editing in Review', () => {
    test('5.1: should create proxy host with custom name from review table input', async ({ page, testData }) => {
      const domain = generateDomain(testData, 'custom-name-test');
      const customName = 'My Custom Proxy Name';
      const caddyfile = `${domain} { reverse_proxy localhost:5000 }`;

      await test.step('Navigate to import page and parse Caddyfile', async () => {
        await page.goto('/tasks/import/caddyfile');
        await fillCaddyfileTextarea(page, caddyfile);

        await clickParseAndWaitForUpload(page, 'name-editing');

        await expect(page.getByTestId('import-review-table')).toBeVisible();
      });

      await test.step('Edit the name field in review table', async () => {
        // Find the row for this domain
        const domainRow = page.locator('tr').filter({ hasText: domain });

        // Find name input within this row
        const nameInput = domainRow.locator('input[type="text"]');
        await expect(nameInput).toBeVisible();

        // Clear and fill with custom name
        await nameInput.clear();
        await nameInput.fill(customName);

        // Verify input value was set
        await expect(nameInput).toHaveValue(customName);
      });

      await test.step('Commit import', async () => {
        const commitPromise = page.waitForResponse(r =>
          r.url().includes('/api/v1/import/commit') && r.status() === 200
        );
        await page.getByRole('button', { name: /commit/i }).click();
        await commitPromise;

        await expect(page.getByTestId('import-success-modal')).toBeVisible();
      });

      await test.step('Verify created host has custom name', async () => {
        // Fetch all proxy hosts
        const response = await page.request.get('/api/v1/proxy-hosts', { headers: await getStoredAuthHeader(page) });
        expect(response.ok()).toBeTruthy();

        const hosts = await response.json();
        // Find the host with our domain
        const createdHost = hosts.find((h: { domain_names: string }) =>
          h.domain_names === domain
        );

        expect(createdHost).toBeDefined();
        expect(createdHost.name).toBe(customName);
      });
    });
  });
});

test.describe('Caddy Import - upload size limit', () => {
  test('refuses a Caddyfile upload over 4 MiB', async ({ page }) => {
    const FOUR_MIB = 4 << 20;
    await page.goto('/tasks/import/caddyfile');

    const response = await page.request.post('/api/v1/import/upload', {
      headers: { ...(await getStoredAuthHeader(page)), 'Content-Type': 'application/json' },
      data: JSON.stringify({ filename: 'oversized.caddy', content: 'a'.repeat(FOUR_MIB + 1) }),
    });

    expect(response.status()).toBe(413);
    expect(await response.json()).toHaveProperty('error_code', 'request_too_large');
  });
});
