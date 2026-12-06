import client from './client';

/** Readiness problems the sign-in gateway reports (GitHub #1395). */
export type ForwardAuthProblemCode =
  | 'cookie_domain_missing'
  | 'cookie_domain_invalid'
  | 'public_url_missing'
  | 'public_url_outside_cookie_domain'
  | 'split_deployment_unsupported';

/** One reason the sign-in gateway cannot protect hosts yet. `message` is the server's English text. */
export interface ForwardAuthProblem {
  code: ForwardAuthProblemCode;
  message: string;
}

/** Sign-in gateway settings and readiness (`GET /security/forward-auth`). */
export interface ForwardAuthStatus {
  cookie_domain: string;
  public_url: string;
  ready: boolean;
  problems: ForwardAuthProblem[];
  protected_hosts: number;
}

/** Answer of the session call: the return URL to open, or null when `rd` was not accepted. */
export interface ForwardAuthSessionResponse {
  redirect: string | null;
}

/**
 * Reads the sign-in gateway settings and readiness. Administrators only.
 * @returns Promise resolving to ForwardAuthStatus
 * @throws {AxiosError} If the request fails
 */
export const getForwardAuthStatus = async (): Promise<ForwardAuthStatus> => {
  const response = await client.get<ForwardAuthStatus>('/security/forward-auth');
  return response.data;
};

/**
 * Saves the cookie domain. An empty string clears it. Administrators only.
 * @param cookieDomain - Parent domain shared by Charon and the protected hosts
 * @returns Promise resolving to the status now in force
 * @throws {AxiosError} On 400 (invalid domain) or 409 (hosts outside the domain, or hosts still enabled)
 */
export const setForwardAuthCookieDomain = async (cookieDomain: string): Promise<ForwardAuthStatus> => {
  const response = await client.put<ForwardAuthStatus>('/security/forward-auth', { cookie_domain: cookieDomain });
  return response.data;
};

/**
 * Issues the gateway cookie for the signed-in caller. The server returns the return URL only when `rd` is one
 * the gateway may redirect to.
 * @param rd - The page the user asked for before signing in, if any
 * @returns Promise resolving to the session answer
 * @throws {AxiosError} On 409 when the gateway is not configured
 */
export const startForwardAuthSession = async (rd?: string): Promise<ForwardAuthSessionResponse> => {
  const body = rd ? { rd } : {};
  const response = await client.post<ForwardAuthSessionResponse>('/auth/forward-auth/session', body);
  return response.data;
};
