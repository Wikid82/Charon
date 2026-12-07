import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import { renderWithQueryClient } from '../../test-utils/renderWithQueryClient'
import { toast } from '../../utils/toast'
import { ApiKeyRevealDialog } from '../ApiKeyRevealDialog'

vi.mock('../../utils/toast', () => ({
  toast: { success: vi.fn(), error: vi.fn() },
}))

const KEY = `charon_${'a'.repeat(43)}`

describe('ApiKeyRevealDialog', () => {
  const writeText = vi.fn<(text: string) => Promise<void>>()

  beforeEach(() => {
    vi.clearAllMocks()
    writeText.mockReset()
    writeText.mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText },
    })
  })

  it('renders nothing while no key is provided', () => {
    renderWithQueryClient(<ApiKeyRevealDialog apiKey={null} onClose={vi.fn()} />)

    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('shows the full key once with the one-time warning and a named dialog', () => {
    renderWithQueryClient(<ApiKeyRevealDialog apiKey={KEY} onClose={vi.fn()} />)

    const dialog = screen.getByRole('dialog', { name: /api key/i })
    expect(within(dialog).getByTestId('api-key-value')).toHaveTextContent(KEY)
    expect(screen.getByText('Copy this key now. It will not be shown again.')).toBeInTheDocument()
  })

  it('offers only a Done action, without a second close control', () => {
    renderWithQueryClient(<ApiKeyRevealDialog apiKey={KEY} onClose={vi.fn()} />)

    expect(screen.getByRole('button', { name: 'Done' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Close' })).toBeNull()
  })

  it('copies the key to the clipboard and confirms the copy', async () => {
    renderWithQueryClient(<ApiKeyRevealDialog apiKey={KEY} onClose={vi.fn()} />)

    fireEvent.click(screen.getByRole('button', { name: 'Copy' }))

    await waitFor(() => {
      expect(writeText).toHaveBeenCalledWith(KEY)
      expect(toast.success).toHaveBeenCalledWith('API key copied to clipboard')
    })
    expect(screen.getByRole('button', { name: 'Copied' })).toBeInTheDocument()
  })

  it('reports a failed copy without revealing a confirmation', async () => {
    writeText.mockRejectedValue(new Error('denied'))
    renderWithQueryClient(<ApiKeyRevealDialog apiKey={KEY} onClose={vi.fn()} />)

    fireEvent.click(screen.getByRole('button', { name: 'Copy' }))

    await waitFor(() => {
      expect(toast.error).toHaveBeenCalledWith('Failed to copy API key')
    })
    expect(toast.success).not.toHaveBeenCalled()
    expect(screen.getByRole('button', { name: 'Copy' })).toBeInTheDocument()
  })

  it('calls onClose when Done is pressed', async () => {
    const user = userEvent.setup()
    const onClose = vi.fn()
    renderWithQueryClient(<ApiKeyRevealDialog apiKey={KEY} onClose={onClose} />)

    await user.click(screen.getByRole('button', { name: 'Done' }))

    expect(onClose).toHaveBeenCalledTimes(1)
  })

  it('calls onClose when Escape dismisses the dialog', () => {
    const onClose = vi.fn()
    renderWithQueryClient(<ApiKeyRevealDialog apiKey={KEY} onClose={onClose} />)

    fireEvent.keyDown(screen.getByRole('dialog'), { key: 'Escape' })

    expect(onClose).toHaveBeenCalled()
  })
})
