import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, renderHook, waitFor } from '@testing-library/react'
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'

import * as hostIconsApi from '../../api/hostIcons'
import { useHostIcon, useHostIconMutations, useIconLibrarySearch, useIconLinkPreview } from '../useHostIcon'

import type { ReactNode } from 'react'

vi.mock('../../api/hostIcons', () => ({
  getHostIcon: vi.fn(),
  previewIconLink: vi.fn(),
  searchIconLibrary: vi.fn(),
  setHostIcon: vi.fn(),
  uploadHostIcon: vi.fn(),
  deleteHostIcon: vi.fn(),
}))

const api = vi.mocked(hostIconsApi)

function makeWrapper(queryClient: QueryClient) {
  return function Wrapper({ children }: { children: ReactNode }) {
    return <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
  }
}

describe('useHostIcon', () => {
  let queryClient: QueryClient

  beforeEach(() => {
    vi.clearAllMocks()
    queryClient = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } })
  })

  afterEach(() => {
    queryClient.clear()
  })

  it('does not query while the host has no UUID yet', () => {
    const { result } = renderHook(() => useHostIcon(undefined), { wrapper: makeWrapper(queryClient) })

    expect(result.current.fetchStatus).toBe('idle')
    expect(api.getHostIcon).not.toHaveBeenCalled()
  })

  it('loads the icon of a saved host', async () => {
    const response = { host_uuid: 'h1', icon: { source: 'emoji' as const, emoji: '🎁' }, updated_at: '' }
    api.getHostIcon.mockResolvedValueOnce(response)

    const { result } = renderHook(() => useHostIcon('h1'), { wrapper: makeWrapper(queryClient) })

    await waitFor(() => expect(result.current.data).toEqual(response))
    expect(api.getHostIcon).toHaveBeenCalledWith('h1')
  })
})

describe('useIconLibrarySearch', () => {
  let queryClient: QueryClient

  beforeEach(() => {
    vi.clearAllMocks()
    vi.useFakeTimers({ shouldAdvanceTime: true })
    queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  })

  afterEach(() => {
    vi.useRealTimers()
    queryClient.clear()
  })

  it('sends no request for blank text', () => {
    const { result } = renderHook(() => useIconLibrarySearch('   '), { wrapper: makeWrapper(queryClient) })

    expect(result.current.fetchStatus).toBe('idle')
    expect(api.searchIconLibrary).not.toHaveBeenCalled()
  })

  it('debounces typing before searching with the trimmed text', async () => {
    const library = { icons: [], attribution: { text: '', license: 'CC BY 4.0', url: 'https://selfh.st/icons/' } }
    api.searchIconLibrary.mockResolvedValue(library)

    const { rerender, result } = renderHook(({ q }: { q: string }) => useIconLibrarySearch(q), {
      initialProps: { q: '' },
      wrapper: makeWrapper(queryClient),
    })
    rerender({ q: ' j' })
    rerender({ q: ' jelly ' })

    expect(api.searchIconLibrary).not.toHaveBeenCalledWith('j', expect.anything())
    await waitFor(() => expect(result.current.data).toEqual(library), { timeout: 2000 })
    expect(api.searchIconLibrary).toHaveBeenCalledTimes(1)
    expect(api.searchIconLibrary).toHaveBeenCalledWith('jelly', 24)
  })
})

