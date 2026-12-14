import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { renderHook, waitFor } from '@testing-library/react'
import { describe, it, expect, vi, beforeEach } from 'vitest'

import * as launcherApi from '../../api/launcher'
import { ACCESSIBLE_HOSTS_QUERY_KEY, useAccessibleHosts } from '../useLauncher'

import type { ReactNode } from 'react'

vi.mock('../../api/launcher', () => ({
  getAccessibleHosts: vi.fn(),
}))

const api = vi.mocked(launcherApi)

describe('useAccessibleHosts', () => {
  let queryClient: QueryClient

  beforeEach(() => {
    vi.clearAllMocks()
    queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  })

  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
  )

  it('loads the launcher hosts under the shared accessible-hosts key', async () => {
    const hosts: launcherApi.AccessibleHost[] = [
      { uuid: 'a-uuid', name: 'Audiobooks', url: 'https://audio.example.com', icon: null },
    ]
    api.getAccessibleHosts.mockResolvedValueOnce(hosts)

    const { result } = renderHook(() => useAccessibleHosts(), { wrapper })

    await waitFor(() => expect(result.current.isSuccess).toBe(true))
    expect(result.current.data).toEqual(hosts)
    expect(queryClient.getQueryData(ACCESSIBLE_HOSTS_QUERY_KEY)).toEqual(hosts)
  })

  it('exposes the error when the request fails', async () => {
    api.getAccessibleHosts.mockRejectedValueOnce(new Error('boom'))

    const { result } = renderHook(() => useAccessibleHosts(), { wrapper })

    await waitFor(() => expect(result.current.isError).toBe(true))
  })
})
