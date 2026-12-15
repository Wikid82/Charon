import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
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

const MAIN_HOST_UUID = 'main-host'

/** A host-only host on site.example.com with the protections a main host usually has. */
const mainHost: ProxyHost = {
  ...mockProxyHosts[0],
  uuid: MAIN_HOST_UUID,
  name: 'Main Site',
  domain_names: 'site.example.com',
  path_prefix: undefined,
  forward_auth_enabled: true,
  block_exploits: true,
  waf_disabled: false,
  access_list_id: 'acl-1',
  access_list: { uuid: 'acl-1', name: 'Office', description: '', type: 'allow' },
  security_header_profile_id: null,
  security_header_profile: null,
}

/** An existing path host on the same domain, with no protections of its own. */
const deployHost: ProxyHost = {
  ...mainHost,
  uuid: 'deploy-host',
  name: 'Deploy',
  path_prefix: '/deploy',
  forward_auth_enabled: false,
  block_exploits: false,
  access_list_id: null,
  access_list: null,
}

const renderForm = (props: { host?: ProxyHost; hosts?: ProxyHost[]; onSubmit?: (data: Partial<ProxyHost>) => Promise<void> } = {}) => {
  vi.mocked(useProxyHosts).mockReturnValue({ hosts: props.hosts ?? [] } as unknown as ReturnType<typeof useProxyHosts>)
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } })
  const onSubmit = props.onSubmit ?? vi.fn(() => Promise.resolve())
  render(
    <QueryClientProvider client={queryClient}>
      <ProxyHostForm host={props.host} onSubmit={onSubmit} onCancel={vi.fn()} />
    </QueryClientProvider>,
  )
  return { onSubmit }
}

/** Fills the fields a create needs so that only the Path field varies between tests. */
const fillNewHost = async (user: ReturnType<typeof userEvent.setup>, domain = 'site.example.com') => {
  await user.type(screen.getByLabelText(/^Name/), 'Deploy Hook')
  await user.type(screen.getByLabelText(/Domain Names/), domain)
  await user.type(screen.getByLabelText(/^Host$/), 'localhost')
  await user.clear(screen.getByLabelText(/^Port$/))
  await user.type(screen.getByLabelText(/^Port$/), '8080')
}

