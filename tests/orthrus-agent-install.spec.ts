import { test, expect } from './fixtures/test';
import { getStorageStateAuthHeaders, waitForAPIHealth } from './utils/api-helpers';
import { waitForLoadingComplete } from './utils/wait-helpers';

const REMOTE_SERVERS_API = '**/api/v1/remote-servers*';
const HECATE_STATUS_API = '**/api/v1/hecate/status*';
const ORTHRUS_AGENTS_API = '**/api/v1/orthrus/agents';
const ORTHRUS_AGENT_SNIPPETS_API = '**/api/v1/orthrus/agents/*/snippets';

const MOCK_AGENT_UUID = 'dddddddd-0000-0000-0000-000000000099';
const MOCK_AUTH_KEY = 'ch_orthrus_test_key_abcdef1234567890abcdef';
const MOCK_AGENT_NAME = 'My Test Orthrus Agent';

// Snippets use the same shape the backend emits: the `<AUTH_KEY>` placeholder
// (never the real key) and a key file mounted as a secret.
const MOCK_SNIPPETS = {
  docker_compose: [
    "# Save the auth key next to this file first (Charon shows it only once):",
    "#   printf '%s' '<AUTH_KEY>' > orthrus_auth_key && chmod 600 orthrus_auth_key",
    'services:',
    '  orthrus:',
    '    image: ghcr.io/charon/orthrus:latest',
    '    environment:',
    '      - ORTHRUS_AUTH_KEY_FILE=/run/secrets/orthrus_auth_key',
    '    secrets:',
    '      - orthrus_auth_key',
    'secrets:',
    '  orthrus_auth_key:',
    '    file: ./orthrus_auth_key',
  ].join('\n'),
  kubernetes_daemonset: [
    "# Create the Secret first (Charon shows the key only once):",
    "#   kubectl create secret generic orthrus-auth-key --from-literal=auth-key='<AUTH_KEY>'",
    'apiVersion: apps/v1',
    'kind: DaemonSet',
    'metadata:',
    '  name: orthrus',
    'spec:',
    '  template:',
    '    spec:',
    '      containers:',
    '        - name: agent',
    '          env:',
    '            - name: ORTHRUS_AUTH_KEY_FILE',
    '              value: "/var/run/secrets/orthrus/auth-key"',
  ].join('\n'),
};

/**
 * Provisions an agent through the UI on /hecate/agent and returns the install wizard.
 * Routes must be registered by the caller before this runs.
 */
async function provisionThroughDialog(page: import('@playwright/test').Page, agentName: string) {
  // Provisioning + the install wizard live on /hecate/agent (HecateAgent.tsx),
  // not on /remote-servers — RemoteServerForm's "agent" connection mode only
  // attaches an already-provisioned agent (see ConnectionTypeSelector.tsx),
  // it does not provision new ones.
  await page.goto('/hecate/agent');
  await waitForLoadingComplete(page);

  await page.getByRole('button', { name: /provision new agent/i }).click();

  const provisionDialog = page.getByRole('dialog');
  await expect(provisionDialog).toBeVisible({ timeout: 5000 });

  await provisionDialog.locator('#provision-name').fill(agentName);

  // Scoped to the dialog: the page's own "Provision New Agent" trigger button
  // shares the exact same accessible name as this dialog's submit button.
  await provisionDialog.getByRole('button', { name: /provision new agent/i }).click();

  // The provision dialog closes and the install wizard opens in the same
  // batched state update, but the Dialog exit/enter animation (Dialog.tsx,
  // data-[state=open|closed]:animate-in/out) can transiently keep both
  // role="dialog" nodes mounted — filter on content instead of relying on
  // there being exactly one `dialog` role element.
  const wizardDialog = page.getByRole('dialog').filter({ hasText: /install orthrus agent/i });
  await expect(wizardDialog).toBeVisible({ timeout: 8000 });

  return wizardDialog;
}

