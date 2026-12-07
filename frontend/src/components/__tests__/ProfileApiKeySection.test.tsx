import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import * as usersApi from '../../api/users'
import { renderWithQueryClient } from '../../test-utils/renderWithQueryClient'
import { toast } from '../../utils/toast'
import { ProfileApiKeySection } from '../ProfileApiKeySection'

vi.mock('../../api/users')
vi.mock('../../utils/toast', () => ({
  toast: { success: vi.fn(), error: vi.fn() },
}))

const KEY = `charon_${'b'.repeat(43)}`

const profileWithKey: usersApi.UserProfile = {
  id: 1,
  email: 'admin@example.com',
  name: 'Admin',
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
  api_key_last_used_at: null,
}

describe('ProfileApiKeySection', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('offers to generate a key when none exists', () => {
    renderWithQueryClient(<ProfileApiKeySection profile={profileWithoutKey} />)

    expect(screen.getByText('No API key has been generated.')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Generate API Key' })).toBeEnabled()
    expect(screen.queryByRole('button', { name: 'Revoke API Key' })).toBeNull()
  })

  it('shows the prefix, creation time and never-used marker for an existing key', () => {
    renderWithQueryClient(<ProfileApiKeySection profile={profileWithKey} />)

    expect(screen.getByText('charon_Ab3dE…')).toBeInTheDocument()
    expect(screen.getByText('Created')).toBeInTheDocument()
    expect(screen.getByText('Never')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Regenerate API Key' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Revoke API Key' })).toBeInTheDocument()
  })

  it('disables the actions until the profile has loaded', () => {
    renderWithQueryClient(<ProfileApiKeySection profile={undefined} />)

    expect(screen.getByRole('button', { name: 'Generate API Key' })).toBeDisabled()
    expect(screen.queryByText('No API key has been generated.')).toBeNull()
  })

  it('shows the last-used time once the key has been used', () => {
    renderWithQueryClient(
      <ProfileApiKeySection
        profile={{ ...profileWithKey, api_key_last_used_at: '2026-03-01T12:00:00Z' }}
      />
    )

    expect(screen.queryByText('Never')).toBeNull()
    expect(screen.getByText(new Date('2026-03-01T12:00:00Z').toLocaleString())).toBeInTheDocument()
  })

  it('generates a key after confirmation and reveals it once, then drops it on close', async () => {
    vi.mocked(usersApi.regenerateApiKey).mockResolvedValue({
      api_key: KEY,
      api_key_prefix: KEY.slice(0, 12),
      api_key_created_at: '2026-02-01T00:00:00Z',
    })
    const onDialogOpenChange = vi.fn()
    const user = userEvent.setup()
    renderWithQueryClient(
      <ProfileApiKeySection profile={profileWithoutKey} onDialogOpenChange={onDialogOpenChange} />
    )

    await user.click(screen.getByRole('button', { name: 'Generate API Key' }))
    const confirm = await screen.findByRole('alertdialog')
    expect(within(confirm).getByText('Generate API key?')).toBeInTheDocument()
    expect(usersApi.regenerateApiKey).not.toHaveBeenCalled()

    await user.click(within(confirm).getByRole('button', { name: 'Generate' }))

    const reveal = await screen.findByRole('dialog', { name: /api key/i })
    expect(within(reveal).getByTestId('api-key-value')).toHaveTextContent(KEY)
    expect(toast.success).toHaveBeenCalledWith('API key generated')
    expect(onDialogOpenChange).toHaveBeenLastCalledWith(true)

    await user.click(within(reveal).getByRole('button', { name: 'Done' }))

    await waitFor(() => {
      expect(screen.queryByText(KEY)).toBeNull()
    })
    expect(onDialogOpenChange).toHaveBeenLastCalledWith(false)
  })

  it('regenerates an existing key using the regenerate wording', async () => {
    vi.mocked(usersApi.regenerateApiKey).mockResolvedValue({
      api_key: KEY,
      api_key_prefix: KEY.slice(0, 12),
      api_key_created_at: '2026-02-01T00:00:00Z',
    })
    const user = userEvent.setup()
    renderWithQueryClient(<ProfileApiKeySection profile={profileWithKey} />)

    await user.click(screen.getByRole('button', { name: 'Regenerate API Key' }))
    const confirm = await screen.findByRole('alertdialog')
    expect(within(confirm).getByText('Regenerate API key?')).toBeInTheDocument()

    await user.click(within(confirm).getByRole('button', { name: 'Regenerate' }))

    await screen.findByRole('dialog', { name: /api key/i })
    expect(toast.success).toHaveBeenCalledWith('API key regenerated')
  })

  it('does not call the API when the confirmation is cancelled', async () => {
    const user = userEvent.setup()
    renderWithQueryClient(<ProfileApiKeySection profile={profileWithKey} />)

    await user.click(screen.getByRole('button', { name: 'Revoke API Key' }))
    const confirm = await screen.findByRole('alertdialog')
    await user.click(within(confirm).getByRole('button', { name: 'Cancel' }))

    await waitFor(() => {
      expect(screen.queryByRole('alertdialog')).toBeNull()
    })
    expect(usersApi.revokeApiKey).not.toHaveBeenCalled()
    expect(usersApi.regenerateApiKey).not.toHaveBeenCalled()
  })

  it('revokes the key after confirmation and shows the revoked toast', async () => {
    vi.mocked(usersApi.revokeApiKey).mockResolvedValue({ has_api_key: false })
    const user = userEvent.setup()
    renderWithQueryClient(<ProfileApiKeySection profile={profileWithKey} />)

    await user.click(screen.getByRole('button', { name: 'Revoke API Key' }))
    const confirm = await screen.findByRole('alertdialog')
    await user.click(within(confirm).getByRole('button', { name: 'Revoke' }))

    await waitFor(() => {
      expect(usersApi.revokeApiKey).toHaveBeenCalledTimes(1)
      expect(toast.success).toHaveBeenCalledWith('API key revoked')
    })
    expect(screen.queryByRole('dialog', { name: /api key/i })).toBeNull()
  })

  it('shows the server error when generating a key fails', async () => {
    vi.mocked(usersApi.regenerateApiKey).mockRejectedValue({
      response: { data: { error: 'Failed to update API key' } },
    })
    const user = userEvent.setup()
    renderWithQueryClient(<ProfileApiKeySection profile={profileWithoutKey} />)

    await user.click(screen.getByRole('button', { name: 'Generate API Key' }))
    await user.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Generate' }))

    await waitFor(() => {
      expect(toast.error).toHaveBeenCalledWith('Failed to update API key')
    })
    expect(screen.queryByRole('dialog', { name: /api key/i })).toBeNull()
  })

  it('falls back to a generic message when revocation fails without a server error', async () => {
    vi.mocked(usersApi.revokeApiKey).mockRejectedValue(new Error('network down'))
    const user = userEvent.setup()
    renderWithQueryClient(<ProfileApiKeySection profile={profileWithKey} />)

    await user.click(screen.getByRole('button', { name: 'Revoke API Key' }))
    await user.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Revoke' }))

    await waitFor(() => {
      expect(toast.error).toHaveBeenCalledWith('Failed to revoke API key')
    })
  })

  it('reports the open state of its dialogs to the parent', async () => {
    const onDialogOpenChange = vi.fn()
    renderWithQueryClient(
      <ProfileApiKeySection profile={profileWithKey} onDialogOpenChange={onDialogOpenChange} />
    )

    fireEvent.click(screen.getByRole('button', { name: 'Revoke API Key' }))
    await screen.findByRole('alertdialog')

    expect(onDialogOpenChange).toHaveBeenLastCalledWith(true)
  })
})
