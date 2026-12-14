import { useQuery, type UseQueryResult } from '@tanstack/react-query'

import { getAccessibleHosts, type AccessibleHost } from '../api/launcher'

/** Query key of the launcher list. Icon mutations invalidate it (see useHostIcon). */
export const ACCESSIBLE_HOSTS_QUERY_KEY = ['accessible-hosts'] as const

/** Fetches the hosts the signed-in user can open from the launcher. */
export const useAccessibleHosts = (): UseQueryResult<AccessibleHost[]> =>
  useQuery({
    queryKey: ACCESSIBLE_HOSTS_QUERY_KEY,
    queryFn: getAccessibleHosts,
  })
