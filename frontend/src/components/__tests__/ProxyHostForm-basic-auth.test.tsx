import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import * as forwardAuthApi from '../../api/forwardAuth'
import { useAuth } from '../../hooks/useAuth'
import { useProxyHosts } from '../../hooks/useProxyHosts'
import { mockProxyHosts } from '../../test/mockData'
import ProxyHostForm from '../ProxyHostForm'

import type { ProxyHost } from '../../api/proxyHosts'

vi.mock('../../api/forwardAuth')
vi.mock('../../hooks/useAuth', () => ({ useAuth: vi.fn() }))
vi.mock('../../hooks/useProxyHosts', () => ({ useProxyHosts: vi.fn(() => ({ hosts: [] })) }))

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
    domains: [{ uuid: 'domain-1', name: 'site.example.com' }],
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

const readyGateway = (): forwardAuthApi.ForwardAuthStatus => ({
  cookie_domain: 'example.com',
  public_url: 'https://auth.example.com',
  ready: true,
  problems: [],
  protected_hosts: 0,
})

const asAdmin = () =>
  vi.mocked(useAuth).mockReturnValue({ user: { user_id: 1, role: 'admin' } } as unknown as ReturnType<typeof useAuth>)

/** An HTTP refusal the way the shared client surfaces it: an AxiosError-shaped error with a response. */
const refusal = (status: number, data: Record<string, unknown>) =>
  Object.assign(new Error(`Request failed with status code ${status}`), {
    isAxiosError: true,
    response: { status, data },
  })

const renderForm = (props: { host?: ProxyHost; onSubmit?: (data: Partial<ProxyHost>) => Promise<void> } = {}) => {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } })
  const onSubmit = props.onSubmit ?? vi.fn(() => Promise.resolve())
  render(
    <QueryClientProvider client={queryClient}>
      <ProxyHostForm host={props.host} onSubmit={onSubmit} onCancel={vi.fn()} />
    </QueryClientProvider>,
  )
  return { onSubmit }
}

const basicToggle = () => screen.getByTestId('basic-auth-toggle')
const forwardAuthToggle = () => screen.getByTestId('forward-auth-toggle')
const usernameInput = () => screen.getByLabelText('Username')
const passwordInput = () => screen.getByLabelText('Password')

/** Fills the fields a create needs. */
const fillNewHost = async (user: ReturnType<typeof userEvent.setup>) => {
  await user.type(screen.getByLabelText(/^Name/), 'Vault')
  await user.type(screen.getByLabelText(/Domain Names/), 'vault.example.com')
  await user.type(screen.getByLabelText(/^Host$/), 'localhost')
  await user.clear(screen.getByLabelText(/^Port$/))
  await user.type(screen.getByLabelText(/^Port$/), '8080')
}

const existingHost = (overrides: Partial<ProxyHost> = {}): ProxyHost =>
  ({
    uuid: 'h1',
    name: 'Vault',
    domain_names: 'vault.example.com',
    forward_scheme: 'http',
    forward_host: 'localhost',
    forward_port: 8080,
    basic_auth_enabled: true,
    basic_auth_username: 'alice',
    basic_auth_password_set: true,
    ...overrides,
  }) as ProxyHost

