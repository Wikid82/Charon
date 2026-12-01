/**
 * WebSocket connection list and the session token
 *
 * A live log socket is opened with the session cookie; its address can also
 * carry the token, which the connection list must not echo back.
 * The connection list is an admin diagnostic, so it must describe each
 * connection without ever echoing that token back.
 *
 * A socket that carries the token only in its address, without the session
 * cookie, is refused.
 *
 * The token is only used inside `includes()` checks and is never logged or
 * attached to an assertion message.
 */

import { test, expect, type Page } from '@playwright/test';
import { getAuthTokenFromPage } from '../utils/api-helpers';

const LIVE_LOG_PATH = '/api/v1/logs/live';
const CONNECTIONS_PATH = '/api/v1/websocket/connections';
const AUTH_COOKIE_NAME = 'auth_token';

interface ConnectionListBody {
  connections: unknown[];
  count: number;
}

/**
 * Open a live log socket from the page's origin with the token in its address.
 * Resolves true when the handshake succeeds and false when it is refused.
 * The socket is kept on the window so a caller can close it.
 */
function openLiveLogSocket(page: Page, token: string): Promise<boolean> {
  return page.evaluate(
    ({ path, token: socketToken }) =>
      new Promise<boolean>((resolve) => {
        const scheme = location.protocol === 'https:' ? 'wss' : 'ws';
        const socket = new WebSocket(
          `${scheme}://${location.host}${path}?token=${encodeURIComponent(socketToken)}`
        );
        (window as Window & { __e2eLogSocket?: WebSocket }).__e2eLogSocket = socket;
        socket.onopen = () => resolve(true);
        socket.onerror = () => resolve(false);
      }),
    { path: LIVE_LOG_PATH, token }
  );
}

test.describe('WebSocket connection list', () => {
  test.describe.configure({ mode: 'serial' });

  test('Connection list never shows the token a socket connected with', async ({ page, request }) => {
    let sessionToken = '';

    await test.step('Load the app and read the signed-in session token', async () => {
      await page.goto('/');
      sessionToken = await getAuthTokenFromPage(page);
      expect(sessionToken).not.toBe('');
    });

    await test.step('Open a live log socket whose address also carries the token', async () => {
      const opened = await openLiveLogSocket(page, sessionToken);
      expect(opened).toBe(true);
    });

    await test.step('The connection is listed while the token is absent from the response body', async () => {
      let rawBody = '';

      await expect
        .poll(async () => {
          const response = await request.get(CONNECTIONS_PATH);
          expect(response.ok()).toBeTruthy();
          rawBody = await response.text();
          const parsed = JSON.parse(rawBody) as ConnectionListBody;
          return parsed.count;
        })
        .toBeGreaterThan(0);

      expect(rawBody.includes(sessionToken)).toBe(false);
    });

    await test.step('Close the socket opened for the check', async () => {
      await page.evaluate(() => {
        const win = window as Window & { __e2eLogSocket?: WebSocket };
        win.__e2eLogSocket?.close();
        delete win.__e2eLogSocket;
      });
    });
  });

  test('Live log socket refuses a token that is only in its address', async ({ browser, request }) => {
    let sessionToken = '';

    await test.step('Read the shared admin session token', async () => {
      const state = await request.storageState();
      const sessionCookie = state.cookies.find((cookie) => cookie.name === AUTH_COOKIE_NAME);
      expect(sessionCookie?.value, 'shared admin session has an auth cookie').toBeTruthy();
      sessionToken = sessionCookie!.value;
    });

    const anonymous = await browser.newContext({ storageState: { cookies: [], origins: [] } });
    try {
      const page = await anonymous.newPage();
      await page.goto('/login');

      await test.step('A socket without the session cookie is refused even with the token in its address', async () => {
        const opened = await openLiveLogSocket(page, sessionToken);
        expect(opened).toBe(false);
      });
    } finally {
      await anonymous.close();
    }
  });
});