describe('useHostIconMutations', () => {
  let queryClient: QueryClient

  beforeEach(() => {
    vi.clearAllMocks()
    queryClient = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } })
  })

  afterEach(() => {
    queryClient.clear()
  })

  it('invalidates the icon, launcher and uptime caches after a set', async () => {
    const spy = vi.spyOn(queryClient, 'invalidateQueries')
    api.setHostIcon.mockResolvedValueOnce({ host_uuid: 'h1', icon: { source: 'emoji', emoji: '🎁' }, updated_at: '' })

    const { result } = renderHook(() => useHostIconMutations(), { wrapper: makeWrapper(queryClient) })
    await act(async () => {
      await result.current.setIcon({ uuid: 'h1', request: { source: 'emoji', emoji: '🎁' } })
    })

    expect(api.setHostIcon).toHaveBeenCalledWith('h1', { source: 'emoji', emoji: '🎁' })
    expect(spy).toHaveBeenCalledWith({ queryKey: ['host-icon', 'h1'] })
    expect(spy).toHaveBeenCalledWith({ queryKey: ['accessible-hosts'] })
    expect(spy).toHaveBeenCalledWith({ queryKey: ['uptimeSummary'] })
  })

  it('uploads a file and invalidates the same caches', async () => {
    const spy = vi.spyOn(queryClient, 'invalidateQueries')
    const file = new File(['x'], 'icon.png', { type: 'image/png' })
    api.uploadHostIcon.mockResolvedValueOnce({ host_uuid: 'h1', icon: { source: 'upload', url: '/u' }, updated_at: '' })

    const { result } = renderHook(() => useHostIconMutations(), { wrapper: makeWrapper(queryClient) })
    await act(async () => {
      await result.current.uploadIcon({ uuid: 'h1', file })
    })

    expect(api.uploadHostIcon).toHaveBeenCalledWith('h1', file)
    expect(spy).toHaveBeenCalledWith({ queryKey: ['host-icon', 'h1'] })
    expect(spy).toHaveBeenCalledWith({ queryKey: ['uptimeSummary'] })
  })

  it('removes the icon and invalidates the caches', async () => {
    const spy = vi.spyOn(queryClient, 'invalidateQueries')
    api.deleteHostIcon.mockResolvedValueOnce(undefined)

    const { result } = renderHook(() => useHostIconMutations(), { wrapper: makeWrapper(queryClient) })
    await act(async () => {
      await result.current.removeIcon('h1')
    })

    expect(api.deleteHostIcon).toHaveBeenCalledWith('h1')
    expect(spy).toHaveBeenCalledWith({ queryKey: ['accessible-hosts'] })
  })

  it('reports a failed mutation without invalidating', async () => {
    const spy = vi.spyOn(queryClient, 'invalidateQueries')
    api.deleteHostIcon.mockRejectedValueOnce(new Error('boom'))

    const { result } = renderHook(() => useHostIconMutations(), { wrapper: makeWrapper(queryClient) })
    await act(async () => {
      await expect(result.current.removeIcon('h1')).rejects.toThrow('boom')
    })

    expect(spy).not.toHaveBeenCalled()
    expect(result.current.isSaving).toBe(false)
  })
})

describe('useIconLinkPreview', () => {
  let queryClient: QueryClient

  beforeEach(() => {
    vi.clearAllMocks()
    queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  })

  afterEach(() => {
    queryClient.clear()
  })

  it('fetches the preview of the link with an abort signal', async () => {
    api.previewIconLink.mockResolvedValueOnce({ data_url: 'data:image/png;base64,AAAA' })

    const { result } = renderHook(() => useIconLinkPreview('https://example.com/logo.png'), {
      wrapper: makeWrapper(queryClient),
    })

    await waitFor(() => expect(result.current.data).toEqual({ data_url: 'data:image/png;base64,AAAA' }))
    expect(api.previewIconLink).toHaveBeenCalledTimes(1)
    expect(api.previewIconLink).toHaveBeenCalledWith('https://example.com/logo.png', expect.any(AbortSignal))
  })

  it('does not retry a failed preview, so the error shows at once', async () => {
    queryClient = new QueryClient({ defaultOptions: { queries: { retry: true } } })
    api.previewIconLink.mockRejectedValueOnce(new Error('download failed'))

    const { result } = renderHook(() => useIconLinkPreview('https://example.com/missing.png'), {
      wrapper: makeWrapper(queryClient),
    })

    await waitFor(() => expect(result.current.isError).toBe(true))
    expect(api.previewIconLink).toHaveBeenCalledTimes(1)
  })

  it('aborts the in-flight preview request when the crop step unmounts', async () => {
    let requestSignal: AbortSignal | undefined
    api.previewIconLink.mockImplementationOnce((_url, signal) => {
      requestSignal = signal
      return new Promise<never>(() => {})
    })

    const { unmount } = renderHook(() => useIconLinkPreview('https://example.com/slow.png'), {
      wrapper: makeWrapper(queryClient),
    })

    await waitFor(() => expect(requestSignal).toBeDefined())
    expect(requestSignal?.aborted).toBe(false)

    unmount()

    expect(requestSignal?.aborted).toBe(true)
  })
})
