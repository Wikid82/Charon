import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, renderHook, waitFor } from '@testing-library/react'
import { describe, it, expect, vi, beforeEach } from 'vitest'

import * as usersApi from '../../api/users'
import { useRegenerateApiKey, useRevokeApiKey } from '../useApiKey'

import type { ReactNode } from 'react'

vi.mock('../../api/users')

const ISSUED_KEY = `charon_${'x'.repeat(43)}`

describe('useRegenerateApiKey', () => {
  let queryClient: QueryClient

  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
  )

  beforeEach(() => {
    vi.clearAllMocks()
    queryClient = new QueryClient({ defaultOptions: { mutations: { retry: false } } })
  })

  it('hands the full key to onIssued and returns only the key metadata', async () => {
    vi.mocked(usersApi.regenerateApiKey).mockResolvedValue({
      api_key: ISSUED_KEY,
      api_key_prefix: 'charon_abcde',
      api_key_created_at: '2026-02-01T00:00:00Z',
    })
    const onIssued = vi.fn()

    const { result } = renderHook(() => useRegenerateApiKey(onIssued), { wrapper })
    let metadata: unknown
    await act(async () => {
      metadata = await result.current.mutateAsync()
    })

    expect(onIssued).toHaveBeenCalledWith(ISSUED_KEY)
    expect(metadata).toEqual({
      api_key_prefix: 'charon_abcde',
      api_key_created_at: '2026-02-01T00:00:00Z',
    })
  })

  it('keeps the plaintext key out of the mutation cache', async () => {
    vi.mocked(usersApi.regenerateApiKey).mockResolvedValue({
      api_key: ISSUED_KEY,
      api_key_prefix: 'charon_abcde',
      api_key_created_at: '2026-02-01T00:00:00Z',
    })

    const { result } = renderHook(() => useRegenerateApiKey(vi.fn()), { wrapper })
    await act(async () => {
      await result.current.mutateAsync()
    })

    const serialized = JSON.stringify(queryClient.getMutationCache().getAll().map((m) => m.state))
    expect(serialized).not.toContain(ISSUED_KEY)
    expect(queryClient.getQueryCache().getAll().map((q) => JSON.stringify(q.state.data ?? null)).join('')).not.toContain(ISSUED_KEY)
  })

  it('invalidates the profile query on success', async () => {
    vi.mocked(usersApi.regenerateApiKey).mockResolvedValue({
      api_key: ISSUED_KEY,
      api_key_prefix: 'charon_abcde',
      api_key_created_at: '2026-02-01T00:00:00Z',
    })
    const invalidate = vi.spyOn(queryClient, 'invalidateQueries')

    const { result } = renderHook(() => useRegenerateApiKey(vi.fn()), { wrapper })
    await act(async () => {
      await result.current.mutateAsync()
    })

    expect(invalidate).toHaveBeenCalledWith({ queryKey: ['profile'] })
  })

  it('surfaces the error and does not call onIssued when the request fails', async () => {
    vi.mocked(usersApi.regenerateApiKey).mockRejectedValue(new Error('network down'))
    const onIssued = vi.fn()

    const { result } = renderHook(() => useRegenerateApiKey(onIssued), { wrapper })
    await act(async () => {
      await expect(result.current.mutateAsync()).rejects.toThrow('network down')
    })

    expect(onIssued).not.toHaveBeenCalled()
    await waitFor(() => expect(result.current.isError).toBe(true))
  })
})

describe('useRevokeApiKey', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('revokes the key and invalidates the profile query', async () => {
    vi.mocked(usersApi.revokeApiKey).mockResolvedValue({ has_api_key: false })
    const queryClient = new QueryClient({ defaultOptions: { mutations: { retry: false } } })
    const invalidate = vi.spyOn(queryClient, 'invalidateQueries')
    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
    )

    const { result } = renderHook(() => useRevokeApiKey(), { wrapper })
    await act(async () => {
      await result.current.mutateAsync()
    })

    expect(usersApi.revokeApiKey).toHaveBeenCalledTimes(1)
    expect(invalidate).toHaveBeenCalledWith({ queryKey: ['profile'] })
  })
})
