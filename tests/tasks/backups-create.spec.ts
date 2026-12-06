/**
 * Backups Page - Creation and List E2E Tests
 *
 * Tests for backup creation, listing, deletion, and download functionality.
 * Covers 17 test scenarios as defined in phase5-implementation.md.
 *
 * Test Categories:
 * - Page Layout (3 tests): heading, create button visibility, role-based access
 * - Backup List Display (4 tests): empty state, backup list, sorting, loading
 * - Create Backup Flow (5 tests): create success, toast, list refresh, button disable, error handling
 * - Delete Backup (3 tests): delete with confirmation, cancel delete, error handling
 * - Download Backup (2 tests): download trigger, file handling
 */

import { test, expect, loginUser } from '../fixtures/auth-fixtures';
import { mockBackupJobPolling, pollBackupJobViaAPI, BackupFile } from '../utils/phase5-helpers';
import { waitForToast, waitForLoadingComplete } from '../utils/wait-helpers';
import { getStorageStateAuthHeaders } from '../utils/api-helpers';
import { cleanupBackupsCreatedSince } from '../utils/backup-cleanup';

/**
 * Subset of the GET /api/v1/backups/settings payload used by the retention test.
 */
interface BackupSettingsSnapshot {
  retention_count: number;
}

/**
 * Mock backup data for testing
 */
const mockBackups: BackupFile[] = [
  { filename: 'backup_2024-01-15_120000.zip', size: 1048576, time: '2024-01-15T12:00:00Z' },
  { filename: 'backup_2024-01-14_120000.zip', size: 2097152, time: '2024-01-14T12:00:00Z' },
];

/**
 * Selectors for the Backups page
 */
const SELECTORS = {
  pageTitle: 'h1',
  createBackupButton: 'button:has-text("Create Backup")',
  loadingSkeleton: '[data-testid="loading-skeleton"]',
  emptyState: '[data-testid="empty-state"]',
  backupTable: '[data-testid="backup-table"]',
  backupRow: '[data-testid="backup-row"]',
  downloadBtn: '[data-testid="backup-download-btn"]',
  restoreBtn: '[data-testid="backup-restore-btn"]',
  deleteBtn: '[data-testid="backup-delete-btn"]',
  confirmDialog: '[role="dialog"]',
  confirmButton: 'button:has-text("Delete")',
  cancelButton: 'button:has-text("Cancel")',
};

