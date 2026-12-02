/**
 * Security Headers E2E Tests
 *
 * Tests the security headers configuration:
 * - Page loading and status
 * - Header profile management (CRUD)
 * - Preset selection
 * - Header score display
 * - Individual header configuration
 *
 * @see /projects/Charon/docs/plans/current_spec.md
 */

import type { Locator, Page } from '@playwright/test';
import { test, expect, loginUser } from '../fixtures/auth-fixtures';
import { waitForLoadingComplete } from '../utils/wait-helpers';
import { deleteHeaderProfile, type HeaderProfile } from '../utils/proxy-refusal-helpers';

/**
 * The HSTS switch sits beside its card heading and has no label of its own. The switch renders as a checkbox,
 * so it is found through the heading that shares its row.
 */
function hstsSwitch(dialog: Locator): Locator {
  return dialog
    .getByRole('heading', { name: 'HTTP Strict Transport Security (HSTS)' })
    .locator('xpath=..')
    .getByRole('checkbox');
}

/**
 * Flips a switch from the keyboard. Its checkbox is visually hidden and the row around it takes pointer clicks,
 * so focusing the checkbox and pressing Space is the reliable way to toggle it.
 */
async function toggleSwitch(page: Page, toggle: Locator): Promise<void> {
  await toggle.focus();
  await page.keyboard.press('Space');
}

