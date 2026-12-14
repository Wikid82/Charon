import client from './client'

import type { IconView } from './hostIconTypes'
import type { PermissionMode } from './users'

/** One host on the launcher, as returned by `GET /auth/accessible-hosts`. `url` is the launch address. */
export interface AccessibleHost {
  uuid: string
  name: string
  url: string
  /** The host's icon, or null when it has none. */
  icon: IconView | null
}

/** Response of `GET /auth/accessible-hosts`. Hosts arrive sorted by name, case-insensitively. */
export interface AccessibleHostsResponse {
  hosts: AccessibleHost[]
  permission_mode: PermissionMode
}

/**
 * Lists the proxy hosts the signed-in user may open from the launcher.
 * @returns The launcher hosts in server order
 */
export const getAccessibleHosts = async (): Promise<AccessibleHost[]> => {
  const { data } = await client.get<AccessibleHostsResponse>('/auth/accessible-hosts')
  return data.hosts
}