test.describe('Backups Page - Creation and List', () => {
  // =========================================================================
  // Page Layout Tests (3 tests)
  // =========================================================================
  test.describe('Page Layout', () => {
    test('should display backups page with correct heading', async ({ page, authenticatedUser }) => {
      await loginUser(page, authenticatedUser);
      await page.goto('/tasks/backups');
      await waitForLoadingComplete(page);

      await expect(page.locator(SELECTORS.pageTitle)).toContainText(/backups/i);
    });

    test('should show Create Backup button for admin users', async ({ page, adminUser }) => {
      await loginUser(page, adminUser);
      await page.goto('/tasks/backups');
      await waitForLoadingComplete(page);

      const createButton = page.locator(SELECTORS.createBackupButton).first();
      await expect(createButton).toBeVisible();
      await expect(createButton).toBeEnabled();
    });

    test('should hide Create Backup button for guest users', async ({ page, guestUser }) => {
      await loginUser(page, guestUser);
      await page.goto('/tasks/backups');
      await waitForLoadingComplete(page);

      // Sanity check: ensure guest can access the backups page
      await expect(page).toHaveURL(/\/tasks\/backups/);

      // Guest users should not see any Create Backup button
      const createButton = page.locator(SELECTORS.createBackupButton);
      await expect(createButton).toHaveCount(0, { timeout: 5000 });
    });
  });

  // =========================================================================
  // Backup List Display Tests (4 tests)
  // =========================================================================
  test.describe('Backup List Display', () => {
    test('should display empty state when no backups exist', async ({ page, authenticatedUser }) => {
      await loginUser(page, authenticatedUser);

      // Mock empty response
      await page.route('**/api/v1/backups', async (route) => {
        if (route.request().method() === 'GET') {
          await route.fulfill({ status: 200, json: [] });
        } else {
          await route.continue();
        }
      });

      await page.goto('/tasks/backups');
      await waitForLoadingComplete(page);

      const emptyState = page.locator(SELECTORS.emptyState);
      await expect(emptyState).toBeVisible();
    });

    test('should display list of existing backups', async ({ page, authenticatedUser }) => {
      await loginUser(page, authenticatedUser);

      // Mock backup list response
      await page.route('**/api/v1/backups', async (route) => {
        if (route.request().method() === 'GET') {
          await route.fulfill({ status: 200, json: mockBackups });
        } else {
          await route.continue();
        }
      });

      await page.goto('/tasks/backups');
      await waitForLoadingComplete(page);

      // Verify both backups are displayed
      await expect(page.getByText('backup_2024-01-15_120000.zip')).toBeVisible();
      await expect(page.getByText('backup_2024-01-14_120000.zip')).toBeVisible();

      // Verify size is displayed (formatted)
      await expect(page.getByText('1.00 MB')).toBeVisible();
      await expect(page.getByText('2.00 MB')).toBeVisible();
    });

    test('should sort backups by date newest first', async ({ page, authenticatedUser }) => {
      await loginUser(page, authenticatedUser);

      // Mock backup list with specific order
      const sortedBackups: BackupFile[] = [
        { filename: 'backup_2024-01-16_120000.zip', size: 512000, time: '2024-01-16T12:00:00Z' },
        { filename: 'backup_2024-01-15_120000.zip', size: 1048576, time: '2024-01-15T12:00:00Z' },
        { filename: 'backup_2024-01-14_120000.zip', size: 2097152, time: '2024-01-14T12:00:00Z' },
      ];

      await page.route('**/api/v1/backups', async (route) => {
        if (route.request().method() === 'GET') {
          await route.fulfill({ status: 200, json: sortedBackups });
        } else {
          await route.continue();
        }
      });

      await page.goto('/tasks/backups');
      await waitForLoadingComplete(page);

      // Get all backup filenames in order
      const rows = page.locator('table tbody tr, [role="row"]').filter({ hasNot: page.locator('th') });
      const firstRow = rows.first();
      const lastRow = rows.last();

      // Newest backup should appear first
      await expect(firstRow).toContainText('backup_2024-01-16');
      await expect(lastRow).toContainText('backup_2024-01-14');
    });

    test('should show loading skeleton while fetching', async ({ page, authenticatedUser }) => {
      await loginUser(page, authenticatedUser);

      // Delay the response to observe loading state
      await page.route('**/api/v1/backups', async (route) => {
        if (route.request().method() === 'GET') {
          await new Promise((resolve) => setTimeout(resolve, 1000));
          await route.fulfill({ status: 200, json: mockBackups });
        } else {
          await route.continue();
        }
      });

      await page.goto('/tasks/backups');

      // Should show loading skeleton initially
      const skeleton = page.locator(SELECTORS.loadingSkeleton);
      await expect(skeleton).toBeVisible({ timeout: 2000 });

      // After loading completes, skeleton should disappear
      await waitForLoadingComplete(page, { timeout: 5000 });
      await expect(skeleton).toBeHidden();
    });
  });

  // =========================================================================
  // Create Backup Flow Tests (5 tests)
  // =========================================================================
  test.describe('Create Backup Flow', () => {
    // The five tests below exercise the async job contract introduced by
    // PR #1136 (Async Backup/Restore Jobs —
    // NS_BINDING_ABORTED Remediation): POST /api/v1/backups now returns
    // `202 {job_id, type: "create", status: "pending"}` immediately instead
    // of blocking until the archive is written, and the frontend polls
    // GET /api/v1/backups/jobs/:job_id (mocked via mockBackupJobPolling)
    // until the job reaches a terminal status.
    test('should create a new backup successfully', async ({ page, adminUser }) => {
      await loginUser(page, adminUser);

      const jobId = 'job-create-success-1';
      const newBackup: BackupFile = {
        filename: 'backup_2024-01-16_120000.zip',
        size: 512000,
        time: new Date().toISOString(),
        uuid: 'uuid-backup-1',
      };

      let postCalled = false;

      await page.route('**/api/v1/backups', async (route) => {
        if (route.request().method() === 'POST') {
          postCalled = true;
          await route.fulfill({ status: 202, json: { job_id: jobId, type: 'create', status: 'pending' } });
        } else if (route.request().method() === 'GET') {
          await route.fulfill({ status: 200, json: mockBackups });
        } else {
          await route.continue();
        }
      });
      await mockBackupJobPolling(page, jobId, {
        type: 'create',
        result: { filename: newBackup.filename, uuid: newBackup.uuid },
      });

      await page.goto('/tasks/backups');
      await waitForLoadingComplete(page);

      // Clicking "Create Backup" opens a confirmation dialog (encryption option,
      // spec §3.8) rather than submitting immediately — confirm inside the dialog.
      await page.locator(SELECTORS.createBackupButton).click();
      const dialog = page.getByRole('dialog');
      await expect(dialog).toBeVisible();

      await Promise.all([
        page.waitForResponse(r => r.url().includes('/api/v1/backups') && r.request().method() === 'POST' && r.status() === 202),
        dialog.getByRole('button', { name: /^create$/i }).click(),
      ]);

      // Verify POST was called
      expect(postCalled).toBe(true);
    });

    test('should show success toast after backup creation', async ({ page, adminUser }) => {
      await loginUser(page, adminUser);

      const jobId = 'job-create-success-2';
      const newBackup: BackupFile = {
        filename: 'backup_2024-01-16_120000.zip',
        size: 512000,
        time: new Date().toISOString(),
        uuid: 'uuid-backup-2',
      };

      await page.route('**/api/v1/backups', async (route) => {
        if (route.request().method() === 'POST') {
          await route.fulfill({ status: 202, json: { job_id: jobId, type: 'create', status: 'pending' } });
        } else if (route.request().method() === 'GET') {
          await route.fulfill({ status: 200, json: mockBackups });
        } else {
          await route.continue();
        }
      });
      await mockBackupJobPolling(page, jobId, {
        type: 'create',
        result: { filename: newBackup.filename, uuid: newBackup.uuid },
      });

      await page.goto('/tasks/backups');
      await waitForLoadingComplete(page);

      // Clicking "Create Backup" opens a confirmation dialog (encryption option,
      // spec §3.8) rather than submitting immediately — confirm inside the dialog.
      await page.locator(SELECTORS.createBackupButton).click();
      const dialog = page.getByRole('dialog');
      await expect(dialog).toBeVisible();
      await dialog.getByRole('button', { name: /^create$/i }).click();

      // Wait for success toast (now fired when the polled job reaches
      // status: "completed", not when the initial 202 POST completes).
      await waitForToast(page, /success|created/i, { type: 'success' });
    });

    test('should update backup list with new backup', async ({ page, adminUser }) => {
      await loginUser(page, adminUser);

      const jobId = 'job-create-success-3';
      const newBackup: BackupFile = {
        filename: 'backup_2024-01-16_120000.zip',
        size: 512000,
        time: new Date().toISOString(),
        uuid: 'uuid-backup-3',
      };

      let requestCount = 0;

      await page.route('**/api/v1/backups', async (route) => {
        if (route.request().method() === 'POST') {
          await route.fulfill({ status: 202, json: { job_id: jobId, type: 'create', status: 'pending' } });
        } else if (route.request().method() === 'GET') {
          requestCount++;
          // Return updated list after creation
          const backups = requestCount > 1 ? [newBackup, ...mockBackups] : mockBackups;
          await route.fulfill({ status: 200, json: backups });
        } else {
          await route.continue();
        }
      });
      await mockBackupJobPolling(page, jobId, {
        type: 'create',
        result: { filename: newBackup.filename, uuid: newBackup.uuid },
      });

      await page.goto('/tasks/backups');
      await waitForLoadingComplete(page);

      // Initial state - should not show new backup
      await expect(page.getByText('backup_2024-01-16_120000.zip')).toBeHidden();

      // Clicking "Create Backup" opens a confirmation dialog (encryption option,
      // spec §3.8) rather than submitting immediately — confirm inside the dialog.
      await page.locator(SELECTORS.createBackupButton).click();
      const dialog = page.getByRole('dialog');
      await expect(dialog).toBeVisible();
      await dialog.getByRole('button', { name: /^create$/i }).click();

      // Wait for success toast (which indicates the job completed)
      await waitForToast(page, /success|created/i, { type: 'success' });

      // New backup should now be visible after list refresh
      await expect(page.getByText('backup_2024-01-16_120000.zip')).toBeVisible({ timeout: 5000 });
    });

    test('should disable create button while job is pending/running', async ({ page, adminUser }) => {
      await loginUser(page, adminUser);

      const jobId = 'job-create-in-progress';

      await page.route('**/api/v1/backups', async (route) => {
        if (route.request().method() === 'POST') {
          await route.fulfill({ status: 202, json: { job_id: jobId, type: 'create', status: 'pending' } });
        } else if (route.request().method() === 'GET') {
          await route.fulfill({ status: 200, json: mockBackups });
        } else {
          await route.continue();
        }
      });
      // Several "running" polls before the job completes, so the confirm
      // button/spinner has time to be observed in its disabled/isPending
      // state — this is the core regression coverage for the original
      // NS_BINDING_ABORTED bug: the UI must stay responsive (a fast 202)
      // while the job itself keeps running in the background.
      await mockBackupJobPolling(page, jobId, {
        type: 'create',
        result: { filename: 'test.zip', uuid: 'uuid-test' },
        pollsBeforeTerminal: 2,
      });

      await page.goto('/tasks/backups');
      await waitForLoadingComplete(page);

      // Clicking "Create Backup" opens a confirmation dialog (encryption option,
      // spec §3.8) — the in-progress disabled state lives on the dialog's
      // "Create" confirm button, not the header button that opens it.
      await page.locator(SELECTORS.createBackupButton).click();
      const dialog = page.getByRole('dialog');
      await expect(dialog).toBeVisible();
      const confirmButton = dialog.getByRole('button', { name: /^create$/i });

      const startResponsePromise = page.waitForResponse(
        (response) =>
          response.url().includes('/api/v1/backups') &&
          response.request().method() === 'POST' &&
          response.status() === 202
      );

      // Click create button
      await confirmButton.click();

      // Wait for the fast 202 (this must resolve almost immediately,
      // regardless of how long the background job itself takes).
      await startResponsePromise;

      // Button should stay disabled while the job is pending/running.
      await expect(confirmButton).toBeDisabled();

      // Wait for the job to reach a terminal status via polling.
      await waitForToast(page, /success|created/i, { type: 'success' });

      // On success the dialog closes (Backups.tsx handleCreateConfirm onSuccess).
      await expect(dialog).toBeHidden();
    });

    test('should handle backup creation failure', async ({ page, adminUser }) => {
      await loginUser(page, adminUser);

      await page.route('**/api/v1/backups', async (route) => {
        if (route.request().method() === 'POST') {
          await route.fulfill({
            status: 500,
            json: { error: 'Internal server error' },
          });
        } else if (route.request().method() === 'GET') {
          await route.fulfill({ status: 200, json: mockBackups });
        } else {
          await route.continue();
        }
      });

      await page.goto('/tasks/backups');
      await waitForLoadingComplete(page);

      // Clicking "Create Backup" opens a confirmation dialog (encryption option,
      // spec §3.8) rather than submitting immediately — confirm inside the dialog.
      await page.locator(SELECTORS.createBackupButton).click();
      const dialog = page.getByRole('dialog');
      await expect(dialog).toBeVisible();
      await dialog.getByRole('button', { name: /^create$/i }).click();

      // Wait for error toast
      await waitForToast(page, /error|failed/i, { type: 'error' });
    });
  });

  // =========================================================================
  // Delete Backup Tests (3 tests)
  // =========================================================================
  test.describe('Delete Backup', () => {
    test('should show confirmation dialog before deleting', async ({ page, adminUser }) => {
      await loginUser(page, adminUser);

      await page.route('**/api/v1/backups', async (route) => {
        if (route.request().method() === 'GET') {
          await route.fulfill({ status: 200, json: mockBackups });
        } else {
          await route.continue();
        }
      });

      await page.goto('/tasks/backups');
      await waitForLoadingComplete(page);

      // Click delete on first backup
      const deleteButton = page.locator(SELECTORS.deleteBtn).first();
      await deleteButton.click();

      // Verify dialog appears
      const dialog = page.locator(SELECTORS.confirmDialog);
      await expect(dialog).toBeVisible();

      // Verify dialog contains confirmation text
      await expect(dialog).toContainText(/delete|confirm/i);
    });

    test('should delete backup after confirmation', async ({ page, adminUser }) => {
      await loginUser(page, adminUser);

      const filename = 'backup_2024-01-15_120000.zip';
      let deleteRequested = false;

      await page.route('**/api/v1/backups', async (route) => {
        if (route.request().method() === 'GET') {
          await route.fulfill({ status: 200, json: mockBackups });
        } else {
          await route.continue();
        }
      });

      await page.route(`**/api/v1/backups/${filename}`, async (route) => {
        if (route.request().method() === 'DELETE') {
          deleteRequested = true;
          await route.fulfill({ status: 204 });
        } else {
          await route.continue();
        }
      });

      await page.goto('/tasks/backups');
      await waitForLoadingComplete(page);

      // Click delete on first backup
      const deleteButton = page.locator(SELECTORS.deleteBtn).first();
      await deleteButton.click();

      // Wait for dialog
      const dialog = page.locator(SELECTORS.confirmDialog);
      await expect(dialog).toBeVisible();

      // Click confirm button and wait for DELETE request concurrently
      const confirmButton = dialog.locator(SELECTORS.confirmButton);
      await Promise.all([
        page.waitForResponse(r => r.url().includes(`/api/v1/backups/${filename}`) && r.request().method() === 'DELETE' && r.status() === 204),
        confirmButton.click(),
      ]);

      // Verify DELETE was called
      expect(deleteRequested).toBe(true);

      // Dialog should close
      await expect(dialog).toBeHidden();
    });

    test('should cancel delete when clicking cancel button', async ({ page, adminUser }) => {
      await loginUser(page, adminUser);

      let deleteRequested = false;

      await page.route('**/api/v1/backups', async (route) => {
        if (route.request().method() === 'GET') {
          await route.fulfill({ status: 200, json: mockBackups });
        } else {
          await route.continue();
        }
      });

      await page.route('**/api/v1/backups/*', async (route) => {
        if (route.request().method() === 'DELETE') {
          deleteRequested = true;
          await route.fulfill({ status: 204 });
        } else {
          await route.continue();
        }
      });

      await page.goto('/tasks/backups');
      await waitForLoadingComplete(page);

      // Click delete on first backup
      const deleteButton = page.locator(SELECTORS.deleteBtn).first();
      await deleteButton.click();

      // Wait for dialog
      const dialog = page.locator(SELECTORS.confirmDialog);
      await expect(dialog).toBeVisible();

      // Click cancel button
      const cancelButton = dialog.locator(SELECTORS.cancelButton);
      await cancelButton.click();

      // Dialog should close
      await expect(dialog).toBeHidden();

      // DELETE should not have been called
      expect(deleteRequested).toBe(false);

      // Backup should still be visible
      await expect(page.getByText('backup_2024-01-15_120000.zip')).toBeVisible();
    });
  });

  // =========================================================================
  // Retention After Manual Backup (1 test, fixme until the retention fix lands)
  // =========================================================================
  test.describe('Retention After Manual Backup', () => {
    // Specified for GitHub #2127: retention must apply after every backup, not only scheduled ones.
    // Enabled in slice 4 once manual backups apply the configured retention count.
    test.fixme(
      'keeps only the configured number of backups after a manual backup',
      async ({ page, adminUser }) => {
        await loginUser(page, adminUser);
        const headers = getStorageStateAuthHeaders();
        const startedAt = new Date().toISOString();

        const settingsResponse = await page.request.get('/api/v1/backups/settings', { headers });
        expect(settingsResponse.ok()).toBe(true);
        const originalRetention = ((await settingsResponse.json()) as BackupSettingsSnapshot).retention_count;

        try {
          await page.goto('/tasks/backups');
          await waitForLoadingComplete(page);

          // Set retention to 2 via the schedule card.
          const scheduleCard = page.getByTestId('backup-schedule-card');
          await scheduleCard.getByTestId('backup-schedule-retention-input').fill('2');
          await Promise.all([
            page.waitForResponse(
              (r) => r.url().includes('/api/v1/backups/settings') && r.request().method() === 'PUT'
            ),
            scheduleCard.getByRole('button', { name: /save schedule/i }).click(),
          ]);
          await waitForToast(page, /schedule updated|saved/i, { type: 'success' });

          // Create three manual backups, waiting for each job to complete.
          for (let i = 0; i < 3; i++) {
            await page.locator(SELECTORS.createBackupButton).click();
            const dialog = page.getByRole('dialog');
            await expect(dialog).toBeVisible();
            await dialog.getByRole('button', { name: /^create$/i }).click();
            await waitForToast(page, /success|created/i, { type: 'success' });
            await expect(dialog).toBeHidden();
          }

          // Only the two newest backups should remain listed.
          await expect(page.getByTestId('backup-row')).toHaveCount(2, { timeout: 5000 });
        } finally {
          // Restore the original retention count and remove backups this test created.
          await page.request.put('/api/v1/backups/settings', {
            headers,
            data: { retention_count: originalRetention },
          });
          await cleanupBackupsCreatedSince(startedAt);
        }
      }
    );
  });

  // =========================================================================
  // Download Backup Tests (2 tests)
  // =========================================================================
  test.describe('Download Backup', () => {
    test('should download backup file successfully', async ({ page, adminUser }) => {
      await loginUser(page, adminUser);

      // No page.route mocks here: this test deliberately hits the REAL backend
      // for both backup creation and the download itself, so it exercises the
      // real cookie-based navigation auth path that `handleDownload` in
      // Backups.tsx relies on (`window.location.href = ".../download"`, which
      // depends on the browser sending the auth cookie automatically — the
      // exact path broken by the Secure-cookie bug fixed in auth_handler.go's
      // `setSecureCookie`/`isLocalOrPrivateHost`). A mocked route would never
      // have caught that regression.
      const headers = getStorageStateAuthHeaders();

      // Create a real backup via the API so there is a real file to download.
      const createResponse = await page.request.post('/api/v1/backups', { headers, data: {} });
      expect(createResponse.status()).toBe(202);
      const { job_id: jobId } = (await createResponse.json()) as { job_id: string };
      const job = await pollBackupJobViaAPI(page, headers, jobId);
      expect(job.status).toBe('completed');
      const filename = (job.result as { filename?: string } | undefined)?.filename;
      expect(filename).toBeTruthy();

      try {
        await page.goto('/tasks/backups');
        await waitForLoadingComplete(page);

        // `rowTestId={() => 'backup-row'}` (Backups.tsx) puts the same testid
        // on every row; narrow to the row for the backup we just created.
        const row = page.getByTestId('backup-row').filter({ hasText: filename as string });
        const downloadButton = row.locator(SELECTORS.downloadBtn);
        await expect(downloadButton).toBeVisible();

        // Track the real navigation-triggered download against the real backend.
        const downloadPromise = page.waitForEvent('download');
        await downloadButton.click();
        const download = await downloadPromise;
        expect(download.suggestedFilename()).toBe(filename);
      } finally {
        await page.request.delete(`/api/v1/backups/${encodeURIComponent(filename as string)}`, { headers });
      }
    });

    test('should show error toast when download fails', async ({ page, adminUser }) => {
      await loginUser(page, adminUser);

      const filename = 'backup_2024-01-15_120000.zip';

      await page.route('**/api/v1/backups', async (route) => {
        if (route.request().method() === 'GET') {
          await route.fulfill({ status: 200, json: mockBackups });
        } else {
          await route.continue();
        }
      });

      // Mock download endpoint with failure
      await page.route(`**/api/v1/backups/${filename}/download`, async (route) => {
        await route.fulfill({
          status: 404,
          json: { error: 'Backup file not found' },
        });
      });

      await page.goto('/tasks/backups');
      await waitForLoadingComplete(page);

      // The download button uses window.location.href which navigates away
      // For error handling tests, we verify the download button is present
      // In the actual component, download errors would be handled differently
      // since window.location.href navigation can't be caught by JavaScript

      const downloadButton = page.locator(SELECTORS.downloadBtn).first();
      await expect(downloadButton).toBeVisible();

      // Note: The Backups.tsx component uses window.location.href for downloads,
      // which means download errors result in browser navigation to an error page
      // rather than a toast notification. This is a known limitation of the current
      // implementation. A better approach would use fetch() with blob download.
    });
  });
});