describe('ProxyHostForm password prompt', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    asAdmin()
    vi.mocked(forwardAuthApi.getForwardAuthStatus).mockResolvedValue(readyGateway())
    vi.mocked(useProxyHosts).mockReturnValue({ hosts: [] } as unknown as ReturnType<typeof useProxyHosts>)
  })

  it('seeds the toggle and username from an existing host but never the password', () => {
    renderForm({ host: existingHost() })

    expect(basicToggle()).toBeChecked()
    expect(usernameInput()).toHaveValue('alice')
    expect(passwordInput()).toHaveValue('')
    expect(passwordInput()).toHaveAttribute('placeholder', 'Leave blank to keep the current password')
  })

  it('saves an unchanged stored password without sending a password or the read-only flag', async () => {
    const user = userEvent.setup()
    const { onSubmit } = renderForm({ host: existingHost() })

    await user.click(screen.getByTestId('proxy-host-save'))

    await waitFor(() => expect(onSubmit).toHaveBeenCalledTimes(1))
    const payload = vi.mocked(onSubmit).mock.calls[0][0]
    expect(payload).toMatchObject({ basic_auth_enabled: true, basic_auth_username: 'alice' })
    expect(payload).not.toHaveProperty('basic_auth_password')
    expect(payload).not.toHaveProperty('basic_auth_password_set')
  })

  it('sends a typed password and a trimmed username on create', async () => {
    const user = userEvent.setup()
    const { onSubmit } = renderForm()

    await fillNewHost(user)
    await user.click(basicToggle())
    await user.type(usernameInput(), '  alice  ')
    await user.type(passwordInput(), 'longenough')
    await user.click(screen.getByTestId('proxy-host-save'))

    await waitFor(() => expect(onSubmit).toHaveBeenCalledTimes(1))
    expect(vi.mocked(onSubmit).mock.calls[0][0]).toMatchObject({
      basic_auth_enabled: true,
      basic_auth_username: 'alice',
      basic_auth_password: 'longenough',
    })
  })

  it('refuses a password typed without a username, focuses the username, and does not save', async () => {
    const user = userEvent.setup()
    const { onSubmit } = renderForm()

    await fillNewHost(user)
    await user.click(basicToggle())
    await user.type(passwordInput(), 'longenough')
    await user.click(screen.getByTestId('proxy-host-save'))

    expect(usernameInput()).toHaveFocus()
    expect(onSubmit).not.toHaveBeenCalled()
  })

  it('refuses to enable a new gate without a password and focuses the password', async () => {
    const user = userEvent.setup()
    const { onSubmit } = renderForm()

    await fillNewHost(user)
    await user.click(basicToggle())
    await user.type(usernameInput(), 'alice')
    await user.click(screen.getByTestId('proxy-host-save'))

    expect(passwordInput()).toHaveFocus()
    expect(onSubmit).not.toHaveBeenCalled()
  })

  it('shows the translated message for a coded refusal from the server', async () => {
    const user = userEvent.setup()
    const onSubmit = async (): Promise<void> => {
      throw refusal(400, { error_code: 'basic_auth_password_too_short' })
    }
    renderForm({ onSubmit })

    await fillNewHost(user)
    await user.click(basicToggle())
    await user.type(usernameInput(), 'alice')
    await user.type(passwordInput(), 'longenough')
    await user.click(screen.getByTestId('proxy-host-save'))

    expect(await screen.findByText('The password must be at least 8 characters.')).toBeInTheDocument()
  })

  it('disables the sign-in gateway toggle, with a note, while the password prompt is on', async () => {
    renderForm({ host: existingHost() })

    await waitFor(() => expect(forwardAuthToggle()).toBeDisabled())
    expect(screen.getByText('Turn off the password prompt to use Charon sign-in for this host.')).toBeInTheDocument()
  })

  it('disables the password prompt toggle, with a note, while the sign-in gateway is on', async () => {
    renderForm({ host: existingHost({ basic_auth_enabled: false, forward_auth_enabled: true }) })

    await waitFor(() => expect(basicToggle()).toBeDisabled())
    expect(screen.getByText('Turn off Require Charon sign-in to use a password for this host.')).toBeInTheDocument()
  })

  it('warns a path host when the main host has the password prompt and the path does not', () => {
    const mainHost = { ...mockProxyHosts[0], uuid: 'main', name: 'Main', domain_names: 'vault.example.com', path_prefix: undefined, basic_auth_enabled: true } as ProxyHost
    const pathHost = { ...mainHost, uuid: 'path', name: 'Deploy', path_prefix: '/deploy', basic_auth_enabled: false } as ProxyHost
    vi.mocked(useProxyHosts).mockReturnValue({ hosts: [mainHost, pathHost] } as unknown as ReturnType<typeof useProxyHosts>)
    renderForm({ host: pathHost })

    expect(
      screen.getByText(
        'The main host uses the password prompt. This path does not, so requests to it skip those checks.',
      ),
    ).toBeInTheDocument()
  })

  it('keeps the stored password on a duplicate, whose copy carries the stored-password flag', () => {
    renderForm({ host: existingHost({ uuid: 'copy', name: 'Vault (Copy)' }) })

    expect(basicToggle()).toBeChecked()
    expect(passwordInput()).toHaveAttribute('placeholder', 'Leave blank to keep the current password')
  })
})
