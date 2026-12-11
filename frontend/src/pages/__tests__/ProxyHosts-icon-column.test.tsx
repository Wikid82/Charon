import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import { vi, describe, it, expect, beforeEach } from 'vitest'

import * as accessListsApi from '../../api/accessLists'
import * as certificatesApi from '../../api/certificates'
import * as proxyHostsApi from '../../api/proxyHosts'
import * as settingsApi from '../../api/settings'
import * as uptimeApi from '../../api/uptime'
import { createMockProxyHost } from '../../testUtils/createMockProxyHost'
import ProxyHosts from '../ProxyHosts'

import type { IconView } from '../../api/hostIconTypes'

vi.mock('../../hooks/useAuth', () => ({
  useAuth: () => ({ user: { user_id: 1, role: 'admin' } }),
}))

vi.mock('react-hot-toast', () => ({ toast: { success: vi.fn(), error: vi.fn(), loading: vi.fn(), dismiss: vi.fn() } }))

vi.mock('../../api/proxyHosts', () => ({
  getProxyHosts: vi.fn(),
  createProxyHost: vi.fn(),
  updateProxyHost: vi.fn(),
  deleteProxyHost: vi.fn(),
  bulkUpdateACL: vi.fn(),
  testProxyHostConnection: vi.fn(),
}))

vi.mock('../../api/certificates', () => ({ getCertificates: vi.fn() }))
vi.mock('../../api/accessLists', () => ({ accessListsApi: { list: vi.fn() } }))
vi.mock('../../api/settings', () => ({ getSettings: vi.fn() }))
vi.mock('../../api/backups', () => ({ createBackup: vi.fn() }))
vi.mock('../../api/uptime', () => ({ getMonitors: vi.fn() }))
vi.mock('../../hooks/useSecurityHeaders', () => ({
  useSecurityHeaderProfiles: vi.fn(() => ({ data: [], isLoading: false, error: null })),
}))
vi.mock('../../hooks/useProxyGroups', () => ({
  useProxyGroups: vi.fn(() => ({ data: [], isLoading: false, error: null })),
  useCreateProxyGroup: vi.fn(() => ({ mutateAsync: vi.fn(), isPending: false })),
  useUpdateProxyGroup: vi.fn(() => ({ mutateAsync: vi.fn(), isPending: false })),
  useDeleteProxyGroup: vi.fn(() => ({ mutateAsync: vi.fn(), isPending: false })),
}))

const ICON_URL = '/api/v1/auth/host-icons/plex.png'
const plexIcon: IconView = { source: 'selfhst', url: ICON_URL }

const renderPage = () => {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: 0 }, mutations: { retry: false } } })
  return render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter>
        <ProxyHosts />
      </MemoryRouter>
    </QueryClientProvider>
  )
}

const mockPageData = (hosts: ReturnType<typeof createMockProxyHost>[]) => {
  vi.mocked(proxyHostsApi.getProxyHosts).mockResolvedValue(hosts)
  vi.mocked(certificatesApi.getCertificates).mockResolvedValue([])
  vi.mocked(accessListsApi.accessListsApi.list).mockResolvedValue([])
  vi.mocked(settingsApi.getSettings).mockResolvedValue({})
  vi.mocked(uptimeApi.getMonitors).mockResolvedValue([])
}

/** Returns the table row that contains the host name. */
const rowFor = (name: string): HTMLElement => {
  const row = screen.getAllByRole('row').find((r) => within(r).queryByText(name) !== null)
  if (!row) throw new Error(`no table row for host "${name}"`)
  return row
}

describe('ProxyHosts list - icon column', () => {
  beforeEach(() => vi.clearAllMocks())

  it('renders the host icon image in the leading column for a host with an icon', async () => {
    mockPageData([createMockProxyHost({ uuid: 'h1', name: 'Plex Host', domain_names: 'plex.example.com', icon: plexIcon })])

    renderPage()

    const row = await waitFor(() => rowFor('Plex Host'))
    const img = within(row).getByTestId('host-icon-image')
    expect(img.getAttribute('src')).toBe(ICON_URL)
    expect(img.getAttribute('width')).toBe('32')
    expect(img.getAttribute('height')).toBe('32')
    // Cell 0 is the selection checkbox; the icon column is the first data cell.
    expect(within(row).getAllByRole('cell')[1]).toContainElement(img)
  })

  it('renders no letter fallback for a host without an icon', async () => {
    mockPageData([createMockProxyHost({ uuid: 'h2', name: 'Bare Host', domain_names: 'bare.example.com', icon: null })])

    renderPage()

    const row = await waitFor(() => rowFor('Bare Host'))
    const iconCell = within(row).getAllByRole('cell')[1]
    expect(within(iconCell).queryByTestId('host-icon-image')).toBeNull()
    expect(iconCell).toBeEmptyDOMElement()
  })

  it('treats an omitted icon key the same as null', async () => {
    mockPageData([createMockProxyHost({ uuid: 'h3', name: 'Legacy Host', domain_names: 'legacy.example.com' })])

    renderPage()

    const row = await waitFor(() => rowFor('Legacy Host'))
    expect(within(row).queryByTestId('host-icon-image')).toBeNull()
    expect(within(within(row).getAllByRole('cell')[1]).queryByRole('img')).toBeNull()
    expect(within(row).getAllByRole('cell')[1]).toBeEmptyDOMElement()
  })

  it('keeps the existing columns and their content after the icon column is added', async () => {
    mockPageData([
      createMockProxyHost({
        uuid: 'h4',
        name: 'Full Host',
        domain_names: 'full.example.com',
        forward_host: '10.0.0.5',
        forward_port: 9000,
        ssl_forced: true,
        websocket_support: true,
        enabled: true,
        icon: plexIcon,
      }),
    ])

    renderPage()

    const row = await waitFor(() => rowFor('Full Host'))
    expect(within(row).getByText('full.example.com')).toBeTruthy()
    expect(within(row).getByText('http://10.0.0.5:9000')).toBeTruthy()
    expect(within(row).getByRole('button', { name: /Edit proxy host Full Host/ })).toBeTruthy()
    expect(within(row).getByRole('button', { name: /Actions for proxy host Full Host/ })).toBeTruthy()
    expect(within(row).getByLabelText(/Disable proxy host Full Host/)).toBeTruthy()
  })

  it('exposes the icon column header to screen readers only', async () => {
    mockPageData([createMockProxyHost({ uuid: 'h5', name: 'Header Host', domain_names: 'header.example.com' })])

    renderPage()

    await waitFor(() => rowFor('Header Host'))
    const iconHeader = screen.getByText('Icon')
    expect(iconHeader.className).toContain('sr-only')
  })
})
