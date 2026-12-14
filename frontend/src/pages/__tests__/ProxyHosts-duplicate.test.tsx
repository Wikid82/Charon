import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { toast } from 'react-hot-toast'
import { MemoryRouter } from 'react-router'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import * as accessListsApi from '../../api/accessLists'
import * as certificatesApi from '../../api/certificates'
import * as proxyHostsApi from '../../api/proxyHosts'
import * as settingsApi from '../../api/settings'
import { createMockProxyHost } from '../../testUtils/createMockProxyHost'
import ProxyHosts from '../ProxyHosts'

import type * as ProxyHostsModule from '../../api/proxyHosts'
import type { ProxyHostFormProps } from '../../components/ProxyHostForm'

vi.mock('react-hot-toast', () => ({
  toast: {
    success: vi.fn(),
    error: vi.fn(),
    loading: vi.fn(),
    dismiss: vi.fn(),
  },
}))

vi.mock('../../api/proxyHosts', async (importOriginal) => {
  const actual = await importOriginal<typeof ProxyHostsModule>()
  return {
    ...actual,
    getProxyHosts: vi.fn(),
    updateProxyHost: vi.fn(),
    duplicateProxyHost: vi.fn(),
  }
})

vi.mock('../../api/backups', () => ({
  createBackup: vi.fn(),
  getBackups: vi.fn(),
  restoreBackup: vi.fn(),
  deleteBackup: vi.fn(),
}))

vi.mock('../../api/certificates', () => ({
  getCertificates: vi.fn(),
}))

vi.mock('../../api/accessLists', () => ({
  accessListsApi: {
    list: vi.fn(),
    get: vi.fn(),
    getTemplates: vi.fn(),
    create: vi.fn(),
    update: vi.fn(),
    delete: vi.fn(),
    testIP: vi.fn(),
  },
}))

vi.mock('../../api/settings', () => ({
  getSettings: vi.fn(),
}))

vi.mock('../../hooks/useSecurityHeaders', () => ({
  useSecurityHeaderProfiles: vi.fn(() => ({ data: [], isLoading: false, error: null })),
}))

vi.mock('../../hooks/useProxyGroups', () => ({
  useProxyGroups: vi.fn(() => ({ data: [], isLoading: false, error: null })),
  useCreateProxyGroup: vi.fn(() => ({ mutateAsync: vi.fn(), isPending: false })),
  useUpdateProxyGroup: vi.fn(() => ({ mutateAsync: vi.fn(), isPending: false })),
  useDeleteProxyGroup: vi.fn(() => ({ mutateAsync: vi.fn(), isPending: false })),
}))

/** Stands in for the editor so these tests check what the page passes it, not the form's own behavior. */
vi.mock('../../components/ProxyHostForm', () => ({
  default: (props: ProxyHostFormProps) => (
    <div
      role="dialog"
      data-testid="editor-stub"
      data-host-uuid={props.host?.uuid ?? ''}
      data-duplicated-from={props.duplicatedFrom ?? ''}
    >
      <button type="button" onClick={props.onCancel}>stub-close</button>
    </div>
  ),
}))

const SOURCE = createMockProxyHost({
  uuid: 'host-1',
  name: 'Test Host 1',
  domain_names: 'test1.example.com',
  forward_host: '192.168.1.10',
})
const UNNAMED = createMockProxyHost({
  uuid: 'host-2',
  name: '',
  domain_names: 'test2.example.com',
  forward_host: '192.168.1.20',
})

const renderPage = () => {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: 0 }, mutations: { retry: false } },
  })
  return render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter>
        <ProxyHosts />
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

/** The list row for a host, found through its Edit button's accessible name. */
const rowFor = (domain: string): HTMLElement => {
  const row = screen.getAllByRole('row').find((candidate) => candidate.textContent?.includes(domain))
  if (!row) throw new Error(`no row for ${domain}`)
  return row
}

type UserEvent = ReturnType<typeof userEvent.setup>

/** Opens the kebab menu of the row whose host name contains `hostName`. */
const openRowMenu = async (user: UserEvent, hostName: string): Promise<void> => {
  await user.click(
    await screen.findByRole('button', {
      name: (accessibleName) =>
        accessibleName.startsWith('Actions for proxy host ') && accessibleName.includes(hostName),
    }),
  )
}

/** Opens a row's kebab menu and picks one of its items by visible label. */
const chooseRowAction = async (
  user: UserEvent,
  hostName: string,
  action: 'Duplicate' | 'Delete',
): Promise<void> => {
  await openRowMenu(user, hostName)
  await user.click(await screen.findByRole('menuitem', { name: action }))
}

