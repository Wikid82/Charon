import { screen, waitFor, within, fireEvent } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { act } from 'react'
import { vi, describe, it, expect, beforeEach, afterEach } from 'vitest'

import client from '../../api/client'
import * as proxyHostsApi from '../../api/proxyHosts'
import * as usersApi from '../../api/users'
import { useAuth } from '../../hooks/useAuth'
import { renderWithQueryClient } from '../../test-utils/renderWithQueryClient'
import { toast } from '../../utils/toast'
import UsersPage from '../UsersPage'

// Mock APIs
// Keep the real defaultPermissionMode so the invite modal exercises the same role defaults as the API layer.
vi.mock('../../api/users', async (importOriginal) => ({
  ...(await importOriginal<typeof usersApi>()),
  listUsers: vi.fn(),
  getUser: vi.fn(),
  createUser: vi.fn(),
  inviteUser: vi.fn(),
  updateUser: vi.fn(),
  deleteUser: vi.fn(),
  updateUserPermissions: vi.fn(),
  validateInvite: vi.fn(),
  acceptInvite: vi.fn(),
  previewInviteURL: vi.fn(),
  resendInvite: vi.fn(),
  getProfile: vi.fn(),
  updateProfile: vi.fn(),
  regenerateApiKey: vi.fn(),
  revokeApiKey: vi.fn(),
}))

vi.mock('../../hooks/useAuth', () => ({
  useAuth: vi.fn().mockReturnValue({
    user: { user_id: 1, role: 'admin', name: 'Admin User', email: 'admin@example.com' },
    changePassword: vi.fn().mockResolvedValue(undefined),
    refetchUser: vi.fn(),
    isAuthenticated: true,
    isLoading: false,
    login: vi.fn(),
    logout: vi.fn(),
  }),
}))

vi.mock('../../api/proxyHosts', () => ({
  getProxyHosts: vi.fn(),
}))

vi.mock('../../api/client', () => ({
  default: {
    get: vi.fn(),
    post: vi.fn(),
  },
}))

vi.mock('../../utils/toast', () => ({
  toast: {
    success: vi.fn(),
    error: vi.fn(),
  },
}))

const profileWithKey: usersApi.UserProfile = {
  id: 1,
  email: 'admin@example.com',
  name: 'Admin User',
  role: 'admin',
  has_api_key: true,
  api_key_prefix: 'charon_Ab3dE',
  api_key_created_at: '2026-01-01T00:00:00Z',
  api_key_last_used_at: null,
  auth_method: 'session',
}

const profileWithoutKey: usersApi.UserProfile = {
  ...profileWithKey,
  has_api_key: false,
  api_key_prefix: '',
  api_key_created_at: null,
}

const mockUsers = [
  {
    id: 1,
    uuid: '123-456',
    email: 'admin@example.com',
    name: 'Admin User',
    role: 'admin' as const,
    enabled: true,
    permission_mode: 'allow_all' as const,
    permitted_host_uuids: [],
    created_at: '2024-01-01T00:00:00Z',
    updated_at: '2024-01-01T00:00:00Z',
  },
  {
    id: 2,
    uuid: '789-012',
    email: 'user@example.com',
    name: 'Regular User',
    role: 'user' as const,
    enabled: true,
    invite_status: 'accepted' as const,
    permission_mode: 'allow_all' as const,
    permitted_host_uuids: [],
    created_at: '2024-01-01T00:00:00Z',
    updated_at: '2024-01-01T00:00:00Z',
  },
  {
    id: 3,
    uuid: '345-678',
    email: 'pending@example.com',
    name: '',
    role: 'user' as const,
    enabled: false,
    invite_status: 'pending' as const,
    permission_mode: 'deny_all' as const,
    permitted_host_uuids: [],
    created_at: '2024-01-01T00:00:00Z',
    updated_at: '2024-01-01T00:00:00Z',
  },
  {
    id: 4,
    uuid: '999-000',
    email: 'passthrough@example.com',
    name: 'Passthrough User',
    role: 'passthrough' as const,
    enabled: true,
    invite_status: 'accepted' as const,
    permission_mode: 'allow_all' as const,
    permitted_host_uuids: [],
    created_at: '2024-01-01T00:00:00Z',
    updated_at: '2024-01-01T00:00:00Z',
  },
]

const TEST_HOST_UUID = '6f1c2a3e-1111-4b2c-9d8e-0a1b2c3d4e5f'

const mockProxyHosts = [
  {
    uuid: TEST_HOST_UUID,
    name: 'Test Host',
    domain_names: 'test.example.com',
    forward_scheme: 'http',
    forward_host: 'localhost',
    forward_port: 8080,
    ssl_forced: true,
    http2_support: true,
    hsts_enabled: true,
    hsts_subdomains: false,
    block_exploits: true,
    block_exploits_monitor: false,
    websocket_support: false,
    application: 'none' as const,
    locations: [],
    enabled: true,
    created_at: '2024-01-01T00:00:00Z',
    updated_at: '2024-01-01T00:00:00Z',
  },
]

