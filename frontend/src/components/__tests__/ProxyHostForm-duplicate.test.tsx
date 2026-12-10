import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import { useAuth } from '../../hooks/useAuth'
import { useProxyHosts } from '../../hooks/useProxyHosts'
import { mockProxyHosts } from '../../test/mockData'
import ProxyHostForm from '../ProxyHostForm'

import type { ProxyHost } from '../../api/proxyHosts'

vi.mock('../../api/forwardAuth')
vi.mock('../../hooks/useAuth', () => ({ useAuth: vi.fn() }))
vi.mock('../../hooks/useProxyHosts', () => ({ useProxyHosts: vi.fn() }))

vi.mock('../../api/uptime', () => ({
  syncMonitors: vi.fn(() => Promise.resolve({})),
}))

vi.mock('../../hooks/useRemoteServers', () => ({
  useRemoteServers: vi.fn(() => ({
    servers: [],
    isLoading: false,
    error: null,
    createRemoteServer: vi.fn(),
    updateRemoteServer: vi.fn(),
    deleteRemoteServer: vi.fn(),
  })),
}))

vi.mock('../../hooks/useDocker', () => ({
  useDocker: vi.fn(() => ({ containers: [], isLoading: false, error: null, refetch: vi.fn() })),
}))

vi.mock('../../hooks/useDomains', () => ({
  useDomains: vi.fn(() => ({
    domains: [],
    createDomain: vi.fn().mockResolvedValue({}),
    isLoading: false,
    error: null,
  })),
}))

vi.mock('../../hooks/useCertificates', () => ({
  useCertificates: vi.fn(() => ({ certificates: [], isLoading: false, error: null })),
}))

vi.mock('../../hooks/useSecurityHeaders', () => ({
  useSecurityHeaderProfiles: vi.fn(() => ({ data: [], isLoading: false, error: null })),
}))

vi.mock('../../hooks/useAccessLists', () => ({
  useAccessLists: vi.fn(() => ({ data: [], isLoading: false, error: null })),
}))

vi.mock('../../hooks/useProxyGroups', () => ({
  useProxyGroups: vi.fn(() => ({ data: [], isLoading: false, error: null })),
}))

vi.mock('../../hooks/useDNSDetection', () => ({
  useDetectDNSProvider: vi.fn(() => ({
    mutateAsync: vi.fn(),
    isPending: false,
    data: undefined,
    reset: vi.fn(),
  })),
}))

vi.stubGlobal('fetch', vi.fn(() => Promise.resolve({ json: () => Promise.resolve({ internal_ip: '127.0.0.1' }) })))

/** A disabled copy on its placeholder domain, as the server returns it from the duplicate endpoint. */
const copyHost: ProxyHost = {
  ...mockProxyHosts[0],
  uuid: 'copy-host',
  name: 'Plex (copy)',
  domain_names: 'copy.plex.example.com',
  path_prefix: undefined,
  enabled: false,
  certificate_id: null,
  certificate: null,
  access_list_id: null,
  access_list: null,
  security_header_profile_id: null,
  security_header_profile: null,
}

const renderForm = (props: { host?: ProxyHost; duplicatedFrom?: string; onSubmit?: (data: Partial<ProxyHost>) => Promise<void> } = {}) => {
  vi.mocked(useProxyHosts).mockReturnValue({ hosts: [] } as unknown as ReturnType<typeof useProxyHosts>)
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } })
  const onSubmit = props.onSubmit ?? vi.fn(() => Promise.resolve())
  render(
    <QueryClientProvider client={queryClient}>
      <ProxyHostForm
        host={props.host ?? copyHost}
        duplicatedFrom={props.duplicatedFrom}
        onSubmit={onSubmit}
        onCancel={vi.fn()}
      />
    </QueryClientProvider>,
  )
  return { onSubmit }
}

describe('ProxyHostForm duplicate notice', () => {
  beforeEach(() => {
    vi.mocked(useAuth).mockReturnValue({ user: { user_id: 1, role: 'admin' } } as unknown as ReturnType<typeof useAuth>)
  })

  it('shows no notice when the editor was not opened by a duplicate', () => {
    renderForm()

    expect(screen.queryByRole('status')).not.toBeInTheDocument()
  })

  it('shows the notice with the source name when the editor was opened by a duplicate', () => {
    renderForm({ duplicatedFrom: 'Plex' })

    const notice = screen.getByRole('status')
    expect(notice).toHaveTextContent('This is a copy of Plex. It is turned off')
    expect(notice).toHaveTextContent('start with "copy"')
  })

  it('shows the certificate note only when the copy carries a custom certificate', () => {
    renderForm({ duplicatedFrom: 'Plex', host: { ...copyHost, certificate_id: 7 } })

    expect(screen.getByRole('status')).toHaveTextContent('This copy uses the same custom certificate.')
  })

  it('hides the certificate note when the copy has no certificate', () => {
    renderForm({ duplicatedFrom: 'Plex' })

    expect(screen.getByRole('status')).not.toHaveTextContent('custom certificate')
  })

  it('saves the copy still disabled', async () => {
    const user = userEvent.setup()
    const { onSubmit } = renderForm({ duplicatedFrom: 'Plex' })

    await user.click(screen.getByRole('button', { name: /^Save$/ }))

    await waitFor(() => expect(onSubmit).toHaveBeenCalled())
    expect(onSubmit).toHaveBeenCalledWith(expect.objectContaining({ enabled: false }))
  })
})