async function openOrthrusWizard(page: import('@playwright/test').Page) {
  await page.route(REMOTE_SERVERS_API, (route) => route.fulfill({ json: [] }));
  await page.route(HECATE_STATUS_API, (route) => route.fulfill({ json: [] }));
  await page.route(ORTHRUS_AGENT_SNIPPETS_API, (route) => route.fulfill({ json: MOCK_SNIPPETS }));
  await page.route(ORTHRUS_AGENTS_API, async (route) => {
    if (route.request().method() === 'POST') {
      await route.fulfill({
        json: {
          agent: { uuid: MOCK_AGENT_UUID, name: MOCK_AGENT_NAME, enabled: true },
          auth_key: MOCK_AUTH_KEY,
        },
      });
    } else {
      await route.fulfill({ json: [] });
    }
  });

  return provisionThroughDialog(page, MOCK_AGENT_NAME);
}

// Mirrors services.agentImageTag (backend/internal/services/orthrus_service.go) so the
// expected tag is derived from the version the running backend reports. Plain X.Y.Z
// maps to its own tag; +dev./+nightly. map to their channel tags; anything else
// (pre-releases, PR/local builds, unparsable versions) falls back to latest.
const AGENT_IMAGE_REPO = 'styxworks/orthrus';
const NO_RELEASE_NOTE =
  'This Charon build has no release version; use the agent tag that matches your Charon release.';

function expectedAgentImage(version: string): { tag: string; note: string } {
  if (/^\d+\.\d+\.\d+$/.test(version)) {
    return { tag: version, note: '' };
  }
  const channel = version.match(/^\d+\.\d+\.\d+\+(dev|nightly)\.[^+]+$/)?.[1];
  if (channel === 'dev') {
    return { tag: 'dev', note: 'Development build: this tag follows the development branch.' };
  }
  if (channel === 'nightly') {
    return { tag: 'nightly', note: 'Nightly build: this tag follows the nightly channel.' };
  }
  return { tag: 'latest', note: NO_RELEASE_NOTE };
}

const isProvisionResponse = (response: import('@playwright/test').Response) =>
  response.request().method() === 'POST' && new URL(response.url()).pathname === '/api/v1/orthrus/agents';

