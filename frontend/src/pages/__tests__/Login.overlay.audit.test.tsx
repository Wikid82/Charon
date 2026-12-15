import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router'
import { describe, it, expect, vi, beforeEach } from 'vitest'

import client from '../../api/client'
import * as setupApi from '../../api/setup'
import * as authHook from '../../hooks/useAuth'
import Login from '../Login'

// Mock modules
vi.mock('../../api/client')
vi.mock('../../hooks/useAuth')
vi.mock('../../api/setup')

const mockLogin = vi.fn()
vi.mocked(authHook.useAuth).mockReturnValue({
  user: null,
  login: mockLogin,
  logout: vi.fn(),
  loading: false,
} as unknown as ReturnType<typeof authHook.useAuth>)

const renderWithProviders = (ui: React.ReactElement) => {
  const queryClient = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
    },
  })

  return render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter>
        {ui}
      </MemoryRouter>
    </QueryClientProvider>
  )
}

interface HeldLoginRequest {
  resolve: (value: { data: object }) => void
  reject: (reason: unknown) => void
}

// Holds the mocked login request open until the test settles it, so the
// overlay assertions do not depend on a real timer.
const holdLoginRequest = (): HeldLoginRequest => {
  const held: HeldLoginRequest = {
    resolve: () => {},
    reject: () => {},
  }
  vi.mocked(client.post).mockImplementation(
    () => new Promise((resolve, reject) => {
      held.resolve = resolve
      held.reject = reject
    })
  )
  return held
}

