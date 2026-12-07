import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import client from '../../api/client'
import { getSetupStatus } from '../../api/setup'
import { useAuth } from '../../hooks/useAuth'
import Login from '../Login'

import type { AuthContextType, User } from '../../context/AuthContextValue'

const mockNavigate = vi.fn()
vi.mock('react-router', async () => {
  const actual = await vi.importActual('react-router')
  return {
    ...actual,
    useNavigate: () => mockNavigate,
  }
})

vi.mock('../../api/setup', () => ({ getSetupStatus: vi.fn() }))
vi.mock('../../hooks/useAuth')

type LoginResult = User | null

/**
 * Renders /login as RequireAuth leaves it: `from` is the location the user first asked for (or absent).
 * `login` resolves with `signedInUser`, the way AuthContext.login does after a successful sign-in.
 */
const renderSignIn = (from: unknown, signedInUser: LoginResult) => {
  const login = vi.fn().mockResolvedValue(signedInUser)
  vi.mocked(useAuth).mockReturnValue({ login, user: null } as unknown as AuthContextType)
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } })
  const entry = from === undefined ? '/login' : { pathname: '/login', state: { from } }
  render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter initialEntries={[entry]}>
        <Login />
      </MemoryRouter>
    </QueryClientProvider>,
  )
  return { login }
}

const submitCredentials = async () => {
  fireEvent.change(await screen.findByPlaceholderText(/admin@example.com/i), { target: { value: 'a@b.com' } })
  fireEvent.change(screen.getByPlaceholderText(/••••••••/i), { target: { value: 'pw' } })
  fireEvent.click(screen.getByRole('button', { name: /Sign In/i }))
}

const adminUser: User = { user_id: 1, role: 'admin', email: 'a@b.com' }
const passthroughUser: User = { user_id: 2, role: 'passthrough', email: 'p@b.com' }

describe('<Login /> destination after sign-in', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.mocked(getSetupStatus).mockResolvedValue({ setupRequired: false } as never)
    vi.spyOn(client, 'post').mockResolvedValue({ data: { token: 't' } })
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('returns to the internal page the user first asked for', async () => {
    renderSignIn({ pathname: '/certificates', search: '?tab=2', hash: '' }, adminUser)

    await submitCredentials()

    await waitFor(() => expect(mockNavigate).toHaveBeenCalledWith('/certificates?tab=2', { replace: true }))
  })

  it('ignores a from value that is an absolute URL and goes to the dashboard', async () => {
    renderSignIn({ pathname: 'https://evil.example.org/steal' }, adminUser)

    await submitCredentials()

    await waitFor(() => expect(mockNavigate).toHaveBeenCalledWith('/', { replace: true }))
  })

  it('ignores a protocol-relative from value', async () => {
    renderSignIn({ pathname: '//evil.example.org/steal' }, adminUser)

    await submitCredentials()

    await waitFor(() => expect(mockNavigate).toHaveBeenCalledWith('/', { replace: true }))
  })

  it('sends a passthrough user to their launcher when there is no from value', async () => {
    renderSignIn(undefined, passthroughUser)

    await submitCredentials()

    await waitFor(() => expect(mockNavigate).toHaveBeenCalledWith('/passthrough', { replace: true }))
  })

  it('falls back to the dashboard when login resolves without a user', async () => {
    renderSignIn(undefined, null)

    await submitCredentials()

    await waitFor(() => expect(mockNavigate).toHaveBeenCalledWith('/', { replace: true }))
  })

  it('still honours a valid from value for a passthrough user', async () => {
    renderSignIn({ pathname: '/settings' }, passthroughUser)

    await submitCredentials()

    await waitFor(() => expect(mockNavigate).toHaveBeenCalledWith('/settings', { replace: true }))
  })
})