test.describe('Orthrus Agent Install Wizard', () => {
  test.beforeEach(async ({ request }) => {
    await waitForAPIHealth(request);
  });

  test.describe('Dialog Structure and Accessibility', () => {
    test('should display wizard dialog with correct title after provisioning', async ({ page }) => {
      const dialog = await openOrthrusWizard(page);

      await test.step('Verify dialog title is "Install Orthrus Agent"', async () => {
        const dialogTitle = dialog.getByRole('heading', { name: /install orthrus agent/i });
        await expect(dialogTitle).toBeVisible({ timeout: 5000 });
      });
    });

    test('should display authentication key in read-only input', async ({ page }) => {
      const dialog = await openOrthrusWizard(page);

      await test.step('Verify auth key input has correct value', async () => {
        const authKeyInput = dialog.locator('#auth-key-input');
        await expect(authKeyInput).toBeVisible({ timeout: 5000 });
        await expect(authKeyInput).toHaveValue(MOCK_AUTH_KEY);
      });

      await test.step('Verify auth key input is read-only', async () => {
        const authKeyInput = dialog.locator('#auth-key-input');
        await expect(authKeyInput).toHaveAttribute('readonly', '');
      });

      await test.step('Verify auth key input has accessible label', async () => {
        const authKeyInput = dialog.locator('#auth-key-input');
        const ariaLabel = await authKeyInput.getAttribute('aria-label');
        expect(ariaLabel).toMatch(/authentication key/i);
      });
    });

    test('should display "shown only once" warning for auth key', async ({ page }) => {
      const dialog = await openOrthrusWizard(page);

      await test.step('Verify one-time key warning is visible', async () => {
        await expect(dialog.getByText(/shown only once/i)).toBeVisible({ timeout: 5000 });
      });
    });

    test('should have accessible Copy authentication key button', async ({ page }) => {
      const dialog = await openOrthrusWizard(page);

      await test.step('Verify copy auth key button is accessible', async () => {
        const copyKeyButton = dialog.getByRole('button', { name: /copy authentication key/i });
        await expect(copyKeyButton).toBeVisible({ timeout: 5000 });
      });
    });

    test('should have accessible Done button to close wizard', async ({ page }) => {
      const dialog = await openOrthrusWizard(page);

      await test.step('Verify Done button is visible', async () => {
        const doneButton = dialog.getByRole('button', { name: /done/i });
        await expect(doneButton).toBeVisible({ timeout: 5000 });
      });

      await test.step('Done button closes the dialog', async () => {
        const doneButton = dialog.getByRole('button', { name: /done/i });
        await doneButton.click();
        await expect(dialog).not.toBeVisible({ timeout: 5000 });
      });
    });
  });

  test.describe('Install Tabs Navigation', () => {
    test('should display the two installation method tabs', async ({ page }) => {
      const dialog = await openOrthrusWizard(page);

      await test.step('Verify both tabs are present', async () => {
        const tabList = dialog.getByRole('tablist');
        await expect(tabList).toBeVisible({ timeout: 5000 });

        await expect(dialog.getByRole('tab', { name: /docker compose/i })).toBeVisible();
        await expect(dialog.getByRole('tab', { name: /^kubernetes$/i })).toBeVisible();
        await expect(dialog.getByRole('tab')).toHaveCount(2);
      });
    });

    test('Docker Compose tab is selected by default', async ({ page }) => {
      const dialog = await openOrthrusWizard(page);

      await test.step('Verify Docker Compose tab is active by default', async () => {
        const dockerTab = dialog.getByRole('tab', { name: /docker compose/i });
        await expect(dockerTab).toHaveAttribute('data-state', 'active');
      });

      await test.step('Verify Docker Compose snippet content is shown', async () => {
        const activePanel = dialog.locator('[role="tabpanel"][data-state="active"]');
        await expect(activePanel).toBeVisible({ timeout: 5000 });
        await expect(activePanel.getByText(/services:/i)).toBeVisible();
      });
    });

    test('Kubernetes tab shows kubernetes snippet content', async ({ page }) => {
      const dialog = await openOrthrusWizard(page);

      await test.step('Click Kubernetes tab', async () => {
        await dialog.getByRole('tab', { name: /^kubernetes$/i }).click();
      });

      await test.step('Verify kubernetes snippet content is displayed', async () => {
        const activePanel = dialog.locator('[role="tabpanel"][data-state="active"]');
        await expect(activePanel).toBeVisible({ timeout: 5000 });
        await expect(activePanel.getByText(/DaemonSet|daemonset|apiVersion/i)).toBeVisible();
      });
    });

    test('Copy snippet button is accessible in each tab', async ({ page }) => {
      const dialog = await openOrthrusWizard(page);
      const tabs = [
        { name: /docker compose/i },
        { name: /^kubernetes$/i },
      ];

      for (const tab of tabs) {
        await test.step(`Verify Copy snippet button is accessible on ${tab.name} tab`, async () => {
          await dialog.getByRole('tab', tab).click();
          const copySnippetButton = dialog.getByRole('button', { name: /copy snippet/i });
          await expect(copySnippetButton).toBeVisible({ timeout: 3000 });
        });
      }
    });
  });

  test.describe('Snippet Content Validation', () => {
    test('snippets reference the <AUTH_KEY> placeholder and key file, never the inlined key', async ({ page }) => {
      const dialog = await openOrthrusWizard(page);

      await test.step('Docker Compose snippet uses the placeholder and key file', async () => {
        const activePanel = dialog.locator('[role="tabpanel"][data-state="active"]');
        await expect(activePanel).toBeVisible({ timeout: 5000 });
        await expect(activePanel).toContainText('<AUTH_KEY>');
        await expect(activePanel).toContainText('ORTHRUS_AUTH_KEY_FILE=/run/secrets/orthrus_auth_key');
        await expect(activePanel).not.toContainText(MOCK_AUTH_KEY);
      });
    });
  });

  test.describe('Troubleshooting Panel', () => {
    test('should display collapsed troubleshooting section', async ({ page }) => {
      const dialog = await openOrthrusWizard(page);

      await test.step('Verify troubleshooting details element is present', async () => {
        const troubleshootingDetails = dialog.locator('details');
        await expect(troubleshootingDetails).toBeVisible({ timeout: 5000 });
      });

      await test.step('Verify troubleshooting summary text is visible', async () => {
        const summary = dialog.locator('details > summary');
        await expect(summary).toBeVisible();
        await expect(summary).toContainText(/troubleshooting/i);
      });

      await test.step('Verify troubleshooting hints are hidden by default', async () => {
        const troubleshootingDetails = dialog.locator('details');
        const isOpen = await troubleshootingDetails.getAttribute('open');
        // details element should be closed by default (no "open" attribute)
        expect(isOpen).toBeNull();
      });
    });

    test('clicking troubleshooting summary expands the hints', async ({ page }) => {
      const dialog = await openOrthrusWizard(page);

      await test.step('Click the troubleshooting summary to expand', async () => {
        const summary = dialog.locator('details > summary');
        await summary.click();
      });

      await test.step('Verify troubleshooting hints become visible', async () => {
        const troubleshootingDetails = dialog.locator('details');
        const isOpen = await troubleshootingDetails.getAttribute('open');
        expect(isOpen).not.toBeNull();

        await expect(dialog.getByText(/orthrus agent service is running/i)).toBeVisible({ timeout: 3000 });
        await expect(dialog.getByText(/authentication key was copied/i)).toBeVisible();
        await expect(dialog.getByText(/ports are open/i)).toBeVisible();
      });
    });
  });

  test.describe('Accessibility Snapshot', () => {
    test('wizard dialog has correct ARIA structure', async ({ page }) => {
      const dialog = await openOrthrusWizard(page);

      await test.step('Verify dialog role and heading', async () => {
        await expect(dialog).toMatchAriaSnapshot(`
          - dialog "Install Orthrus Agent":
            - heading "Install Orthrus Agent" [level=2]
        `);
      });
    });

    test('auth key section has correct accessibility structure', async ({ page }) => {
      const dialog = await openOrthrusWizard(page);

      await test.step('Verify auth key input accessibility', async () => {
        const authKeyInput = dialog.locator('#auth-key-input');
        await expect(authKeyInput).toMatchAriaSnapshot(`
          - textbox "Authentication Key"
        `);
        await expect(authKeyInput).toHaveValue(MOCK_AUTH_KEY);
      });
    });

    test('tab list aria structure is correct', async ({ page }) => {
      const dialog = await openOrthrusWizard(page);

      await test.step('Verify tabs aria snapshot', async () => {
        const tabList = dialog.getByRole('tablist');
        await expect(tabList).toMatchAriaSnapshot(`
          - tablist:
            - tab "Docker Compose" [selected]
            - tab "Kubernetes"
        `);
      });
    });
  });

  // No route mocks here: the provisioned agent, its key and its snippets all come from the
  // running backend, so these cases check the real install contract end to end.
  test.describe('Real backend install snippets', () => {
    const createdAgentUUIDs: string[] = [];

    test.beforeEach(async ({ request }) => {
      await waitForAPIHealth(request);
    });

    test.afterEach(async ({ request }) => {
      for (const uuid of createdAgentUUIDs.splice(0)) {
        const response = await request.delete(`/api/v1/orthrus/agents/${uuid}`, {
          headers: getStorageStateAuthHeaders(),
        });
        expect(response.ok()).toBeTruthy();
      }
    });

    /** Provisions through the UI and returns the wizard plus the real one-time key. */
    async function provisionRealAgent(page: import('@playwright/test').Page, agentName: string) {
      const provisioned = page.waitForResponse(isProvisionResponse);
      const dialog = await provisionThroughDialog(page, agentName);
      const body = (await (await provisioned).json()) as {
        agent: { uuid: string };
        auth_key: string;
      };
      createdAgentUUIDs.push(body.agent.uuid);
      return { dialog, authKey: body.auth_key };
    }

    test('Compose and Kubernetes snippets pin the image tag for the running version and read the key from a file', async ({
      page,
      request,
    }) => {
      const healthResponse = await request.get('/api/v1/health');
      const { version } = (await healthResponse.json()) as { version: string };
      const { tag, note } = expectedAgentImage(version);

      const { dialog, authKey } = await provisionRealAgent(page, `install-snippet-${Date.now()}`);

      await test.step('Wizard shows the real one-time key in the read-only input', async () => {
        await expect(dialog.locator('#auth-key-input')).toHaveValue(authKey);
      });

      await test.step('Compose snippet uses the agent image tag the health endpoint version maps to', async () => {
        const activePanel = dialog.locator('[role="tabpanel"][data-state="active"]');
        await expect(activePanel).toContainText(`image: ${AGENT_IMAGE_REPO}:${tag}`);
        if (note) {
          await expect(activePanel).toContainText(note);
        }
      });

      await test.step('Compose snippet reads the key from a file secret and never inlines it', async () => {
        const activePanel = dialog.locator('[role="tabpanel"][data-state="active"]');
        await expect(activePanel).toContainText('ORTHRUS_AUTH_KEY_FILE=/run/secrets/orthrus_auth_key');
        await expect(activePanel).toContainText('<AUTH_KEY>');
        await expect(activePanel).not.toContainText(/ORTHRUS_AUTH_KEY=/);
        await expect(activePanel).not.toContainText(authKey);
      });

      await test.step('Kubernetes snippet uses the same image tag and key file', async () => {
        await dialog.getByRole('tab', { name: /^kubernetes$/i }).click();
        const activePanel = dialog.locator('[role="tabpanel"][data-state="active"]');
        await expect(activePanel).toContainText(`image: ${AGENT_IMAGE_REPO}:${tag}`);
        await expect(activePanel).toContainText('name: ORTHRUS_AUTH_KEY_FILE');
        await expect(activePanel).toContainText('/var/run/secrets/orthrus/auth-key');
        await expect(activePanel).not.toContainText(/ORTHRUS_AUTH_KEY=/);
        await expect(activePanel).not.toContainText(authKey);
      });
    });

    test('insecure ws:// server URL gets the wss-or-opt-in annotation in the Compose snippet', async ({
      page,
    }) => {
      // The snippet's server URL comes from the X-Charon-URL header the frontend sends.
      await page.route(ORTHRUS_AGENT_SNIPPETS_API, (route) =>
        route.continue({
          headers: { ...route.request().headers(), 'X-Charon-URL': 'http://charon.example.test:8080' },
        }),
      );

      const { dialog } = await provisionRealAgent(page, `install-ws-public-${Date.now()}`);

      const activePanel = dialog.locator('[role="tabpanel"][data-state="active"]');
      await expect(activePanel).toContainText(
        'ORTHRUS_SERVER_URL=ws://charon.example.test:8080/api/v1/ws/orthrus/connect',
      );
      await expect(activePanel).toContainText('This address is not private');
      await expect(activePanel).toContainText('# - ORTHRUS_ALLOW_INSECURE_WS=true');
    });

    test('ws:// server URL on a private name gets no annotation in the Compose snippet', async ({
      page,
    }) => {
      await page.route(ORTHRUS_AGENT_SNIPPETS_API, (route) =>
        route.continue({
          headers: { ...route.request().headers(), 'X-Charon-URL': 'http://charon.home.arpa:8080' },
        }),
      );

      const { dialog } = await provisionRealAgent(page, `install-ws-private-${Date.now()}`);

      const activePanel = dialog.locator('[role="tabpanel"][data-state="active"]');
      await expect(activePanel).toContainText(
        'ORTHRUS_SERVER_URL=ws://charon.home.arpa:8080/api/v1/ws/orthrus/connect',
      );
      await expect(activePanel).not.toContainText('This address is not private');
      await expect(activePanel).not.toContainText('ORTHRUS_ALLOW_INSECURE_WS');
    });
  });
});
