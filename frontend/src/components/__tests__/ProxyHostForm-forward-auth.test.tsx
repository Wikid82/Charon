import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import * as forwardAuthApi from '../../api/forwardAuth'
import { useAuth } from '../../hooks/useAuth'
import ProxyHostForm from '../ProxyHostForm'

import type { ProxyHost } from '../../api/proxyHosts'

vi.mock('../../api/forwardAuth')
vi.mock('../../hooks/useAuth', () => ({ useAuth: vi.fn() }))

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
  useDomains: vi.fn(() => ({ domains: [], createDomain: vi.fn().mockResolvedValue({}), isLoading: false, error: null })),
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

const gatewayStatus = (overrides: Partial<forwardAuthApi.ForwardAuthStatus> = {}): forwardAuthApi.ForwardAuthStatus => ({
  cookie_domain: '',
  public_url: '',
  ready: false,
  problems: [{ code: 'cookie_domain_missing', message: 'server text' }],
  protected_hosts: 0,
  ...overrides,
})

const readyGateway = () => gatewayStatus({ cookie_domain: 'example.com', ready: true, problems: [], protected_hosts: 0 })

const asRole = (role: 'admin' | 'user') =>
  vi.mocked(useAuth).mockReturnValue({ user: { user_id: 1, role } } as unknown as ReturnType<typeof useAuth>)

/** An HTTP refusal the way the shared client surfaces it: an AxiosError-shaped error with a response. */
const refusal = (status: number, data: Record<string, unknown>) =>
  Object.assign(new Error(`Request failed with status code ${status}`), {
    isAxiosError: true,
    response: { status, data },
  })

const renderForm = (props: { host?: ProxyHost; onSubmit?: (data: Partial<ProxyHost>) => Promise<void> } = {}) => {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } })
  return render(
    <QueryClientProvider client={queryClient}>
      <ProxyHostForm host={props.host} onSubmit={props.onSubmit ?? vi.fn(() => Promise.resolve())} onCancel={vi.fn()} />
    </QueryClientProvider>,
  )
}

const toggle = () => screen.getByRole('checkbox', { name: 'Require Charon sign-in' })

describe('ProxyHostForm sign-in gateway toggle', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    asRole('admin')
  })

  it('is disabled with the first readiness problem and a link to the Security page', async () => {
    vi.mocked(forwardAuthApi.getForwardAuthStatus).mockResolvedValue(gatewayStatus())
    renderForm()

    await waitFor(() => expect(toggle()).toBeDisabled())
    expect(
      await screen.findByText(/Not available yet: Set a cookie domain, the parent domain/),
    ).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Set up the sign-in gateway on the Security page' })).toHaveAttribute(
      'href',
      '/security',
    )
  })

  it('is disabled with a general reason when the gateway status cannot be read', async () => {
    vi.mocked(forwardAuthApi.getForwardAuthStatus).mockRejectedValue(new Error('down'))
    renderForm()

    expect(await screen.findByText(/Require Charon sign-in is not available yet/)).toBeInTheDocument()
    expect(toggle()).toBeDisabled()
  })

  it('is enabled once the gateway is ready and can be turned on', async () => {
    const user = userEvent.setup()
    vi.mocked(forwardAuthApi.getForwardAuthStatus).mockResolvedValue(readyGateway())
    renderForm()

    await waitFor(() => expect(toggle()).toBeEnabled())
    expect(toggle()).not.toBeChecked()
    await user.click(toggle())
    expect(toggle()).toBeChecked()
    expect(screen.getByText('Users need access to this host under Users > Permissions.')).toBeInTheDocument()
  })

  it('shows the saved state of an existing host', async () => {
    vi.mocked(forwardAuthApi.getForwardAuthStatus).mockResolvedValue(readyGateway())
    const host = {
      uuid: 'h1',
      name: 'App',
      domain_names: 'app.example.com',
      forward_scheme: 'http',
      forward_host: 'app',
      forward_port: 8080,
      forward_auth_enabled: true,
    } as unknown as ProxyHost
    renderForm({ host })

    await waitFor(() => expect(toggle()).toBeEnabled())
    expect(toggle()).toBeChecked()
  })

  it('stays disabled for a standard user and explains that only administrators can change it', async () => {
    asRole('user')
    renderForm()

    expect(toggle()).toBeDisabled()
    expect(await screen.findByText('Only administrators can turn on Require Charon sign-in.')).toBeInTheDocument()
    expect(forwardAuthApi.getForwardAuthStatus).not.toHaveBeenCalled()
  })

  it('surfaces a gateway refusal from the host save', async () => {
    const user = userEvent.setup()
    vi.mocked(forwardAuthApi.getForwardAuthStatus).mockResolvedValue(readyGateway())
    // A plain async function, not vi.fn: a spy wrapping a rejected promise reports it as unhandled.
    const onSubmit = async (): Promise<void> => {
      throw refusal(400, { error_code: 'forward_auth_ip_domain' })
    }
    renderForm({ onSubmit })

    await waitFor(() => expect(toggle()).toBeEnabled())
    await user.type(screen.getByLabelText(/^Name/), 'Test Service')
    await user.type(screen.getByLabelText(/Domain Names/), 'test.com')
    await user.type(screen.getByLabelText(/^Host$/), 'localhost')
    await user.clear(screen.getByLabelText(/^Port$/))
    await user.type(screen.getByLabelText(/^Port$/), '8080')
    await user.click(toggle())
    await user.click(screen.getByTestId('proxy-host-save'))

    expect(
      await screen.findByText('Require Charon sign-in cannot be used with an IP address as the domain.'),
    ).toBeInTheDocument()
  })
})