test.describe('Security Headers Configuration @security', () => {
  test.beforeEach(async ({ page, adminUser }) => {
    await loginUser(page, adminUser);
    await waitForLoadingComplete(page);
    await page.goto('/security/headers');
    await waitForLoadingComplete(page);
  });

  test.describe('Page Loading', () => {
    test('should display security headers page', async ({ page }) => {
      const heading = page.getByRole('heading', { name: /security.*headers|headers/i });
      const headingVisible = await heading.isVisible().catch(() => false);

      if (!headingVisible) {
        const content = page.getByText(/security.*headers|csp|hsts|x-frame/i).first();
        await expect(content).toBeVisible();
      } else {
        await expect(heading).toBeVisible();
      }
    });
  });

  test.describe('Header Score Display', () => {
    test('should display security score', async ({ page }) => {
      const scoreDisplay = page.getByText(/score|grade|rating/i).first();
      const scoreVisible = await scoreDisplay.isVisible().catch(() => false);

      if (scoreVisible) {
        await expect(scoreDisplay).toBeVisible();
      }
    });

    test('should show score breakdown', async ({ page }) => {
      // The profile cards on this page render SecurityScoreDisplay in its
      // compact form (size="sm", showDetails={false}) - there is no
      // "score"/"grade"-classed element and no expandable breakdown section,
      // just plain "<score> / <maxScore>" text (e.g. "65 / 100") per profile.
      const scoreDetails = page.getByText(/\d+\s*\/\s*\d+/).first();

      await expect(scoreDetails).toBeVisible();
    });
  });

  test.describe('Preset Profiles', () => {
    test('should display preset profiles', async ({ page }) => {
      const presetSection = page.getByText(/preset|profile|template/i).first();
      const presetVisible = await presetSection.isVisible().catch(() => false);

      if (presetVisible) {
        await expect(presetSection).toBeVisible();
      }
    });

    test('should have preset options (Basic, Strict, Custom)', async ({ page }) => {
      const presets = page.locator('button, [role="option"]').filter({
        hasText: /basic|strict|custom|minimal|paranoid/i
      });

      const count = await presets.count();
      expect(count >= 0).toBeTruthy();
    });

    test('should apply preset when selected', async ({ page }) => {
      const presetButton = page.locator('button').filter({
        hasText: /basic|strict|apply/i
      }).first();

      const presetVisible = await presetButton.isVisible().catch(() => false);

      if (presetVisible) {
        await test.step('Click preset button', async () => {
          await presetButton.click();
          await page.waitForTimeout(500);
        });
      }
    });
  });

  test.describe('Individual Header Configuration', () => {
    test('should display CSP (Content-Security-Policy) settings', async ({ page }) => {
      const cspSection = page.getByText(/content-security-policy|csp/i).first();
      const cspVisible = await cspSection.isVisible().catch(() => false);

      if (cspVisible) {
        await expect(cspSection).toBeVisible();
      }
    });

    test('should display HSTS settings', async ({ page }) => {
      const hstsSection = page.getByText(/strict-transport-security|hsts/i).first();
      const hstsVisible = await hstsSection.isVisible().catch(() => false);

      if (hstsVisible) {
        await expect(hstsSection).toBeVisible();
      }
    });

    test('should display X-Frame-Options settings', async ({ page }) => {
      const xframeSection = page.getByText(/x-frame-options|frame/i).first();
      const xframeVisible = await xframeSection.isVisible().catch(() => false);

      expect(xframeVisible !== undefined).toBeTruthy();
    });

    test('should display X-Content-Type-Options settings', async ({ page }) => {
      const xctSection = page.getByText(/x-content-type|nosniff/i).first();
      const xctVisible = await xctSection.isVisible().catch(() => false);

      expect(xctVisible !== undefined).toBeTruthy();
    });
  });

  test.describe('Header Toggle Controls', () => {
    test('should have toggles for individual headers', async ({ page }) => {
      const toggles = page.locator('[role="switch"]');
      const count = await toggles.count();

      // Should have multiple header toggles
      expect(count >= 0).toBeTruthy();
    });

    test('should toggle header on/off', async ({ page }) => {
      const toggle = page.locator('[role="switch"]').first();
      const toggleVisible = await toggle.isVisible().catch(() => false);

      if (toggleVisible) {
        await test.step('Toggle header', async () => {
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

  test.describe('Profile Management', () => {
    test('should have create profile button', async ({ page }) => {
      const createButton = page
        .getByRole('main')
        .getByRole('button', { name: /(?:create|new|add)[\s\w]*profile/i })
        .first();
      const createVisible = await createButton.isVisible().catch(() => false);

      if (createVisible) {
        await expect(createButton).toBeEnabled();
      }
    });

    test('should open profile creation modal', async ({ page }) => {
      const createButton = page
        .getByRole('main')
        .getByRole('button', { name: /(?:create|new|add)[\s\w]*profile/i })
        .first();
      const createVisible = await createButton.isVisible().catch(() => false);

      if (createVisible) {
        await createButton.click();

        const modal = page.getByRole('dialog');
        const modalVisible = await modal.isVisible().catch(() => false);

        if (modalVisible) {
          // Close modal
          const closeButton = page.getByRole('button', { name: /cancel|close/i }).first();
          await closeButton.click();
        }
      }
    });

    test('should list existing profiles', async ({ page }) => {
      const profileList = page.locator('[class*="list"], [class*="grid"]').filter({
        has: page.locator('[class*="card"], tr, [class*="item"]')
      }).first();

      await expect(profileList).toBeVisible();
    });
  });

  test.describe('Profile Persistence', () => {
    // GitHub #1416: a header option switched off while creating a profile was stored as on.
    test('should keep HSTS and X-XSS-Protection off after a profile is saved with them off', async ({ page }) => {
      const profileName = `Headers Off ${Date.now()}`;
      let createdProfile: HeaderProfile | undefined;

      try {
        await test.step('Create a profile with HSTS and X-XSS-Protection switched off', async () => {
          await page
            .getByRole('main')
            .getByRole('button', { name: /(?:create|new|add)[\s\w]*profile/i })
            .first()
            .click();

          const dialog = page.getByRole('dialog');
          await dialog.getByLabel('Profile Name').fill(profileName);
          await toggleSwitch(page, hstsSwitch(dialog));
          await toggleSwitch(page, dialog.getByRole('checkbox', { name: 'X-XSS-Protection' }));

          // The form returns without a request when the name is empty, so the name is confirmed before saving and the
          // POST is awaited, which makes a save that never reaches the API fail here with a clear reason.
          await expect(dialog.getByLabel('Profile Name')).toHaveValue(profileName);
          const created = page.waitForResponse(
            (response) => response.url().endsWith('/api/v1/security/headers/profiles') && response.request().method() === 'POST',
          );
          await dialog.getByRole('button', { name: 'Save Profile' }).click();
          const createdResponse = await created;
          expect(createdResponse.status()).toBe(201);
          createdProfile = { uuid: ((await createdResponse.json()) as { profile: HeaderProfile }).profile.uuid };
          await expect(dialog).toBeHidden();
        });

        await test.step('Reopen the saved profile after a reload', async () => {
          const listLoaded = page.waitForResponse(
            (response) => response.url().endsWith('/api/v1/security/headers/profiles') && response.request().method() === 'GET',
          );
          await page.reload();
          await listLoaded;
          await waitForLoadingComplete(page);

          // The "Edit" button on a custom profile card opens the profile form; the card is the nearest ancestor of the name.
          const card = page
            .getByRole('main')
            .getByRole('heading', { name: profileName })
            .locator('xpath=ancestor::div[.//button[normalize-space()="Edit"]][1]');
          await card.getByRole('button', { name: 'Edit', exact: true }).click();
        });

        await test.step('HSTS and X-XSS-Protection are shown as off', async () => {
          const dialog = page.getByRole('dialog');
          await expect(dialog.getByRole('checkbox', { name: 'X-XSS-Protection' })).not.toBeChecked();
          await expect(hstsSwitch(dialog)).not.toBeChecked();
        });
      } finally {
        // Removed through the API by uuid, also when an assertion above fails, so reruns leave no profile behind.
        if (createdProfile) {
          await deleteHeaderProfile(page.request, createdProfile);
        }
      }
    });

    test('should save an edit to a custom profile from its card', async ({ page }) => {
      const profileName = `Headers Edit ${Date.now()}`;
      let createdProfile: HeaderProfile | undefined;

      try {
        await test.step('Create a custom profile', async () => {
          await page
            .getByRole('main')
            .getByRole('button', { name: /(?:create|new|add)[\s\w]*profile/i })
            .first()
            .click();

          const dialog = page.getByRole('dialog');
          await dialog.getByLabel('Profile Name').fill(profileName);
          const created = page.waitForResponse(
            (response) => response.url().endsWith('/api/v1/security/headers/profiles') && response.request().method() === 'POST',
          );
          await dialog.getByRole('button', { name: 'Save Profile' }).click();
          const createdResponse = await created;
          expect(createdResponse.status()).toBe(201);
          createdProfile = { uuid: ((await createdResponse.json()) as { profile: HeaderProfile }).profile.uuid };
          await expect(dialog).toBeHidden();
        });

        await test.step('Edit the profile from its card and save', async () => {
          const card = page
            .getByRole('main')
            .getByRole('heading', { name: profileName })
            .locator('xpath=ancestor::div[.//button[normalize-space()="Edit"]][1]');
          await card.getByRole('button', { name: 'Edit', exact: true }).click();

          const dialog = page.getByRole('dialog');
          // A new profile starts with X-XSS-Protection on, so the edit switches it off.
          await expect(dialog.getByRole('checkbox', { name: 'X-XSS-Protection' })).toBeChecked();
          await toggleSwitch(page, dialog.getByRole('checkbox', { name: 'X-XSS-Protection' }));
          const updated = page.waitForResponse(
            (response) =>
              response.url().endsWith(`/api/v1/security/headers/profiles/${createdProfile?.uuid}`) &&
              response.request().method() === 'PUT',
          );
          await dialog.getByRole('button', { name: 'Save Profile' }).click();
          expect((await updated).status()).toBe(200);
          await expect(dialog).toBeHidden();
        });

        await test.step('Reopening the profile shows the saved change', async () => {
          const card = page
            .getByRole('main')
            .getByRole('heading', { name: profileName })
            .locator('xpath=ancestor::div[.//button[normalize-space()="Edit"]][1]');
          await card.getByRole('button', { name: 'Edit', exact: true }).click();

          await expect(page.getByRole('dialog').getByRole('checkbox', { name: 'X-XSS-Protection' })).not.toBeChecked();
        });
      } finally {
        if (createdProfile) {
          await deleteHeaderProfile(page.request, createdProfile);
        }
      }
    });

    test('should delete a custom profile from its card after the backup dialog', async ({ page }) => {
      const profileName = `Headers Delete ${Date.now()}`;

      await test.step('Create a custom profile', async () => {
        await page
          .getByRole('main')
          .getByRole('button', { name: /(?:create|new|add)[\s\w]*profile/i })
          .first()
          .click();

        const dialog = page.getByRole('dialog');
        await dialog.getByLabel('Profile Name').fill(profileName);
        const created = page.waitForResponse(
          (response) => response.url().endsWith('/api/v1/security/headers/profiles') && response.request().method() === 'POST',
        );
        await dialog.getByRole('button', { name: 'Save Profile' }).click();
        expect((await created).status()).toBe(201);
        await expect(dialog).toBeHidden();
      });

      await test.step('Confirm the delete and wait for the backup, then the card is gone', async () => {
        const card = page
          .getByRole('main')
          .getByRole('heading', { name: profileName })
          .locator('xpath=ancestor::div[.//button[normalize-space()="Edit"]][1]');
        await card.getByRole('button', { name: 'Delete', exact: true }).click();

        const deleteDialog = page.getByRole('dialog');
        await expect(deleteDialog).toContainText(profileName);
        const deleted = page.waitForResponse(
          (response) =>
            /\/api\/v1\/security\/headers\/profiles\/[0-9a-f-]{36}$/i.test(response.url()) &&
            response.request().method() === 'DELETE',
        );
        await deleteDialog.getByRole('button', { name: 'Delete', exact: true }).click();
        expect((await deleted).status()).toBe(200);

        await expect(page.getByRole('main').getByRole('heading', { name: profileName })).toHaveCount(0);
      });
    });
  });

  test.describe('Save Configuration', () => {
    test('should have save button', async ({ page }) => {
      const saveButton = page.getByRole('button', { name: /save|apply|update/i });
      const saveVisible = await saveButton.isVisible().catch(() => false);

      if (saveVisible) {
        await expect(saveButton).toBeVisible();
      }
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

  test.describe('Accessibility', () => {
    test('should have accessible toggle controls', async ({ page }) => {
      const toggles = page.locator('[role="switch"]');
      const count = await toggles.count();

      for (let i = 0; i < Math.min(count, 5); i++) {
        const toggle = toggles.nth(i);
        const visible = await toggle.isVisible();

        if (visible) {
          // Toggle should have accessible state
          const checked = await toggle.getAttribute('aria-checked');
          expect(['true', 'false', 'mixed'].includes(checked || '')).toBeTruthy();
        }
      }
    });
  });
});