describe('ProxyHostForm Path field', () => {
  beforeEach(() => {
    vi.mocked(useAuth).mockReturnValue({ user: { user_id: 1, role: 'admin' } } as unknown as ReturnType<typeof useAuth>)
  })

  it('renders the Path field with its label, placeholder, and help text', () => {
    renderForm({ hosts: [mainHost] })

    const field = screen.getByLabelText('Path (optional)')
    expect(field).toHaveAttribute('id', 'path-prefix')
    expect(field).toHaveAttribute('placeholder', '/deploy')
    expect(field).toHaveAccessibleDescription(/Sends only this path of the domain/)
  })

  it('shows no passive note until the prefix names a main host', async () => {
    const user = userEvent.setup()
    renderForm({ hosts: [] })

    await user.type(screen.getByLabelText(/Domain Names/), 'site.example.com')
    await user.type(screen.getByLabelText('Path (optional)'), '/deploy')

    expect(screen.queryByText(/HTTPS for this domain is taken from the main host/)).not.toBeInTheDocument()
    expect(screen.queryByText(/The main host uses/)).not.toBeInTheDocument()
  })

  it('names the main host for HTTPS once a prefix is set', async () => {
    const user = userEvent.setup()
    renderForm({ hosts: [mainHost] })

    await user.type(screen.getByLabelText(/Domain Names/), 'site.example.com')
    await user.type(screen.getByLabelText('Path (optional)'), '/deploy')

    expect(screen.getByText('HTTPS for this domain is taken from the main host, Main Site.')).toBeInTheDocument()
  })

  it('lists the protections an existing path host lacks compared with the main host', () => {
    renderForm({ host: deployHost, hosts: [mainHost, deployHost] })

    expect(
      screen.getByText(
        'The main host uses the sign-in gateway, an access list, and exploit blocking. This path does not, so requests to it skip those checks.',
      ),
    ).toBeInTheDocument()
  })

  it('prefills the main host protections on create, without prompting', async () => {
    const user = userEvent.setup()
    renderForm({ hosts: [mainHost] })

    await user.type(screen.getByLabelText(/Domain Names/), 'site.example.com')
    await user.type(screen.getByLabelText('Path (optional)'), '/deploy')

    expect(screen.getByRole('checkbox', { name: 'Require Charon sign-in' })).toBeChecked()
    expect(screen.queryByText(/The main host uses/)).not.toBeInTheDocument()
  })

  it('prefills when the whole path arrives in one change, as a paste or a fill does', () => {
    renderForm({ hosts: [mainHost] })

    fireEvent.change(screen.getByLabelText(/Domain Names/), { target: { value: 'site.example.com' } })
    fireEvent.change(screen.getByLabelText('Path (optional)'), { target: { value: '/deploy' } })

    expect(screen.getByRole('checkbox', { name: 'Require Charon sign-in' })).toBeChecked()
  })

  it('prefills for a short path', async () => {
    const user = userEvent.setup()
    renderForm({ hosts: [mainHost] })

    await user.type(screen.getByLabelText(/Domain Names/), 'site.example.com')
    await user.type(screen.getByLabelText('Path (optional)'), '/a')

    expect(screen.getByRole('checkbox', { name: 'Require Charon sign-in' })).toBeChecked()
  })

  it('prefills when Domain Names is entered after the path', async () => {
    const user = userEvent.setup()
    renderForm({ hosts: [mainHost] })

    await user.type(screen.getByLabelText('Path (optional)'), '/deploy')
    expect(screen.getByRole('checkbox', { name: 'Require Charon sign-in' })).not.toBeChecked()

    await user.type(screen.getByLabelText(/Domain Names/), 'site.example.com')

    expect(screen.getByRole('checkbox', { name: 'Require Charon sign-in' })).toBeChecked()
  })

  it('leaves a protection the user changed by hand alone when prefilling', async () => {
    const user = userEvent.setup()
    renderForm({ hosts: [{ ...mainHost, forward_auth_enabled: false, access_list_id: null, access_list: null }] })

    await user.type(screen.getByLabelText(/Domain Names/), 'site.example.com')
    await user.selectOptions(screen.getByLabelText('Block Exploits'), 'off')
    await user.type(screen.getByLabelText('Path (optional)'), '/deploy')

    expect(screen.getByLabelText('Block Exploits')).toHaveValue('off')
    expect(screen.getByText('The main host uses exploit blocking. This path does not, so requests to it skip those checks.')).toBeInTheDocument()
  })

  it('lists request filter blocking as missing when the path host only monitors', () => {
    const monitoringPath: ProxyHost = { ...deployHost, block_exploits: true, block_exploits_monitor: true }
    renderForm({ host: monitoringPath, hosts: [mainHost, monitoringPath] })

    expect(screen.getByLabelText('Block Exploits')).toHaveValue('monitor')
    expect(
      screen.getByText(
        'The main host uses the sign-in gateway, an access list, and blocking of requests that match common attack patterns (this path only records them). This path does not, so requests to it skip those checks.',
      ),
    ).toBeInTheDocument()
  })

  it('never prefills an existing host', async () => {
    const user = userEvent.setup()
    renderForm({ host: deployHost, hosts: [mainHost, deployHost] })

    await user.clear(screen.getByLabelText('Path (optional)'))
    await user.type(screen.getByLabelText('Path (optional)'), '/other')

    expect(screen.getByLabelText('Block Exploits')).toHaveValue('off')
    expect(screen.getByRole('checkbox', { name: 'Require Charon sign-in' })).not.toBeChecked()
  })

  it('shows the path error on blur and keeps the form from saving', async () => {
    const user = userEvent.setup()
    const { onSubmit } = renderForm({ hosts: [] })
    await fillNewHost(user)

    await user.type(screen.getByLabelText('Path (optional)'), 'deploy')
    await user.tab()

    expect(screen.getByRole('alert')).toHaveTextContent('Path must start with /.')
    expect(screen.getByLabelText('Path (optional)')).toHaveAttribute('aria-invalid', 'true')

    await user.click(screen.getByRole('button', { name: /^Save$/ }))

    expect(onSubmit).not.toHaveBeenCalled()
    expect(screen.getByLabelText('Path (optional)')).toHaveFocus()
  })

  it('sends the path prefix as a string, and an empty string once it is cleared', async () => {
    const user = userEvent.setup()
    const { onSubmit } = renderForm({ hosts: [] })
    await fillNewHost(user)
    await user.type(screen.getByLabelText('Path (optional)'), '/deploy')
    await user.click(screen.getByRole('button', { name: /^Save$/ }))

    await waitFor(() => expect(onSubmit).toHaveBeenCalledWith(expect.objectContaining({ path_prefix: '/deploy' })))
  })

  it('sends an empty path prefix when an existing path host is cleared', async () => {
    const user = userEvent.setup()
    const { onSubmit } = renderForm({ host: deployHost, hosts: [mainHost, deployHost] })

    await user.clear(screen.getByLabelText('Path (optional)'))
    await user.click(screen.getByRole('button', { name: /^Save$/ }))

    await waitFor(() => expect(onSubmit).toHaveBeenCalledWith(expect.objectContaining({ path_prefix: '' })))
  })
})
