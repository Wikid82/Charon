import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { toast } from 'react-hot-toast'
import { MemoryRouter } from 'react-router'
import { vi, describe, it, expect, beforeEach } from 'vitest'

import * as accessListsApi from '../../api/accessLists'
import * as backupsApi from '../../api/backups'
import * as certificatesApi from '../../api/certificates'
import * as proxyHostsApi from '../../api/proxyHosts'
import * as settingsApi from '../../api/settings'
import * as uptimeApi from '../../api/uptime'
import { createMockProxyHost } from '../../testUtils/createMockProxyHost'
import ProxyHosts from '../ProxyHosts'

import type { ProxyHost, Certificate } from '../../api/proxyHosts'

vi.mock('react-hot-toast', () => ({
  toast: {
    success: vi.fn(),
    error: vi.fn(),
    loading: vi.fn(),
    dismiss: vi.fn()
  }
}))

vi.mock('../../api/proxyHosts', () => ({
  getProxyHosts: vi.fn(),
  createProxyHost: vi.fn(),
  updateProxyHost: vi.fn(),
  deleteProxyHost: vi.fn(),
  bulkUpdateACL: vi.fn(),
  testProxyHostConnection: vi.fn(),
}))

vi.mock('../../api/certificates', () => ({
  getCertificates: vi.fn(),
  deleteCertificate: vi.fn(),
  bulkDeleteCertificates: vi.fn(),
}))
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

const createQueryClient = () => new QueryClient({
  defaultOptions: {
    queries: { retry: false, gcTime: 0 },
    mutations: { retry: false }
  }
})

const renderWithProviders = (ui: React.ReactNode) => {
  const queryClient = createQueryClient()
  return render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter>{ui}</MemoryRouter>
    </QueryClientProvider>
  )
}

const baseHost = (overrides: Partial<ProxyHost> = {}) => createMockProxyHost(overrides)

/** Opens the (single) row's kebab menu and clicks "Delete" (the menu is portalled outside the row). */
const openRowDeleteMenuItem = async (): Promise<void> => {
  const kebab = screen.getByRole('button', { name: /^Actions for proxy host/ })
  await userEvent.click(kebab)
  await userEvent.click(await screen.findByRole('menuitem', { name: 'Delete' }))
}

/** Opens the kebab menu for the row containing `hostName` and clicks "Delete". */
const deleteHostRow = async (hostName: string): Promise<void> => {
  const row = screen.getAllByRole('row').find((candidate) => candidate.textContent?.includes(hostName))
  if (!row) throw new Error(`no row for ${hostName}`)
  await userEvent.click(within(row).getByRole('button', { name: /^Actions for proxy host/ }))
  await userEvent.click(await screen.findByRole('menuitem', { name: 'Delete' }))
}

/** Selects every row, runs the toolbar bulk delete, and confirms the host deletion modal. */
const bulkDeleteAllHostsAndConfirmCerts = async () => {
  await userEvent.click(screen.getByLabelText('Select all rows'))

  expect(await screen.findByText('Manage ACL')).toBeTruthy()
  const manageACLButton = screen.getByText('Manage ACL')
  const bulkDeleteButton = manageACLButton.parentElement?.querySelector('button:last-child') as HTMLButtonElement
  await userEvent.click(bulkDeleteButton)

  expect(await screen.findByText(/Delete 2 Proxy Host/)).toBeTruthy()
  await userEvent.click(screen.getByRole('button', { name: /Delete Permanently/i }))
}

/** Ticks the certificate deletion checkbox in the cleanup dialog and confirms it. */
const confirmCertificateCleanup = async () => {
  const certCheckbox = document.getElementById('delete_certs') as HTMLInputElement
  await userEvent.click(certCheckbox)

  const deleteButtons = screen.getAllByRole('button', { name: 'Delete' })
  await userEvent.click(deleteButtons[deleteButtons.length - 1])
}