describe('UsersPage', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.mocked(proxyHostsApi.getProxyHosts).mockResolvedValue(mockProxyHosts)
    vi.mocked(toast.success).mockClear()
    vi.mocked(toast.error).mockClear()
  })

  it('renders loading state initially', () => {
    vi.mocked(usersApi.listUsers).mockReturnValue(new Promise(() => {}))

    renderWithQueryClient(<UsersPage />)

    expect(document.querySelector('.animate-spin')).toBeTruthy()
  })

  it('renders user list', async () => {
    vi.mocked(usersApi.listUsers).mockResolvedValue(mockUsers)

    renderWithQueryClient(<UsersPage />)

    await waitFor(() => {
      expect(screen.getByText('User Management')).toBeTruthy()
    })

    expect(screen.getAllByText('Admin User').length).toBeGreaterThan(0)
    expect(screen.getAllByText('admin@example.com').length).toBeGreaterThan(0)
    expect(screen.getByText('Regular User')).toBeTruthy()
    expect(screen.getByText('user@example.com')).toBeTruthy()
  })

  it('shows pending invite status', async () => {
    vi.mocked(usersApi.listUsers).mockResolvedValue(mockUsers)

    renderWithQueryClient(<UsersPage />)

    await waitFor(() => {
      expect(screen.getByText('Pending Invite')).toBeTruthy()
    })
  })

  it('shows active status for accepted users', async () => {
    vi.mocked(usersApi.listUsers).mockResolvedValue(mockUsers)

    renderWithQueryClient(<UsersPage />)

    await waitFor(() => {
      expect(screen.getAllByText('Active').length).toBeGreaterThan(0)
    })
  })

  it('opens invite modal when clicking invite button', async () => {
    vi.mocked(usersApi.listUsers).mockResolvedValue(mockUsers)

    renderWithQueryClient(<UsersPage />)

    await waitFor(() => {
      expect(screen.getByText('Invite User')).toBeTruthy()
    })

    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: /Invite User/i }))

    await waitFor(() => {
      expect(screen.getByPlaceholderText('user@example.com')).toBeTruthy()
    })
  })

  it('shows permission mode in user list', async () => {
    vi.mocked(usersApi.listUsers).mockResolvedValue(mockUsers)

    renderWithQueryClient(<UsersPage />)

    await waitFor(() => {
      expect(screen.getAllByText('Blacklist').length).toBeGreaterThan(0)
    })

    expect(screen.getByText('Whitelist')).toBeTruthy()
  })

  it('toggles user enabled status', async () => {
    vi.mocked(usersApi.listUsers).mockResolvedValue(mockUsers)
    vi.mocked(usersApi.updateUser).mockResolvedValue({ message: 'Updated' })

    renderWithQueryClient(<UsersPage />)

    await waitFor(() => {
      expect(screen.getByText('Regular User')).toBeTruthy()
    })

    // Find the switch for the non-admin user and toggle it
    const switches = screen.getAllByRole('checkbox')
    // The second switch should be for the regular user (admin switch is disabled)
    const userSwitch = switches.find(
      (sw) => !(sw as HTMLInputElement).disabled && (sw as HTMLInputElement).checked
    )

    expect(userSwitch).toBeDefined()
    const user = userEvent.setup()
    await user.click(userSwitch!)

    await waitFor(() => {
      expect(usersApi.updateUser).toHaveBeenCalledWith(2, { enabled: false })
    })
  })

  it('invites a new user', async () => {
    vi.mocked(usersApi.listUsers).mockResolvedValue(mockUsers)
    vi.mocked(usersApi.inviteUser).mockResolvedValue({
      id: 4,
      uuid: 'new-user',
      email: 'new@example.com',
      role: 'user',
      invite_token_masked: '********',
      invite_url: '[REDACTED]',
      email_sent: false,
      expires_at: '2024-01-03T00:00:00Z',
    })

    renderWithQueryClient(<UsersPage />)

    await waitFor(() => {
      expect(screen.getByText('Invite User')).toBeTruthy()
    })

    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: /Invite User/i }))

    // Wait for modal to open - look for the modal's email input placeholder
    await waitFor(() => {
      expect(screen.getByPlaceholderText('user@example.com')).toBeTruthy()
    })

      fireEvent.change(screen.getByPlaceholderText('user@example.com'), { target: { value: 'new@example.com' } })
    await user.click(screen.getByRole('button', { name: /^Send Invite$/i }))

    await waitFor(() => {
      expect(usersApi.inviteUser).toHaveBeenCalledWith({
        email: 'new@example.com',
        role: 'user',
        permission_mode: 'allow_all',
        permitted_host_uuids: [],
      })
    })
  })

  it('sends the selected host uuid when inviting a user', async () => {
    vi.mocked(usersApi.listUsers).mockResolvedValue(mockUsers)
    vi.mocked(usersApi.inviteUser).mockResolvedValue({
      id: 5,
      uuid: 'invited-user',
      email: 'new@example.com',
      role: 'user',
      invite_token_masked: '********',
      invite_url: '[REDACTED]',
      email_sent: true,
      expires_at: '2024-01-03T00:00:00Z',
    })

    renderWithQueryClient(<UsersPage />)

    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: /Invite User/i }))
    fireEvent.change(await screen.findByPlaceholderText('user@example.com'), { target: { value: 'new@example.com' } })
    await user.click(screen.getByLabelText(/Test Host/))
    await user.click(screen.getByRole('button', { name: /^Send Invite$/i }))

    await waitFor(() => {
      expect(usersApi.inviteUser).toHaveBeenCalledWith({
        email: 'new@example.com',
        role: 'user',
        permission_mode: 'allow_all',
        permitted_host_uuids: [TEST_HOST_UUID],
      })
    })
  })

  it('deletes a user after confirmation', async () => {
    vi.mocked(usersApi.listUsers).mockResolvedValue(mockUsers)
    vi.mocked(usersApi.deleteUser).mockResolvedValue({ message: 'Deleted' })

    // Mock window.confirm
    const confirmSpy = vi.spyOn(window, 'confirm').mockImplementation(() => true)

    renderWithQueryClient(<UsersPage />)

    await waitFor(() => {
      expect(screen.getByText('Regular User')).toBeTruthy()
    })

    // Find delete buttons (trash icons) - admin user's delete button is disabled
    const deleteButtons = screen.getAllByTitle('Delete User')
    // Find the first non-disabled delete button
    const enabledDeleteButton = deleteButtons.find((btn) => !(btn as HTMLButtonElement).disabled)

    expect(enabledDeleteButton).toBeTruthy()

    const user = userEvent.setup()
    await user.click(enabledDeleteButton!)

    await waitFor(() => {
      expect(confirmSpy).toHaveBeenCalledWith('Are you sure you want to delete this user?')
    })

    await waitFor(() => {
      expect(usersApi.deleteUser).toHaveBeenCalled()
    })

    confirmSpy.mockRestore()
  })

  it('updates user permissions from the modal', async () => {
    vi.mocked(usersApi.listUsers).mockResolvedValue(mockUsers)
    vi.mocked(usersApi.updateUserPermissions).mockResolvedValue({ message: 'ok' })

    renderWithQueryClient(<UsersPage />)

    expect(await screen.findByText('Regular User')).toBeInTheDocument()

    const editButtons = screen.getAllByTitle('Edit Permissions')
    const firstEditable = editButtons.find((btn) => !(btn as HTMLButtonElement).disabled)
    expect(firstEditable).toBeTruthy()

    const user = userEvent.setup()
    await user.click(firstEditable!)

    const modal = await screen.findByText(/Edit Permissions/i)
    const modalContainer = modal.closest('.bg-dark-card') as HTMLElement

    // Switch to whitelist (deny_all) and toggle first host
    const modeSelect = within(modalContainer).getByDisplayValue('Allow All (Blacklist)')
    await user.selectOptions(modeSelect, 'deny_all')
    const checkbox = within(modalContainer).getByLabelText(/Test Host/) as HTMLInputElement
    expect(checkbox.checked).toBe(false)
    await user.click(checkbox)

    await user.click(screen.getByRole('button', { name: 'Save Permissions' }))

    await waitFor(() => {
      expect(usersApi.updateUserPermissions).toHaveBeenCalledWith(2, {
        permission_mode: 'deny_all',
        permitted_host_uuids: [TEST_HOST_UUID],
      })
      expect(toast.success).toHaveBeenCalledWith('Permissions updated')
    })
  })

  it('deselects a host when its permission checkbox is clicked a second time', async () => {
    vi.mocked(usersApi.listUsers).mockResolvedValue(mockUsers)
    vi.mocked(usersApi.updateUserPermissions).mockResolvedValue({ message: 'ok' })

    renderWithQueryClient(<UsersPage />)

    expect(await screen.findByText('Regular User')).toBeInTheDocument()
    const editButtons = screen.getAllByTitle('Edit Permissions')
    const firstEditable = editButtons.find((btn) => !(btn as HTMLButtonElement).disabled)
    expect(firstEditable).toBeTruthy()

    const user = userEvent.setup()
    await user.click(firstEditable!)

    await screen.findByText(/Edit Permissions/i)

    await user.selectOptions(screen.getByDisplayValue('Allow All (Blacklist)'), 'deny_all')
    const checkbox = screen.getByLabelText(/Test Host/) as HTMLInputElement
    await user.click(checkbox)
    await user.click(checkbox)
    expect(checkbox.checked).toBe(false)

    await user.click(screen.getByRole('button', { name: 'Save Permissions' }))

    await waitFor(() => {
      expect(usersApi.updateUserPermissions).toHaveBeenCalledWith(2, {
        permission_mode: 'deny_all',
        permitted_host_uuids: [],
      })
    })
  })

  it('shows existing host selections as checked in the edit permissions dialog', async () => {
    const usersWithAccess = mockUsers.map((u) =>
      u.id === 2 ? { ...u, permission_mode: 'deny_all' as const, permitted_host_uuids: [TEST_HOST_UUID] } : u
    )
    vi.mocked(usersApi.listUsers).mockResolvedValue(usersWithAccess)

    renderWithQueryClient(<UsersPage />)

    expect(await screen.findByText('Regular User')).toBeInTheDocument()
    const firstEditable = screen.getAllByTitle('Edit Permissions').find((btn) => !(btn as HTMLButtonElement).disabled)
    expect(firstEditable).toBeTruthy()

    const user = userEvent.setup()
    await user.click(firstEditable!)
    await screen.findByText(/Edit Permissions/i)

    expect((screen.getByLabelText(/Test Host/) as HTMLInputElement).checked).toBe(true)
  })

  it('surfaces the server error message when saving permissions is refused', async () => {
    vi.mocked(usersApi.listUsers).mockResolvedValue(mockUsers)
    vi.mocked(usersApi.updateUserPermissions).mockRejectedValue({
      response: { status: 400, data: { error: 'permitted_hosts is no longer accepted; use permitted_host_uuids' } },
    })

    renderWithQueryClient(<UsersPage />)

    expect(await screen.findByText('Regular User')).toBeInTheDocument()
    const firstEditable = screen.getAllByTitle('Edit Permissions').find((btn) => !(btn as HTMLButtonElement).disabled)

    const user = userEvent.setup()
    await user.click(firstEditable!)
    await screen.findByText(/Edit Permissions/i)
    await user.click(screen.getByRole('button', { name: 'Save Permissions' }))

    await waitFor(() => {
      expect(toast.error).toHaveBeenCalledWith('permitted_hosts is no longer accepted; use permitted_host_uuids')
    })
  })

  it('shows the email-sent toast when the invite email is delivered', async () => {
    vi.mocked(usersApi.listUsers).mockResolvedValue(mockUsers)
    vi.mocked(usersApi.inviteUser).mockResolvedValue({
      id: 4,
      uuid: 'new-user',
      email: 'new@example.com',
      role: 'user',
      invite_token_masked: '********',
      invite_url: '[REDACTED]',
      email_sent: true,
      expires_at: '2024-01-03T00:00:00Z',
    })

    renderWithQueryClient(<UsersPage />)

    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: /Invite User/i }))
    fireEvent.change(await screen.findByPlaceholderText('user@example.com'), { target: { value: 'new@example.com' } })
    await user.click(screen.getByRole('button', { name: /^Send Invite$/i }))

    await waitFor(() => {
      expect(toast.success).toHaveBeenCalledWith('Invitation email sent')
    })
  })

  it.each([
    [true, 'Invitation resent successfully'],
    [false, 'New invite created. Email could not be sent.'],
  ])('shows the resend toast when email_sent is %s', async (emailSent, message) => {
    vi.mocked(usersApi.listUsers).mockResolvedValue(mockUsers)
    vi.mocked(usersApi.resendInvite).mockResolvedValue({
      id: 4,
      uuid: 'pending-user',
      email: 'pending@example.com',
      role: 'user',
      invite_token_masked: '********',
      invite_url: '[REDACTED]',
      email_sent: emailSent,
      expires_at: '2024-01-03T00:00:00Z',
    })

    renderWithQueryClient(<UsersPage />)

    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: /resend invite/i }))

    await waitFor(() => {
      expect(toast.success).toHaveBeenCalledWith(message)
    })
  })

  it('hides invite link when backend returns a redacted URL', async () => {
    vi.mocked(usersApi.listUsers).mockResolvedValue(mockUsers)
    vi.mocked(usersApi.inviteUser).mockResolvedValue({
      id: 5,
      uuid: 'invitee',
      email: 'manual@example.com',
      role: 'user',
      invite_token_masked: '********',
      invite_url: '[REDACTED]',
      email_sent: false,
      expires_at: '2025-01-01T00:00:00Z',
    })

    renderWithQueryClient(<UsersPage />)

    const user = userEvent.setup()
    expect(await screen.findByText('Invite User')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: /Invite User/i }))
      fireEvent.change(screen.getByPlaceholderText('user@example.com'), { target: { value: 'manual@example.com' } })
    await user.click(screen.getByRole('button', { name: /^Send Invite$/i }))

    await waitFor(() => {
      expect(screen.queryByRole('button', { name: /copy invite link/i })).not.toBeInTheDocument()
      expect(screen.queryByDisplayValue('[REDACTED]')).not.toBeInTheDocument()
    })
  })

  it('renders passthrough role badge', async () => {
    vi.mocked(usersApi.listUsers).mockResolvedValue(mockUsers)

    renderWithQueryClient(<UsersPage />)

    await waitFor(() => {
      expect(screen.getByText('Passthrough')).toBeTruthy()
    })
  })

  it('renders My Profile card for current user', async () => {
    vi.mocked(usersApi.listUsers).mockResolvedValue(mockUsers)

    renderWithQueryClient(<UsersPage />)

    await waitFor(() => {
      expect(screen.getByText('My Profile')).toBeTruthy()
    })
  })

  it('shows passthrough option in invite role select', async () => {
    vi.mocked(usersApi.listUsers).mockResolvedValue(mockUsers)

    renderWithQueryClient(<UsersPage />)

    const user = userEvent.setup()
    expect(await screen.findByText('Invite User')).toBeTruthy()
    await user.click(screen.getByRole('button', { name: /Invite User/i }))

    await waitFor(() => {
      const roleSelect = screen.getByLabelText('Role') as HTMLSelectElement
      const options = Array.from(roleSelect.options).map(o => o.value)
      expect(options).toContain('passthrough')
    })
  })

  it('opens detail modal when edit button is clicked', async () => {
    vi.mocked(usersApi.listUsers).mockResolvedValue(mockUsers)

    renderWithQueryClient(<UsersPage />)

    expect(await screen.findByText('Regular User')).toBeTruthy()

    const user = userEvent.setup()
    const editButtons = screen.getAllByTitle('Edit User')
    await user.click(editButtons[1])

    await waitFor(() => {
      expect(screen.getByRole('dialog', { name: /Edit User/i })).toBeTruthy()
    })
  })

  describe('URL Preview in InviteModal', () => {
    afterEach(() => {
      vi.useRealTimers()
    })

    it('shows URL preview when valid email is entered', async () => {
      vi.mocked(usersApi.listUsers).mockResolvedValue(mockUsers)
      vi.mocked(client.post).mockResolvedValue({
        data: {
          preview_url: 'https://charon.example.com/accept-invite?token=SAMPLE_TOKEN_PREVIEW',
          base_url: 'https://charon.example.com',
          is_configured: true,
          warning: false,
          warning_message: '',
        },
      })

      renderWithQueryClient(<UsersPage />)

      const user = userEvent.setup()
      expect(await screen.findByText('Invite User')).toBeInTheDocument()
      await user.click(screen.getByRole('button', { name: /Invite User/i }))
      expect(await screen.findByPlaceholderText('user@example.com')).toBeInTheDocument()

      vi.useFakeTimers()

      try {
        const emailInput = screen.getByPlaceholderText('user@example.com')
        fireEvent.change(emailInput, { target: { value: 'test@example.com' } })

        await act(async () => {
          await vi.advanceTimersByTimeAsync(550)
        })

        expect(client.post).toHaveBeenCalledWith('/users/preview-invite-url', { email: 'test@example.com' })
        expect(screen.getByText('https://charon.example.com/accept-invite?token=...')).toBeInTheDocument()
      } finally {
        vi.useRealTimers()
      }
    })

    it('debounces URL preview for 500ms', async () => {
      vi.mocked(usersApi.listUsers).mockResolvedValue(mockUsers)
      vi.mocked(client.post).mockResolvedValue({
        data: {
          preview_url: 'https://example.com/accept-invite?token=SAMPLE_TOKEN_PREVIEW',
          base_url: 'https://example.com',
          is_configured: true,
          warning: false,
          warning_message: '',
        },
      })

      renderWithQueryClient(<UsersPage />)
      const user = userEvent.setup()

      expect(await screen.findByText('Invite User')).toBeInTheDocument()
      await user.click(screen.getByRole('button', { name: /Invite User/i }))
      expect(await screen.findByPlaceholderText('user@example.com')).toBeInTheDocument()

      vi.useFakeTimers()

      try {
        const emailInput = screen.getByPlaceholderText('user@example.com')
        fireEvent.change(emailInput, { target: { value: 'test@example.com' } })

        // Verify not called immediately
        expect(client.post).not.toHaveBeenCalled()

        await act(async () => {
          await vi.advanceTimersByTimeAsync(550)
        })

        expect(client.post).toHaveBeenCalledTimes(1)
        expect(client.post).toHaveBeenCalledWith('/users/preview-invite-url', { email: 'test@example.com' })
      } finally {
        vi.useRealTimers()
      }
    })

    it('replaces sample token with ellipsis in preview', async () => {
      vi.mocked(usersApi.listUsers).mockResolvedValue(mockUsers)
      vi.mocked(client.post).mockResolvedValue({
        data: {
          preview_url: 'https://example.com/accept-invite?token=SAMPLE_TOKEN_PREVIEW',
          base_url: 'https://example.com',
          is_configured: true,
          warning: false,
          warning_message: '',
        },
      })

      renderWithQueryClient(<UsersPage />)

      const user = userEvent.setup()
      expect(await screen.findByText('Invite User')).toBeInTheDocument()
      await user.click(screen.getByRole('button', { name: /Invite User/i }))
      expect(await screen.findByPlaceholderText('user@example.com')).toBeInTheDocument()

      vi.useFakeTimers()

      try {
        const emailInput = screen.getByPlaceholderText('user@example.com')
        fireEvent.change(emailInput, { target: { value: 'test@example.com' } })

        await act(async () => {
          await vi.advanceTimersByTimeAsync(550)
        })

        expect(client.post).toHaveBeenCalledWith('/users/preview-invite-url', { email: 'test@example.com' })

        const preview = screen.getByText('https://example.com/accept-invite?token=...')
        expect(preview.textContent).toContain('...')
        expect(preview.textContent).not.toContain('SAMPLE_TOKEN_PREVIEW')
      }
      finally {
        vi.useRealTimers()
      }
    })

    it('shows warning when not configured', async () => {
      vi.mocked(usersApi.listUsers).mockResolvedValue(mockUsers)
      vi.mocked(client.post).mockResolvedValue({
        data: {
          preview_url: 'http://localhost:8080/accept-invite?token=SAMPLE_TOKEN_PREVIEW',
          base_url: 'http://localhost:8080',
          is_configured: false,
          warning: true,
          warning_message: 'Application URL not configured',
        },
      })

      renderWithQueryClient(<UsersPage />)

      const user = userEvent.setup()
      expect(await screen.findByText('Invite User')).toBeInTheDocument()
      await user.click(screen.getByRole('button', { name: /Invite User/i }))
      expect(await screen.findByPlaceholderText('user@example.com')).toBeInTheDocument()

      vi.useFakeTimers()

      try {
        const emailInput = screen.getByPlaceholderText('user@example.com')
        fireEvent.change(emailInput, { target: { value: 'test@example.com' } })

        await act(async () => {
          await vi.advanceTimersByTimeAsync(550)
        })

        expect(client.post).toHaveBeenCalledWith('/users/preview-invite-url', { email: 'test@example.com' })

        // Look for link to system settings
        const link = screen.getByRole('link')
        expect(link.getAttribute('href')).toContain('/settings/system')
      } finally {
        vi.useRealTimers()
      }
    })

    it('does not show preview when email is invalid', async () => {
      vi.mocked(usersApi.listUsers).mockResolvedValue(mockUsers)

      renderWithQueryClient(<UsersPage />)

      const user = userEvent.setup()
      expect(await screen.findByText('Invite User')).toBeInTheDocument()
      await user.click(screen.getByRole('button', { name: /Invite User/i }))

      const emailInput = screen.getByPlaceholderText('user@example.com')
      await user.type(emailInput, 'invalid')

      await act(async () => {
        await new Promise(resolve => setTimeout(resolve, 600))
      })

      // Preview should not be fetched or displayed
      expect(client.post).not.toHaveBeenCalled()
    })

    it('handles preview API error gracefully', async () => {
      vi.mocked(usersApi.listUsers).mockResolvedValue(mockUsers)
      vi.mocked(client.post).mockRejectedValue(new Error('API error'))

      renderWithQueryClient(<UsersPage />)

      const user = userEvent.setup()
      expect(await screen.findByText('Invite User')).toBeInTheDocument()
      await user.click(screen.getByRole('button', { name: /Invite User/i }))
      expect(await screen.findByPlaceholderText('user@example.com')).toBeInTheDocument()

      vi.useFakeTimers()

      try {
        const emailInput = screen.getByPlaceholderText('user@example.com')
        fireEvent.change(emailInput, { target: { value: 'test@example.com' } })

        await act(async () => {
          await vi.advanceTimersByTimeAsync(550)
        })

        expect(client.post).toHaveBeenCalledWith('/users/preview-invite-url', { email: 'test@example.com' })

        // Verify preview is not displayed after error
        const previewQuery = screen.queryByText(/accept-invite/)
        expect(previewQuery).toBeNull()
      }
      finally {
        vi.useRealTimers()
      }
    })
  })

  describe('InviteModal role reset on close', () => {
    it('resets role to user when modal is closed', async () => {
      vi.mocked(usersApi.listUsers).mockResolvedValue(mockUsers)

      renderWithQueryClient(<UsersPage />)

      const user = userEvent.setup()
      expect(await screen.findByText('Invite User')).toBeInTheDocument()

      // Open invite modal
      await user.click(screen.getByRole('button', { name: /Invite User/i }))
      expect(await screen.findByLabelText(/Role/i)).toBeInTheDocument()

      // Change role to passthrough
      await user.selectOptions(screen.getByLabelText(/Role/i), 'passthrough')
      expect((screen.getByLabelText(/Role/i) as HTMLSelectElement).value).toBe('passthrough')

      // Close via Cancel button (calls handleClose which resets role)
      await user.click(screen.getByRole('button', { name: /^Cancel$/i }))

      // Reopen modal — role should be reset to 'user'
      await user.click(screen.getByRole('button', { name: /Invite User/i }))
      expect(await screen.findByLabelText(/Role/i)).toBeInTheDocument()
      expect((screen.getByLabelText(/Role/i) as HTMLSelectElement).value).toBe('user')
    })
  })

  describe('InviteModal permission mode by role', () => {
    it('resets the permission mode to the role default when the role changes', async () => {
      vi.mocked(usersApi.listUsers).mockResolvedValue(mockUsers)

      renderWithQueryClient(<UsersPage />)

      const user = userEvent.setup()
      await user.click(await screen.findByRole('button', { name: /Invite User/i }))
      const permissionSelect = () => document.getElementById('invite-permission-mode') as HTMLSelectElement

      expect(permissionSelect().value).toBe('allow_all')

      await user.selectOptions(screen.getByLabelText(/Role/i), 'passthrough')
      expect(permissionSelect().value).toBe('deny_all')

      await user.selectOptions(screen.getByLabelText(/Role/i), 'user')
      expect(permissionSelect().value).toBe('allow_all')
    })

    it('overrides a permission mode chosen before the role changed', async () => {
      vi.mocked(usersApi.listUsers).mockResolvedValue(mockUsers)

      renderWithQueryClient(<UsersPage />)

      const user = userEvent.setup()
      await user.click(await screen.findByRole('button', { name: /Invite User/i }))
      const permissionSelect = document.getElementById('invite-permission-mode') as HTMLSelectElement

      await user.selectOptions(permissionSelect, 'deny_all')
      await user.selectOptions(screen.getByLabelText(/Role/i), 'passthrough')
      expect(permissionSelect.value).toBe('deny_all')

      await user.selectOptions(screen.getByLabelText(/Role/i), 'user')
      expect(permissionSelect.value).toBe('allow_all')
    })

    it('clears selected hosts when the role changes', async () => {
      vi.mocked(usersApi.listUsers).mockResolvedValue(mockUsers)

      renderWithQueryClient(<UsersPage />)

      const user = userEvent.setup()
      await user.click(await screen.findByRole('button', { name: /Invite User/i }))
      await user.click(screen.getByLabelText(/Test Host/))
      expect((screen.getByLabelText(/Test Host/) as HTMLInputElement).checked).toBe(true)

      await user.selectOptions(screen.getByLabelText(/Role/i), 'passthrough')
      expect((screen.getByLabelText(/Test Host/) as HTMLInputElement).checked).toBe(false)
    })

    it('submits a passthrough invite with nothing granted by default', async () => {
      vi.mocked(usersApi.listUsers).mockResolvedValue(mockUsers)
      vi.mocked(usersApi.inviteUser).mockResolvedValue({
        id: 6,
        uuid: 'invited-passthrough',
        email: 'pt@example.com',
        role: 'passthrough',
        invite_token_masked: '********',
        invite_url: '[REDACTED]',
        email_sent: true,
        expires_at: '2024-01-03T00:00:00Z',
      })

      renderWithQueryClient(<UsersPage />)

      const user = userEvent.setup()
      await user.click(await screen.findByRole('button', { name: /Invite User/i }))
      fireEvent.change(await screen.findByPlaceholderText('user@example.com'), { target: { value: 'pt@example.com' } })
      await user.selectOptions(screen.getByLabelText(/Role/i), 'passthrough')
      await user.click(screen.getByRole('button', { name: /^Send Invite$/i }))

      await waitFor(() => {
        expect(usersApi.inviteUser).toHaveBeenCalledWith({
          email: 'pt@example.com',
          role: 'passthrough',
          permission_mode: 'deny_all',
          permitted_host_uuids: [],
        })
      })
    })
  })

  describe('grant explanation', () => {
    it('explains what a grant means and labels each host with its enforcement', async () => {
      vi.mocked(usersApi.listUsers).mockResolvedValue(mockUsers)
      vi.mocked(proxyHostsApi.getProxyHosts).mockResolvedValue([
        { ...mockProxyHosts[0], uuid: 'enforced-host', name: 'Enforced Host', forward_auth_enabled: true },
        { ...mockProxyHosts[0], uuid: 'listed-host', name: 'Listed Host', forward_auth_enabled: false },
      ])

      renderWithQueryClient(<UsersPage />)

      const user = userEvent.setup()
      await user.click(await screen.findByRole('button', { name: /Invite User/i }))

      expect(await screen.findByText(/With Require Charon sign-in on, this list decides who can open the app/)).toBeInTheDocument()
      expect(screen.getByText('Sign-in required')).toBeInTheDocument()
      expect(screen.getByText('Listed only')).toBeInTheDocument()
    })
  })

  describe('UserDetailModal', () => {
    it('shows profile update error via toast', async () => {
      vi.mocked(usersApi.listUsers).mockResolvedValue(mockUsers)
      vi.mocked(usersApi.updateUser).mockRejectedValue({
        response: { data: { error: 'Email already in use' } },
      })

      renderWithQueryClient(<UsersPage />)

      const user = userEvent.setup()
      expect(await screen.findByText('Regular User')).toBeInTheDocument()

      // Click Edit User for Regular User (second "Edit User" button in the table)
      const editButtons = screen.getAllByTitle('Edit User')
      await user.click(editButtons[1]) // index 1 = Regular User row

      expect(await screen.findByRole('dialog')).toBeInTheDocument()

      // Click Save
      await user.click(screen.getByRole('button', { name: /^Save$/i }))

      await waitFor(() => {
        expect(toast.error).toHaveBeenCalled()
      })
    })

    it('toggles the password change section', async () => {
      vi.mocked(usersApi.listUsers).mockResolvedValue(mockUsers)
      vi.mocked(usersApi.getProfile).mockResolvedValue(profileWithKey)

      renderWithQueryClient(<UsersPage />)

      const user = userEvent.setup()
      expect(await screen.findByText('My Profile')).toBeInTheDocument()

      // Click Edit User in My Profile card (opens with isSelf=true) — card button is first
      await user.click(screen.getAllByRole('button', { name: /Edit User/i })[0])

      expect(await screen.findByRole('dialog')).toBeInTheDocument()

      // Password fields should not be visible until toggled
      expect(screen.queryByLabelText(/Current Password/i)).toBeNull()

      // Click the Change Password toggle
      await user.click(screen.getAllByRole('button', { name: /Change Password/i })[0])

      // Password fields should now be visible
      await waitFor(() => {
        expect(screen.getByLabelText(/Current Password/i)).toBeInTheDocument()
      })
    })

    it('submits password change successfully', async () => {
      vi.mocked(usersApi.listUsers).mockResolvedValue(mockUsers)
      vi.mocked(usersApi.getProfile).mockResolvedValue(profileWithKey)

      renderWithQueryClient(<UsersPage />)

      const user = userEvent.setup()
      expect(await screen.findByText('My Profile')).toBeInTheDocument()

      await user.click(screen.getAllByRole('button', { name: /Edit User/i })[0])
      expect(await screen.findByRole('dialog')).toBeInTheDocument()

      // Expand password section
      await user.click(screen.getAllByRole('button', { name: /Change Password/i })[0])
      expect(await screen.findByLabelText(/Current Password/i)).toBeInTheDocument()

      // Fill matching passwords
      await user.type(screen.getByLabelText(/Current Password/i), 'oldpass123')
      await user.type(screen.getByLabelText(/^New Password/i), 'newpass456')
      await user.type(screen.getByLabelText(/Confirm Password/i), 'newpass456')

      // Submit button (second "Change Password" button — the submit one)
      const changePasswordButtons = screen.getAllByRole('button', { name: /Change Password/i })
      const submitButton = changePasswordButtons[changePasswordButtons.length - 1]
      await user.click(submitButton)

      await waitFor(() => {
        expect(toast.success).toHaveBeenCalled()
      })
    })

    it('shows error toast on password change failure', async () => {
      vi.mocked(usersApi.listUsers).mockResolvedValue(mockUsers)
      vi.mocked(usersApi.getProfile).mockResolvedValue(profileWithKey)
      vi.mocked(useAuth).mockReturnValue({
        user: { user_id: 1, role: 'admin', name: 'Admin User', email: 'admin@example.com' },
        changePassword: vi.fn().mockRejectedValue(new Error('Invalid current password')),
        refetchUser: vi.fn(),
        isAuthenticated: true,
        isLoading: false,
        login: vi.fn(),
        logout: vi.fn(),
      })

      renderWithQueryClient(<UsersPage />)

      const user = userEvent.setup()
      expect(await screen.findByText('My Profile')).toBeInTheDocument()

      await user.click(screen.getAllByRole('button', { name: /Edit User/i })[0])
      expect(await screen.findByRole('dialog')).toBeInTheDocument()

      await user.click(screen.getAllByRole('button', { name: /Change Password/i })[0])
      expect(await screen.findByLabelText(/Current Password/i)).toBeInTheDocument()

      await user.type(screen.getByLabelText(/Current Password/i), 'wrongpass')
      await user.type(screen.getByLabelText(/^New Password/i), 'newpass456')
      await user.type(screen.getByLabelText(/Confirm Password/i), 'newpass456')

      const changePasswordButtons = screen.getAllByRole('button', { name: /Change Password/i })
      const submitButton = changePasswordButtons[changePasswordButtons.length - 1]
      await user.click(submitButton)

      await waitFor(() => {
        expect(toast.error).toHaveBeenCalledWith('Invalid current password')
      })
    })

    it('regenerates API key after confirmation and reveals the new key once', async () => {
      const newKey = 'charon_abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQ'
      vi.mocked(usersApi.listUsers).mockResolvedValue(mockUsers)
      vi.mocked(usersApi.getProfile).mockResolvedValue(profileWithKey)
      vi.mocked(usersApi.regenerateApiKey).mockResolvedValue({
        api_key: newKey,
        api_key_prefix: 'charon_abcde',
        api_key_created_at: '2026-02-01T00:00:00Z',
      })

      renderWithQueryClient(<UsersPage />)

      const user = userEvent.setup()
      expect(await screen.findByText('My Profile')).toBeInTheDocument()

      await user.click(screen.getAllByRole('button', { name: /Edit User/i })[0])
      expect(await screen.findByRole('dialog', { name: /My Profile/i })).toBeInTheDocument()

      await user.click(await screen.findByRole('button', { name: /Regenerate API Key/i }))
      const confirm = await screen.findByRole('alertdialog')
      expect(usersApi.regenerateApiKey).not.toHaveBeenCalled()

      await user.click(within(confirm).getByRole('button', { name: /^Regenerate$/ }))

      const reveal = await screen.findByRole('dialog', { name: /api key/i })
      expect(within(reveal).getByText(newKey)).toBeInTheDocument()
      expect(usersApi.regenerateApiKey).toHaveBeenCalledTimes(1)
    })

    it('updates self profile and shows profile updated toast', async () => {
      vi.mocked(usersApi.listUsers).mockResolvedValue(mockUsers)
      vi.mocked(usersApi.updateProfile).mockResolvedValue({ message: 'ok' } as never)
      vi.mocked(usersApi.getProfile).mockResolvedValue(profileWithKey)

      renderWithQueryClient(<UsersPage />)

      const user = userEvent.setup()
      expect(await screen.findByText('My Profile')).toBeInTheDocument()

      await user.click(screen.getAllByRole('button', { name: /Edit User/i })[0])
      expect(await screen.findByRole('dialog')).toBeInTheDocument()

      const dialog = screen.getByRole('dialog')
      await user.click(within(dialog).getByRole('button', { name: /^Save$/i }))

      await waitFor(() => {
        expect(usersApi.updateProfile).toHaveBeenCalled()
        expect(toast.success).toHaveBeenCalledWith('Profile updated successfully')
      })
    })

    it('updates non-self user profile and shows success toast', async () => {
      vi.mocked(usersApi.listUsers).mockResolvedValue(mockUsers)
      vi.mocked(usersApi.updateUser).mockResolvedValue({ message: 'ok' } as never)

      renderWithQueryClient(<UsersPage />)

      const user = userEvent.setup()
      expect(await screen.findByText('Regular User')).toBeInTheDocument()

      const editButtons = screen.getAllByTitle('Edit User')
      await user.click(editButtons[1])
      expect(await screen.findByRole('dialog')).toBeInTheDocument()

      const dialog = screen.getByRole('dialog')
      await user.click(within(dialog).getByRole('button', { name: /^Save$/i }))

      await waitFor(() => {
        expect(usersApi.updateUser).toHaveBeenCalledWith(2, expect.objectContaining({
          email: 'user@example.com',
        }))
        expect(toast.success).toHaveBeenCalledWith('Profile updated successfully')
      })
    })

    it('displays the API key prefix when profile query resolves', async () => {
      vi.mocked(usersApi.listUsers).mockResolvedValue(mockUsers)
      vi.mocked(usersApi.getProfile).mockResolvedValue(profileWithKey)

      renderWithQueryClient(<UsersPage />)

      const user = userEvent.setup()
      expect(await screen.findByText('My Profile')).toBeInTheDocument()

      await user.click(screen.getAllByRole('button', { name: /Edit User/i })[0])
      expect(await screen.findByRole('dialog')).toBeInTheDocument()

      await waitFor(() => {
        expect(screen.getByText('charon_Ab3dE…')).toBeInTheDocument()
      })
    })

    it('hides the API key section when editing another user', async () => {
      vi.mocked(usersApi.listUsers).mockResolvedValue(mockUsers)
      vi.mocked(useAuth).mockReturnValue({
        user: { user_id: 1, role: 'admin', name: 'Admin User', email: 'admin@example.com' },
        changePassword: vi.fn(),
        refetchUser: vi.fn(),
        isAuthenticated: true,
        isLoading: false,
        login: vi.fn(),
        logout: vi.fn(),
      } as never)

      renderWithQueryClient(<UsersPage />)

      const user = userEvent.setup()
      expect(await screen.findByText('Regular User')).toBeInTheDocument()

      await user.click(screen.getAllByTitle('Edit User')[1])
      expect(await screen.findByRole('dialog')).toBeInTheDocument()

      expect(screen.queryByRole('button', { name: /API Key/i })).toBeNull()
      expect(usersApi.getProfile).not.toHaveBeenCalled()
    })

    it('shows password mismatch alert when new and confirm passwords differ', async () => {
      vi.mocked(usersApi.listUsers).mockResolvedValue(mockUsers)
      vi.mocked(usersApi.getProfile).mockResolvedValue(profileWithoutKey)

      renderWithQueryClient(<UsersPage />)

      const user = userEvent.setup()
      expect(await screen.findByText('My Profile')).toBeInTheDocument()

      await user.click(screen.getAllByRole('button', { name: /Edit User/i })[0])
      expect(await screen.findByRole('dialog')).toBeInTheDocument()

      await user.click(screen.getAllByRole('button', { name: /Change Password/i })[0])
      expect(await screen.findByLabelText(/Current Password/i)).toBeInTheDocument()

      await user.type(screen.getByLabelText(/Current Password/i), 'current123')
      await user.type(screen.getByLabelText(/^New Password/i), 'newpass1')
      await user.type(screen.getByLabelText(/Confirm Password/i), 'different2')

      await waitFor(() => {
        expect(screen.getByRole('alert')).toBeInTheDocument()
        expect(screen.getByText('Passwords do not match')).toBeInTheDocument()
      })
    })
  })
})