describe('ProxyHosts duplicate action', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.mocked(proxyHostsApi.getProxyHosts).mockResolvedValue([SOURCE, UNNAMED])
    vi.mocked(certificatesApi.getCertificates).mockResolvedValue([])
    vi.mocked(accessListsApi.accessListsApi.list).mockResolvedValue([])
    vi.mocked(settingsApi.getSettings).mockResolvedValue({})
  })

  it('keeps Edit inline and moves Duplicate and Delete into a row kebab menu', async () => {
    const user = userEvent.setup()
    renderPage()
    await screen.findByRole('button', { name: 'Actions for proxy host Test Host 1' })
    const row = within(rowFor('test1.example.com'))

    expect(row.getByRole('button', { name: 'Edit proxy host Test Host 1' })).toBeInTheDocument()
    expect(row.queryByRole('button', { name: /^duplicate/i })).not.toBeInTheDocument()
    expect(row.queryByRole('button', { name: /^delete proxy host/i })).not.toBeInTheDocument()

    await user.click(row.getByRole('button', { name: 'Actions for proxy host Test Host 1' }))

    const items = await screen.findAllByRole('menuitem')
    expect(items.map((item) => item.textContent)).toEqual(['Duplicate', 'Delete'])
  })

  it('does not open the editor when the kebab menu is used', async () => {
    const user = userEvent.setup()
    renderPage()
    await screen.findByRole('button', { name: 'Actions for proxy host Test Host 1' })

    await user.click(
      within(rowFor('test1.example.com')).getByRole('button', { name: 'Actions for proxy host Test Host 1' }),
    )
    await screen.findByRole('menuitem', { name: 'Duplicate' })

    expect(screen.queryByTestId('editor-stub')).not.toBeInTheDocument()
  })

  it('sends the localized copy name and opens the editor on the returned copy with the notice', async () => {
    const user = userEvent.setup()
    const copy = createMockProxyHost({ uuid: 'copy-1', name: 'Test Host 1 (copy)', domain_names: 'copy.test1.example.com', enabled: false })
    vi.mocked(proxyHostsApi.duplicateProxyHost).mockResolvedValueOnce(copy)
    renderPage()

    await chooseRowAction(user, 'Test Host 1', 'Duplicate')

    await screen.findByTestId('editor-stub')
    expect(proxyHostsApi.duplicateProxyHost).toHaveBeenCalledWith('host-1', 'Test Host 1 (copy)')
    expect(screen.getByTestId('editor-stub')).toHaveAttribute('data-host-uuid', 'copy-1')
    expect(screen.getByTestId('editor-stub')).toHaveAttribute('data-duplicated-from', 'Test Host 1')
    expect(toast.success).toHaveBeenCalledWith('Copy created. It is turned off until you turn it on.')
  })

  it('sends no name for an unnamed host so the server keeps its empty name', async () => {
    const user = userEvent.setup()
    vi.mocked(proxyHostsApi.duplicateProxyHost).mockResolvedValueOnce(createMockProxyHost({ uuid: 'copy-2' }))
    renderPage()

    await chooseRowAction(user, 'test2.example.com', 'Duplicate')

    await waitFor(() => expect(proxyHostsApi.duplicateProxyHost).toHaveBeenCalledWith('host-2', undefined))
  })

  it('shows the server text in an error toast and opens no editor when the copy fails', async () => {
    const user = userEvent.setup()
    vi.mocked(proxyHostsApi.duplicateProxyHost).mockRejectedValueOnce(
      new Error("This host's domain names cannot be copied."),
    )
    renderPage()

    await chooseRowAction(user, 'Test Host 1', 'Duplicate')

    await waitFor(() =>
      expect(toast.error).toHaveBeenCalledWith("This host's domain names cannot be copied."),
    )
    expect(screen.queryByTestId('editor-stub')).not.toBeInTheDocument()
  })

  it('uses the generic text when the failure is not an Error', async () => {
    const user = userEvent.setup()
    vi.mocked(proxyHostsApi.duplicateProxyHost).mockRejectedValueOnce('boom')
    renderPage()

    await chooseRowAction(user, 'Test Host 1', 'Duplicate')

    await waitFor(() => expect(toast.error).toHaveBeenCalledWith('Could not duplicate the proxy host.'))
  })

  it('disables the Duplicate item while the copy is being made', async () => {
    const user = userEvent.setup()
    let finish: (host: proxyHostsApi.ProxyHost) => void = () => {}
    vi.mocked(proxyHostsApi.duplicateProxyHost).mockReturnValueOnce(
      new Promise<proxyHostsApi.ProxyHost>((resolve) => { finish = resolve }),
    )
    renderPage()
    await chooseRowAction(user, 'Test Host 1', 'Duplicate')

    await openRowMenu(user, 'Test Host 1')
    await waitFor(() =>
      expect(screen.getByRole('menuitem', { name: 'Duplicate' })).toHaveAttribute('aria-disabled', 'true'),
    )
    expect(screen.queryByTestId('editor-stub')).not.toBeInTheDocument()
    await user.keyboard('{Escape}')
    finish(createMockProxyHost({ uuid: 'copy-3' }))
    await screen.findByTestId('editor-stub')
    await user.click(screen.getByRole('button', { name: 'stub-close' }))

    await openRowMenu(user, 'Test Host 1')
    expect(await screen.findByRole('menuitem', { name: 'Duplicate' })).not.toHaveAttribute('aria-disabled', 'true')
  })

  it('clears the notice when the editor is later opened for a plain edit', async () => {
    const user = userEvent.setup()
    vi.mocked(proxyHostsApi.duplicateProxyHost).mockResolvedValueOnce(createMockProxyHost({ uuid: 'copy-4' }))
    renderPage()

    await chooseRowAction(user, 'Test Host 1', 'Duplicate')
    await screen.findByTestId('editor-stub')
    await user.click(screen.getByRole('button', { name: 'stub-close' }))
    await user.click(within(rowFor('test2.example.com')).getByRole('button', { name: /edit proxy host/i }))

    expect(screen.getByTestId('editor-stub')).toHaveAttribute('data-duplicated-from', '')
  })
})
