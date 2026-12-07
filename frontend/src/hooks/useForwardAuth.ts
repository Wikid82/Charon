import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';

import {
  getForwardAuthStatus,
  setForwardAuthCookieDomain,
  startForwardAuthSession,
} from '../api/forwardAuth';

export const FORWARD_AUTH_QUERY_KEY = ['forwardAuth'] as const;

/** Sign-in gateway settings and readiness. Pass `enabled: false` for users who may not read them. */
export function useForwardAuthStatus(options: { enabled?: boolean } = {}) {
  return useQuery({
    queryKey: FORWARD_AUTH_QUERY_KEY,
    queryFn: getForwardAuthStatus,
    enabled: options.enabled ?? true,
  });
}

/** Saves the cookie domain. Refusals reach the caller's error state. */
export function useUpdateForwardAuth() {
  const queryClient = useQueryClient();

  return useMutation({
    mutationFn: (cookieDomain: string) => setForwardAuthCookieDomain(cookieDomain),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: FORWARD_AUTH_QUERY_KEY });
    },
  });
}

/** Issues the gateway cookie and returns the accepted return URL (or null). */
export function useStartForwardAuthSession() {
  return useMutation({
    mutationFn: (rd: string) => startForwardAuthSession(rd),
  });
}