describe('Login - Coin Overlay Security Audit', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    // Mock setup status to resolve immediately with no setup required
    vi.mocked(setupApi.getSetupStatus).mockResolvedValue({ setupRequired: false })
  })

  it('shows coin-themed overlay during login', async () => {
    const held = holdLoginRequest()

    renderWithProviders(<Login />)

    // Wait for setup check to complete and form to render
    const emailInput = await screen.findByPlaceholderText('admin@example.com')
    const passwordInput = screen.getByPlaceholderText('••••••••')
    const submitButton = screen.getByRole('button', { name: /sign in/i })

    await userEvent.type(emailInput, 'admin@example.com')
    await userEvent.type(passwordInput, 'password123')
    await userEvent.click(submitButton)

    // Coin-themed overlay should appear
    expect(screen.getByText('Paying the ferryman...')).toBeInTheDocument()
    expect(screen.getByText('Your obol grants passage')).toBeInTheDocument()

    // Verify coin theme (gold/amber) - use querySelector to find actual overlay container
    const overlay = document.querySelector('.bg-amber-950\\/90')
    expect(overlay).toBeInTheDocument()

    // The overlay goes away once the request completes
    held.resolve({ data: {} })
    await waitFor(() => {
      expect(screen.queryByText('Paying the ferryman...')).not.toBeInTheDocument()
    })
  })

  it('ATTACK: rapid fire login attempts are blocked by overlay', async () => {
    const held = holdLoginRequest()

    renderWithProviders(<Login />)

    // Wait for setup check to complete and form to render
    const emailInput = await screen.findByPlaceholderText('admin@example.com')
    const passwordInput = screen.getByPlaceholderText('••••••••')
    const submitButton = screen.getByRole('button', { name: /sign in/i })

    await userEvent.type(emailInput, 'admin@example.com')
    await userEvent.type(passwordInput, 'password123')

    // Click multiple times rapidly
    await userEvent.click(submitButton)
    await userEvent.click(submitButton)
    await userEvent.click(submitButton)

    // Overlay should block subsequent clicks (form is disabled)
    expect(emailInput).toBeDisabled()
    expect(passwordInput).toBeDisabled()
    expect(submitButton).toBeDisabled()

    // Should only execute once while the first request is still in flight
    expect(client.post).toHaveBeenCalledTimes(1)

    held.resolve({ data: {} })
    await waitFor(() => {
      expect(screen.queryByText('Paying the ferryman...')).not.toBeInTheDocument()
    })
  })

  it('clears overlay on login error', async () => {
    const held = holdLoginRequest()

    renderWithProviders(<Login />)

    // Wait for setup check to complete and form to render
    const emailInput = await screen.findByPlaceholderText('admin@example.com')
    const passwordInput = screen.getByPlaceholderText('••••••••')
    const submitButton = screen.getByRole('button', { name: /sign in/i })

    await userEvent.type(emailInput, 'wrong@example.com')
    await userEvent.type(passwordInput, 'wrong')
    await userEvent.click(submitButton)

    // Overlay appears while the request is pending
    expect(screen.getByText('Paying the ferryman...')).toBeInTheDocument()

    // Overlay clears after error
    held.reject({ response: { data: { error: 'Invalid credentials' } } })
    await waitFor(() => {
      expect(screen.queryByText('Paying the ferryman...')).not.toBeInTheDocument()
    })

    // Form should be re-enabled
    expect(emailInput).not.toBeDisabled()
    expect(passwordInput).not.toBeDisabled()
  })

  it('ATTACK: XSS in login credentials does not break overlay', async () => {
    const held = holdLoginRequest()

    renderWithProviders(<Login />)

    // Wait for setup check to complete and form to render
    const emailInput = await screen.findByPlaceholderText('admin@example.com')
    const passwordInput = screen.getByPlaceholderText('••••••••')
    const submitButton = screen.getByRole('button', { name: /sign in/i })

    // Use valid email format with XSS-like characters in password
    await userEvent.type(emailInput, 'test@example.com')
    await userEvent.type(passwordInput, '<img src=x onerror=alert(1)>')
    await userEvent.click(submitButton)

    // Overlay should still work
    expect(screen.getByText('Paying the ferryman...')).toBeInTheDocument()

    held.resolve({ data: {} })
    await waitFor(() => {
      expect(screen.queryByText('Paying the ferryman...')).not.toBeInTheDocument()
    })
  })

  it('ATTACK: network timeout does not leave overlay stuck', async () => {
    const held = holdLoginRequest()

    renderWithProviders(<Login />)

    // Wait for setup check to complete and form to render
    const emailInput = await screen.findByPlaceholderText('admin@example.com')
    const passwordInput = screen.getByPlaceholderText('••••••••')
    const submitButton = screen.getByRole('button', { name: /sign in/i })

    await userEvent.type(emailInput, 'admin@example.com')
    await userEvent.type(passwordInput, 'password123')
    await userEvent.click(submitButton)

    expect(screen.getByText('Paying the ferryman...')).toBeInTheDocument()

    // Overlay should clear after error
    held.reject(new Error('Network timeout'))
    await waitFor(() => {
      expect(screen.queryByText('Paying the ferryman...')).not.toBeInTheDocument()
    })
  })

  it('overlay has correct z-index hierarchy', async () => {
    vi.mocked(client.post).mockImplementation(
      () => new Promise(() => {}) // Never resolves
    )

    renderWithProviders(<Login />)

    // Wait for setup check to complete and form to render
    const emailInput = await screen.findByPlaceholderText('admin@example.com')
    const passwordInput = screen.getByPlaceholderText('••••••••')
    const submitButton = screen.getByRole('button', { name: /sign in/i })

    await userEvent.type(emailInput, 'admin@example.com')
    await userEvent.type(passwordInput, 'password123')
    await userEvent.click(submitButton)

    // Overlay should be z-50
    const overlay = document.querySelector('.z-50')
    expect(overlay).toBeInTheDocument()
  })

  it('overlay renders CharonCoinLoader component', async () => {
    const held = holdLoginRequest()

    renderWithProviders(<Login />)

    // Wait for setup check to complete and form to render
    const emailInput = await screen.findByPlaceholderText('admin@example.com')
    const passwordInput = screen.getByPlaceholderText('••••••••')
    const submitButton = screen.getByRole('button', { name: /sign in/i })

    await userEvent.type(emailInput, 'admin@example.com')
    await userEvent.type(passwordInput, 'password123')
    await userEvent.click(submitButton)

    // CharonCoinLoader has aria-label="Authenticating"
    expect(screen.getByLabelText('Authenticating')).toBeInTheDocument()

    held.resolve({ data: {} })
    await waitFor(() => {
      expect(screen.queryByLabelText('Authenticating')).not.toBeInTheDocument()
    })
  })

  it('does not warn about state updates after unmount when login resolves post-unmount', async () => {
    let resolveLogin: (value: { data: Record<string, never> }) => void = () => {}
    vi.mocked(client.post).mockImplementation(
      () => new Promise(resolve => { resolveLogin = resolve })
    )

    const consoleErrorSpy = vi.spyOn(console, 'error').mockImplementation(() => {})

    const { unmount } = renderWithProviders(<Login />)

    const emailInput = await screen.findByPlaceholderText('admin@example.com')
    const passwordInput = screen.getByPlaceholderText('••••••••')
    const submitButton = screen.getByRole('button', { name: /sign in/i })

    await userEvent.type(emailInput, 'admin@example.com')
    await userEvent.type(passwordInput, 'password123')
    await userEvent.click(submitButton)

    // Confirm the login request is in flight (handleSubmit's finally block
    // has not run yet) before tearing the component down.
    expect(screen.getByText('Paying the ferryman...')).toBeInTheDocument()

    unmount()

    // Resolve the in-flight login call after unmount. The isMountedRef
    // guard in Login's finally block must skip setLoading here — if it
    // didn't, React would log a "state update on an unmounted component"
    // warning via console.error.
    resolveLogin({ data: {} })

    await waitFor(() => {
      expect(mockLogin).toHaveBeenCalled()
    })

    expect(consoleErrorSpy).not.toHaveBeenCalledWith(
      expect.stringContaining('unmounted component')
    )

    consoleErrorSpy.mockRestore()
  })
})