describe('ProxyHosts - Certificate Cleanup Prompts', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.mocked(accessListsApi.accessListsApi.list).mockResolvedValue([])
    vi.mocked(settingsApi.getSettings).mockResolvedValue({})
    vi.mocked(uptimeApi.getMonitors).mockResolvedValue([])
    vi.mocked(backupsApi.createBackup).mockResolvedValue({ job_id: 'job-1', type: 'create', status: 'pending' })
  })

  it('prompts to delete certificate when deleting proxy host with unique custom cert', async () => {
    const cert: Certificate = {
      id: 1,
      uuid: 'cert-1',
      provider: 'custom',
      name: 'CustomCert',
      domains: 'test.com',
      expires_at: '2026-01-01T00:00:00Z'
    }
    const host = baseHost({
      uuid: 'h1',
      name: 'Host1',
      certificate_id: 1,
      certificate: cert
    })

    vi.mocked(proxyHostsApi.getProxyHosts).mockResolvedValue([host])
    vi.mocked(certificatesApi.getCertificates).mockResolvedValue([])
    vi.mocked(proxyHostsApi.deleteProxyHost).mockResolvedValue()
    vi.mocked(certificatesApi.deleteCertificate).mockResolvedValue()

    renderWithProviders(<ProxyHosts />)
    expect(await screen.findByText('Host1')).toBeTruthy()

    // Click row delete button
    await openRowDeleteMenuItem()

    // First dialog appears - "Delete Proxy Host?" confirmation
    await waitFor(() => {
      expect(screen.getByText('Delete Proxy Host?')).toBeTruthy()
    })

    // Click "Delete" in the confirmation dialog to proceed
    const confirmDelete = screen.getAllByRole('button', { name: 'Delete' })
    await userEvent.click(confirmDelete[confirmDelete.length - 1])

    // Now Certificate cleanup dialog should appear (custom modal, not Radix)
    await waitFor(() => {
      expect(screen.getByText(/orphaned certificate/i)).toBeTruthy()
      expect(screen.getByText('CustomCert')).toBeTruthy()
    })

    // Find the native checkbox by id="delete_certs"
    const checkbox = document.getElementById('delete_certs') as HTMLInputElement
    expect(checkbox).toBeTruthy()
    expect(checkbox.checked).toBe(false)

    // Check the checkbox to delete certificate
    await userEvent.click(checkbox)

    // Confirm deletion in the CertificateCleanupDialog
    const submitButton = screen.getAllByRole('button', { name: 'Delete' })
    await userEvent.click(submitButton[submitButton.length - 1])

    await waitFor(() => {
      expect(proxyHostsApi.deleteProxyHost).toHaveBeenCalledWith('h1')
      expect(certificatesApi.deleteCertificate).toHaveBeenCalledWith('cert-1')
    })
  })

  it('does NOT prompt for certificate deletion when cert is shared by multiple hosts', async () => {
    const cert: Certificate = {
      id: 1,
      uuid: 'cert-1',
      provider: 'custom',
      name: 'SharedCert',
      domains: 'shared.com',
      expires_at: '2026-01-01T00:00:00Z'
    }
    const host1 = baseHost({ uuid: 'h1', name: 'Host1', certificate_id: 1, certificate: cert })
    const host2 = baseHost({ uuid: 'h2', name: 'Host2', certificate_id: 1, certificate: cert })

    vi.mocked(proxyHostsApi.getProxyHosts).mockResolvedValue([host1, host2])
    vi.mocked(certificatesApi.getCertificates).mockResolvedValue([])
    vi.mocked(proxyHostsApi.deleteProxyHost).mockResolvedValue()

    renderWithProviders(<ProxyHosts />)
    expect(await screen.findByText('Host1')).toBeTruthy()

    await deleteHostRow('Host1')

    // Should show standard confirmation dialog (not cert cleanup)
    await waitFor(() => {
      expect(screen.getByText(/Delete Proxy Host\?/)).toBeTruthy()
    })

    // There should NOT be an orphaned certificate checkbox since cert is still used by Host2
    expect(screen.queryByText(/orphaned certificate/i)).toBeNull()

    // Click Delete to confirm
    const confirmDeleteBtn = screen.getAllByRole('button', { name: 'Delete' })
    await userEvent.click(confirmDeleteBtn[confirmDeleteBtn.length - 1])

    await waitFor(() => {
      expect(proxyHostsApi.deleteProxyHost).toHaveBeenCalledWith('h1')
    })
    expect(certificatesApi.deleteCertificate).not.toHaveBeenCalled()
  })

  it('does NOT prompt for production Let\'s Encrypt certificates', async () => {
    const cert: Certificate = {
      id: 1,
      uuid: 'cert-1',
      provider: 'letsencrypt',
      name: 'LE Prod',
      domains: 'prod.com',
      expires_at: '2026-01-01T00:00:00Z'
    }
    const host = baseHost({ uuid: 'h1', name: 'Host1', certificate_id: 1, certificate: cert })

    vi.mocked(proxyHostsApi.getProxyHosts).mockResolvedValue([host])
    vi.mocked(certificatesApi.getCertificates).mockResolvedValue([])
    vi.mocked(proxyHostsApi.deleteProxyHost).mockResolvedValue()

    renderWithProviders(<ProxyHosts />)
    expect(await screen.findByText('Host1')).toBeTruthy()

    await openRowDeleteMenuItem()

    // Should show standard confirmation dialog (not cert cleanup with orphan checkbox)
    await waitFor(() => {
      expect(screen.getByText(/Delete Proxy Host\?/)).toBeTruthy()
    })

    // There should NOT be an orphaned certificate option for production Let's Encrypt
    expect(screen.queryByText(/orphaned certificate/i)).toBeNull()

    // Click Delete to confirm
    const confirmDeleteBtn = screen.getAllByRole('button', { name: 'Delete' })
    await userEvent.click(confirmDeleteBtn[confirmDeleteBtn.length - 1])

    await waitFor(() => {
      expect(proxyHostsApi.deleteProxyHost).toHaveBeenCalledWith('h1')
    })
    expect(certificatesApi.deleteCertificate).not.toHaveBeenCalled()
  })

  it('prompts for staging certificates', async () => {
    const cert: Certificate = {
      id: 1,
      uuid: 'cert-1',
      provider: 'letsencrypt-staging',
      name: 'Staging Cert',
      domains: 'staging.com',
      expires_at: '2026-01-01T00:00:00Z'
    }
    const host = baseHost({ uuid: 'h1', name: 'Host1', certificate_id: 1, certificate: cert })

    vi.mocked(proxyHostsApi.getProxyHosts).mockResolvedValue([host])
    vi.mocked(certificatesApi.getCertificates).mockResolvedValue([])
    vi.mocked(proxyHostsApi.deleteProxyHost).mockResolvedValue()

    renderWithProviders(<ProxyHosts />)
    expect(await screen.findByText('Host1')).toBeTruthy()

    // Click row delete button
    await openRowDeleteMenuItem()

    // First dialog appears - "Delete Proxy Host?" confirmation
    await waitFor(() => {
      expect(screen.getByText('Delete Proxy Host?')).toBeTruthy()
    })

    // Click "Delete" in the confirmation dialog to proceed
    const confirmDelete = screen.getAllByRole('button', { name: 'Delete' })
    await userEvent.click(confirmDelete[confirmDelete.length - 1])

    // Certificate cleanup dialog should appear for staging certs
    await waitFor(() => {
      expect(screen.getByText(/orphaned certificate/i)).toBeTruthy()
    })

    // Decline certificate deletion (click Delete without checking the box)
    const deleteButtons = screen.getAllByRole('button', { name: 'Delete' })
    await userEvent.click(deleteButtons[deleteButtons.length - 1])

    await waitFor(() => {
      expect(proxyHostsApi.deleteProxyHost).toHaveBeenCalledWith('h1')
      expect(certificatesApi.deleteCertificate).not.toHaveBeenCalled()
    })
  })

  it('handles certificate deletion failure gracefully', async () => {
    const cert: Certificate = {
      id: 1,
      uuid: 'cert-1',
      provider: 'custom',
      name: 'CustomCert',
      domains: 'custom.com',
      expires_at: '2026-01-01T00:00:00Z'
    }
    const host = baseHost({ uuid: 'h1', name: 'Host1', certificate_id: 1, certificate: cert })

    vi.mocked(proxyHostsApi.getProxyHosts).mockResolvedValue([host])
    vi.mocked(certificatesApi.getCertificates).mockResolvedValue([])
    vi.mocked(proxyHostsApi.deleteProxyHost).mockResolvedValue()
    vi.mocked(certificatesApi.deleteCertificate).mockRejectedValue(
      new Error('Certificate is still in use')
    )

    renderWithProviders(<ProxyHosts />)
    expect(await screen.findByText('Host1')).toBeTruthy()

    // Click row delete button
    await openRowDeleteMenuItem()

    // First dialog appears
    expect(await screen.findByText('Delete Proxy Host?')).toBeTruthy()

    // Click "Delete" in the confirmation dialog
    const confirmDelete = screen.getAllByRole('button', { name: 'Delete' })
    await userEvent.click(confirmDelete[confirmDelete.length - 1])

    // Certificate cleanup dialog should appear
    expect(await screen.findByText(/orphaned certificate/i)).toBeTruthy()

    // Check the certificate deletion checkbox
    const checkbox = document.getElementById('delete_certs') as HTMLInputElement
    await userEvent.click(checkbox)

    // Confirm deletion
    const deleteButtons = screen.getAllByRole('button', { name: 'Delete' })
    await userEvent.click(deleteButtons[deleteButtons.length - 1])

    await waitFor(() => {
      expect(proxyHostsApi.deleteProxyHost).toHaveBeenCalledWith('h1')
      expect(certificatesApi.deleteCertificate).toHaveBeenCalledWith('cert-1')
    })

    // Toast should show error about certificate but host was deleted
    const toast = await import('react-hot-toast')
    await waitFor(() => {
      expect(toast.toast.error).toHaveBeenCalledWith(
        expect.stringContaining('failed to delete certificate')
      )
    })
  })

  it('bulk delete prompts for orphaned certificates', async () => {
    const cert: Certificate = {
      id: 1,
      uuid: 'cert-1',
      provider: 'custom',
      name: 'BulkCert',
      domains: 'bulk.com',
      expires_at: '2026-01-01T00:00:00Z'
    }
    const host1 = baseHost({ uuid: 'h1', name: 'Host1', certificate_id: 1, certificate: cert })
    const host2 = baseHost({ uuid: 'h2', name: 'Host2', certificate_id: 1, certificate: cert })

    vi.mocked(proxyHostsApi.getProxyHosts).mockResolvedValue([host1, host2])
    vi.mocked(certificatesApi.getCertificates).mockResolvedValue([])
    vi.mocked(proxyHostsApi.deleteProxyHost).mockResolvedValue()
    vi.mocked(certificatesApi.bulkDeleteCertificates).mockResolvedValue({ deleted: ['cert-1'], failed: [] })

    renderWithProviders(<ProxyHosts />)
    expect(await screen.findByText('Host1')).toBeTruthy()

    await bulkDeleteAllHostsAndConfirmCerts()

    // Should show certificate cleanup dialog (both hosts use same cert, deleting both = orphaned)
    await waitFor(() => {
      expect(screen.getByText(/orphaned certificate/i)).toBeTruthy()
      expect(screen.getByText('BulkCert')).toBeTruthy()
    })

    await confirmCertificateCleanup()

    await waitFor(() => {
      expect(proxyHostsApi.deleteProxyHost).toHaveBeenCalledWith('h1')
      expect(certificatesApi.bulkDeleteCertificates).toHaveBeenCalledWith(['cert-1'])
    })
    expect(proxyHostsApi.deleteProxyHost).toHaveBeenCalledWith('h2')
    expect(certificatesApi.deleteCertificate).not.toHaveBeenCalled()
    expect(toast.success).toHaveBeenCalledWith('Deleted 2 host(s) and 1 certificate(s)')
  })

  it('bulk delete sends all orphaned certificate uuids in one bulk request', async () => {
    const certOne: Certificate = { id: 1, uuid: 'cert-1', provider: 'custom', name: 'CertOne', domains: 'one.com', expires_at: '2026-01-01T00:00:00Z' }
    const certTwo: Certificate = { id: 2, uuid: 'cert-2', provider: 'custom', name: 'CertTwo', domains: 'two.com', expires_at: '2026-01-01T00:00:00Z' }
    const host1 = baseHost({ uuid: 'h1', name: 'Host1', certificate_id: 1, certificate: certOne })
    const host2 = baseHost({ uuid: 'h2', name: 'Host2', certificate_id: 2, certificate: certTwo })

    vi.mocked(proxyHostsApi.getProxyHosts).mockResolvedValue([host1, host2])
    vi.mocked(certificatesApi.getCertificates).mockResolvedValue([])
    vi.mocked(proxyHostsApi.deleteProxyHost).mockResolvedValue()
    vi.mocked(certificatesApi.bulkDeleteCertificates).mockResolvedValue({ deleted: ['cert-1', 'cert-2'], failed: [] })

    renderWithProviders(<ProxyHosts />)
    expect(await screen.findByText('Host1')).toBeTruthy()

    await bulkDeleteAllHostsAndConfirmCerts()
    expect(await screen.findByText(/orphaned certificate/i)).toBeTruthy()
    await confirmCertificateCleanup()

    await waitFor(() => {
      expect(certificatesApi.bulkDeleteCertificates).toHaveBeenCalledTimes(1)
    })
    expect(certificatesApi.bulkDeleteCertificates).toHaveBeenCalledWith(['cert-1', 'cert-2'])
    expect(certificatesApi.deleteCertificate).not.toHaveBeenCalled()
    expect(toast.success).toHaveBeenCalledWith('Deleted 2 host(s) and 2 certificate(s)')
  })

  it('bulk delete reports partial certificate failures from the bulk response', async () => {
    const certOne: Certificate = { id: 1, uuid: 'cert-1', provider: 'custom', name: 'CertOne', domains: 'one.com', expires_at: '2026-01-01T00:00:00Z' }
    const certTwo: Certificate = { id: 2, uuid: 'cert-2', provider: 'custom', name: 'CertTwo', domains: 'two.com', expires_at: '2026-01-01T00:00:00Z' }
    const host1 = baseHost({ uuid: 'h1', name: 'Host1', certificate_id: 1, certificate: certOne })
    const host2 = baseHost({ uuid: 'h2', name: 'Host2', certificate_id: 2, certificate: certTwo })

    vi.mocked(proxyHostsApi.getProxyHosts).mockResolvedValue([host1, host2])
    vi.mocked(certificatesApi.getCertificates).mockResolvedValue([])
    vi.mocked(proxyHostsApi.deleteProxyHost).mockResolvedValue()
    vi.mocked(certificatesApi.bulkDeleteCertificates).mockResolvedValue({
      deleted: ['cert-1'],
      failed: [{ uuid: 'cert-2', reason: 'in_use' }],
    })

    renderWithProviders(<ProxyHosts />)
    expect(await screen.findByText('Host1')).toBeTruthy()

    await bulkDeleteAllHostsAndConfirmCerts()
    expect(await screen.findByText(/orphaned certificate/i)).toBeTruthy()
    await confirmCertificateCleanup()

    await waitFor(() => {
      expect(toast.error).toHaveBeenCalledWith('Deleted 2 host(s) and 1 certificate(s), 1 certificate(s) failed')
    })
    expect(certificatesApi.bulkDeleteCertificates).toHaveBeenCalledWith(['cert-1', 'cert-2'])
    expect(toast.success).not.toHaveBeenCalledWith(expect.stringContaining('certificate(s)'))
  })

  it('bulk delete counts every certificate as failed when the bulk request rejects', async () => {
    const certOne: Certificate = { id: 1, uuid: 'cert-1', provider: 'custom', name: 'CertOne', domains: 'one.com', expires_at: '2026-01-01T00:00:00Z' }
    const certTwo: Certificate = { id: 2, uuid: 'cert-2', provider: 'custom', name: 'CertTwo', domains: 'two.com', expires_at: '2026-01-01T00:00:00Z' }
    const host1 = baseHost({ uuid: 'h1', name: 'Host1', certificate_id: 1, certificate: certOne })
    const host2 = baseHost({ uuid: 'h2', name: 'Host2', certificate_id: 2, certificate: certTwo })

    vi.mocked(proxyHostsApi.getProxyHosts).mockResolvedValue([host1, host2])
    vi.mocked(certificatesApi.getCertificates).mockResolvedValue([])
    vi.mocked(proxyHostsApi.deleteProxyHost).mockResolvedValue()
    vi.mocked(certificatesApi.bulkDeleteCertificates).mockRejectedValue(new Error('backup failed'))

    renderWithProviders(<ProxyHosts />)
    expect(await screen.findByText('Host1')).toBeTruthy()

    await bulkDeleteAllHostsAndConfirmCerts()
    expect(await screen.findByText(/orphaned certificate/i)).toBeTruthy()
    await confirmCertificateCleanup()

    await waitFor(() => {
      expect(toast.error).toHaveBeenCalledWith('Deleted 2 host(s) and 0 certificate(s), 2 certificate(s) failed')
    })
    expect(certificatesApi.bulkDeleteCertificates).toHaveBeenCalledTimes(1)
    expect(certificatesApi.deleteCertificate).not.toHaveBeenCalled()
  })

  it('bulk delete does NOT prompt when certificate is still used by other hosts', async () => {
    const cert: Certificate = {
      id: 1,
      uuid: 'cert-1',
      provider: 'custom',
      name: 'SharedCert',
      domains: 'shared.com',
      expires_at: '2026-01-01T00:00:00Z'
    }
    const host1 = baseHost({ uuid: 'h1', name: 'Host1', certificate_id: 1, certificate: cert })
    const host2 = baseHost({ uuid: 'h2', name: 'Host2', certificate_id: 1, certificate: cert })
    const host3 = baseHost({ uuid: 'h3', name: 'Host3', certificate_id: 1, certificate: cert })

    vi.mocked(proxyHostsApi.getProxyHosts).mockResolvedValue([host1, host2, host3])
    vi.mocked(certificatesApi.getCertificates).mockResolvedValue([])
    vi.mocked(proxyHostsApi.deleteProxyHost).mockResolvedValue()

    renderWithProviders(<ProxyHosts />)
    expect(await screen.findByText('Host1')).toBeTruthy()

    // Select only host1 and host2 (host3 still uses the cert)
    const host1Row = screen.getByText('Host1').closest('tr') as HTMLTableRowElement
    const host2Row = screen.getByText('Host2').closest('tr') as HTMLTableRowElement
    // Get the Radix Checkbox in each row (first checkbox, not the Switch which is input[type=checkbox].sr-only)
    const host1Checkbox = within(host1Row).getByLabelText(/Select row h1/)
    const host2Checkbox = within(host2Row).getByLabelText(/Select row h2/)

    await userEvent.click(host1Checkbox)
    await userEvent.click(host2Checkbox)

    // Wait for bulk operations to be available
    expect(await screen.findByText('Bulk Apply')).toBeTruthy()

    // Click bulk delete - find the delete button in the toolbar (after Manage ACL)
    const manageACLButton = screen.getByText('Manage ACL')
    const bulkDeleteButton = manageACLButton.parentElement?.querySelector('button:last-child') as HTMLButtonElement
    await userEvent.click(bulkDeleteButton)

    // Confirm in modal - text uses pluralized form "Proxy Host(s)"
    expect(await screen.findByText(/Delete 2 Proxy Host/)).toBeTruthy()
    const deletePermBtn = screen.getByRole('button', { name: /Delete Permanently/i })
    await userEvent.click(deletePermBtn)

    // Should NOT show certificate cleanup dialog (host3 still uses it)
    // It will directly delete without showing the orphaned cert dialog
    await waitFor(() => {
      expect(proxyHostsApi.deleteProxyHost).toHaveBeenCalledWith('h1')
      expect(certificatesApi.deleteCertificate).not.toHaveBeenCalled()
    })
    expect(proxyHostsApi.deleteProxyHost).toHaveBeenCalledWith('h2')
  })

  it('allows cancelling certificate cleanup dialog', async () => {
    const cert: Certificate = {
      id: 1,
      uuid: 'cert-1',
      provider: 'custom',
      name: 'CustomCert',
      domains: 'test.com',
      expires_at: '2026-01-01T00:00:00Z'
    }
    const host = baseHost({ uuid: 'h1', name: 'Host1', certificate_id: 1, certificate: cert })

    vi.mocked(proxyHostsApi.getProxyHosts).mockResolvedValue([host])
    vi.mocked(certificatesApi.getCertificates).mockResolvedValue([])

    renderWithProviders(<ProxyHosts />)
    expect(await screen.findByText('Host1')).toBeTruthy()

    await openRowDeleteMenuItem()

    // Certificate cleanup dialog appears
    expect(await screen.findByText('Delete Proxy Host?')).toBeTruthy()

    // Click Cancel
    const cancelBtn = screen.getByRole('button', { name: 'Cancel' })
    await userEvent.click(cancelBtn)

    // Dialog should close, nothing deleted
    await waitFor(() => {
      expect(screen.queryByText('Delete Proxy Host?')).toBeFalsy()
      expect(proxyHostsApi.deleteProxyHost).not.toHaveBeenCalled()
      expect(certificatesApi.deleteCertificate).not.toHaveBeenCalled()
    })
  })

  it('default state is unchecked for certificate deletion (conservative)', async () => {
    const cert: Certificate = {
      id: 1,
      uuid: 'cert-1',
      provider: 'custom',
      name: 'CustomCert',
      domains: 'test.com',
      expires_at: '2026-01-01T00:00:00Z'
    }
    const host = baseHost({ uuid: 'h1', name: 'Host1', certificate_id: 1, certificate: cert })

    vi.mocked(proxyHostsApi.getProxyHosts).mockResolvedValue([host])
    vi.mocked(certificatesApi.getCertificates).mockResolvedValue([])
    vi.mocked(proxyHostsApi.deleteProxyHost).mockResolvedValue()

    renderWithProviders(<ProxyHosts />)
    expect(await screen.findByText('Host1')).toBeTruthy()

    // Click row delete button
    await openRowDeleteMenuItem()

    // First dialog appears
    expect(await screen.findByText('Delete Proxy Host?')).toBeTruthy()

    // Click "Delete" in the confirmation dialog
    const confirmDelete = screen.getAllByRole('button', { name: 'Delete' })
    await userEvent.click(confirmDelete[confirmDelete.length - 1])

    // Certificate cleanup dialog should appear
    expect(await screen.findByText(/orphaned certificate/i)).toBeTruthy()

    // Checkbox should be unchecked by default
    const checkbox = document.getElementById('delete_certs') as HTMLInputElement
    expect(checkbox.checked).toBe(false)

    // Confirm deletion without checking the box
    const deleteButtons = screen.getAllByRole('button', { name: 'Delete' })
    await userEvent.click(deleteButtons[deleteButtons.length - 1])

    await waitFor(() => {
      expect(proxyHostsApi.deleteProxyHost).toHaveBeenCalledWith('h1')
      expect(certificatesApi.deleteCertificate).not.toHaveBeenCalled()
    })
  })
})
