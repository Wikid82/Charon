import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, renderHook, waitFor } from '@testing-library/react'
import { AxiosError, type AxiosResponse } from 'axios'
import React from 'react'
import { describe, it, expect, vi, beforeEach } from 'vitest'

import * as api from '../../api/proxyHosts'
import { createMockProxyHost } from '../../testUtils/createMockProxyHost'
import { useProxyHosts } from '../useProxyHosts'

import type * as ProxyHostsModule from '../../api/proxyHosts'

vi.mock('../../api/proxyHosts', async (importOriginal) => {
  const actual = await importOriginal<typeof ProxyHostsModule>()
  return {
    ...actual,
    getProxyHosts: vi.fn(),
    duplicateProxyHost: vi.fn(),
  }
})

/** Builds the AxiosError a failed request throws, with the given status and JSON body. */
const axiosFailure = (status: number, data: unknown): AxiosError =>
  new AxiosError('failed', 'ERR_BAD_REQUEST', undefined, undefined, {
    status,
    data,
    statusText: '',
    headers: {},
    config: { headers: {} },
  } as AxiosResponse)

const renderUseProxyHosts = () => {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  const invalidate = vi.spyOn(queryClient, 'invalidateQueries')
  const wrapper = ({ children }: { children: React.ReactNode }) => (
    <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
  )
  const utils = renderHook(() => useProxyHosts(), { wrapper })
  return { ...utils, invalidate }
}

describe('useProxyHosts duplicateHost', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.mocked(api.getProxyHosts).mockResolvedValue([createMockProxyHost({ uuid: 'src-1' })])
  })

  it('calls the API with the uuid and name and refreshes the list on success', async () => {
    const copy = createMockProxyHost({ uuid: 'copy-1', enabled: false })
    vi.mocked(api.duplicateProxyHost).mockResolvedValueOnce(copy)
    const { result, invalidate } = renderUseProxyHosts()
    await waitFor(() => expect(result.current.loading).toBe(false))

    let returned: api.ProxyHost | undefined
    await act(async () => {
      returned = await result.current.duplicateHost('src-1', 'Copy name')
    })

    expect(api.duplicateProxyHost).toHaveBeenCalledWith('src-1', 'Copy name')
    expect(returned).toEqual(copy)
    expect(invalidate).toHaveBeenCalledWith({ queryKey: ['proxy-hosts'] })
  })

  it('passes no name when none is given', async () => {
    vi.mocked(api.duplicateProxyHost).mockResolvedValueOnce(createMockProxyHost({ uuid: 'copy-2' }))
    const { result } = renderUseProxyHosts()
    await waitFor(() => expect(result.current.loading).toBe(false))

    await act(async () => {
      await result.current.duplicateHost('src-1')
    })

    expect(api.duplicateProxyHost).toHaveBeenCalledWith('src-1', undefined)
  })

  it('reports isDuplicating while the request is pending', async () => {
    let resolve: (host: api.ProxyHost) => void = () => {}
    vi.mocked(api.duplicateProxyHost).mockReturnValueOnce(new Promise<api.ProxyHost>((r) => { resolve = r }))
    const { result } = renderUseProxyHosts()
    await waitFor(() => expect(result.current.loading).toBe(false))
    expect(result.current.isDuplicating).toBe(false)

    let pending: Promise<api.ProxyHost> | undefined
    act(() => {
      pending = result.current.duplicateHost('src-1')
    })
    await waitFor(() => expect(result.current.isDuplicating).toBe(true))

    await act(async () => {
      resolve(createMockProxyHost({ uuid: 'copy-3' }))
      await pending
    })
    await waitFor(() => expect(result.current.isDuplicating).toBe(false))
  })

  it('refreshes the list when the host is gone (404)', async () => {
    vi.mocked(api.duplicateProxyHost).mockRejectedValueOnce(axiosFailure(404, { error: 'proxy host not found' }))
    const { result, invalidate } = renderUseProxyHosts()
    await waitFor(() => expect(result.current.loading).toBe(false))

    await act(async () => {
      await expect(result.current.duplicateHost('src-1')).rejects.toThrow()
    })

    expect(invalidate).toHaveBeenCalledWith({ queryKey: ['proxy-hosts'] })
  })

  it('refreshes the list when the source changed during the copy', async () => {
    vi.mocked(api.duplicateProxyHost).mockRejectedValueOnce(
      axiosFailure(409, { error: 'changed', error_code: 'duplicate_source_changed' }),
    )
    const { result, invalidate } = renderUseProxyHosts()
    await waitFor(() => expect(result.current.loading).toBe(false))

    await act(async () => {
      await expect(result.current.duplicateHost('src-1')).rejects.toThrow()
    })

    expect(invalidate).toHaveBeenCalledWith({ queryKey: ['proxy-hosts'] })
  })

  it('leaves the list alone for other refusals and rethrows them', async () => {
    const refusal = axiosFailure(409, { error: 'no free name', error_code: 'duplicate_name_unavailable' })
    vi.mocked(api.duplicateProxyHost).mockRejectedValueOnce(refusal)
    const { result, invalidate } = renderUseProxyHosts()
    await waitFor(() => expect(result.current.loading).toBe(false))
    invalidate.mockClear()

    await act(async () => {
      await expect(result.current.duplicateHost('src-1')).rejects.toBe(refusal)
    })

    expect(invalidate).not.toHaveBeenCalled()
  })
})
