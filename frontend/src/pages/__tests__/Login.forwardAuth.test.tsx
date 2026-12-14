import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor, fireEvent } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import client from '../../api/client'
import * as forwardAuthApi from '../../api/forwardAuth'
import { getSetupStatus } from '../../api/setup'
import { useAuth } from '../../hooks/useAuth'
import Login from '../Login'

import type { AuthContextType } from '../../context/AuthContextValue'

const mockNavigate = vi.fn()
vi.mock('react-router', async () => {
  const actual = await vi.importActual('react-router')
  return {
    ...actual,
    useNavigate: () => mockNavigate,
  }
})

vi.mock('../../api/setup', () => ({ getSetupStatus: vi.fn() }))
vi.mock('../../api/forwardAuth')
vi.mock('../../hooks/useAuth')

const ACCEPTED = 'https://app.example.com/private?x=1'

/** Replaces window.location so assign() can be observed (jsdom does not navigate). */
const stubLocationAssign = () => {
  const assign = vi.fn()
  const original = window.location
  Object.defineProperty(window, 'location', {
    value: { ...original, assign },
    writable: true,
    configurable: true,
  })
  return { assign, restore: () => Object.defineProperty(window, 'location', { value: original, writable: true, configurable: true }) }
}

/** Renders the sign-in page at /login?rd=... with the given signed-in user (or none). */
const renderLogin = (search: string, user: { role: string } | null) => {
  vi.mocked(useAuth).mockReturnValue({ login: vi.fn(), user } as unknown as AuthContextType)
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } })
  return render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter initialEntries={[`/login${search}`]}>
        <Login />
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

const fillAndSubmit = async () => {
  fireEvent.change(await screen.findByPlaceholderText(/admin@example.com/i), { target: { value: 'a@b.com' } })
  fireEvent.change(screen.getByPlaceholderText(/••••••••/i), { target: { value: 'pw' } })
  fireEvent.click(screen.getByRole('button', { name: /Sign In/i }))
}

describe('<Login /> gateway return (rd)', () => {
  let location: ReturnType<typeof stubLocationAssign>

  beforeEach(() => {
    vi.clearAllMocks()
    vi.mocked(getSetupStatus).mockResolvedValue({ setupRequired: false } as never)
    location = stubLocationAssign()
  })

  afterEach(() => {
    location.restore()
    vi.restoreAllMocks()
  })

  it('goes to the accepted rd after a successful sign-in', async () => {
    vi.spyOn(client, 'post').mockResolvedValueOnce({ data: { token: 't' } })
    vi.mocked(forwardAuthApi.startForwardAuthSession).mockResolvedValue({ redirect: ACCEPTED })
    renderLogin(`?rd=${encodeURIComponent(ACCEPTED)}`, null)

    await fillAndSubmit()

    await waitFor(() => expect(location.assign).toHaveBeenCalledWith(ACCEPTED))
    expect(forwardAuthApi.startForwardAuthSession).toHaveBeenCalledWith(ACCEPTED)
    expect(mockNavigate).not.toHaveBeenCalled()
  })

  it('ignores a foreign rd after sign-in and lands on the dashboard', async () => {
    vi.spyOn(client, 'post').mockResolvedValueOnce({ data: { token: 't' } })
    vi.mocked(forwardAuthApi.startForwardAuthSession).mockResolvedValue({ redirect: null })
    renderLogin('?rd=' + encodeURIComponent('https://evil.example.org/steal'), null)

    await fillAndSubmit()

    await waitFor(() => expect(mockNavigate).toHaveBeenCalledWith('/', { replace: true }))
    expect(forwardAuthApi.startForwardAuthSession).toHaveBeenCalledWith('https://evil.example.org/steal')
    expect(location.assign).not.toHaveBeenCalled()
  })

  it('lands on the dashboard when the gateway refuses the session call', async () => {
    vi.spyOn(client, 'post').mockResolvedValueOnce({ data: { token: 't' } })
    vi.mocked(forwardAuthApi.startForwardAuthSession).mockRejectedValue(new Error('not configured'))
    renderLogin(`?rd=${encodeURIComponent(ACCEPTED)}`, null)

    await fillAndSubmit()

    await waitFor(() => expect(mockNavigate).toHaveBeenCalledWith('/', { replace: true }))
    expect(location.assign).not.toHaveBeenCalled()
  })

  it('does not call the gateway after sign-in when there is no rd', async () => {
    vi.spyOn(client, 'post').mockResolvedValueOnce({ data: { token: 't' } })
    renderLogin('', null)

    await fillAndSubmit()

    await waitFor(() => expect(mockNavigate).toHaveBeenCalledWith('/', { replace: true }))
    expect(forwardAuthApi.startForwardAuthSession).not.toHaveBeenCalled()
  })

  it('sends an already signed-in user with a valid rd straight back without showing the form', async () => {
    vi.mocked(forwardAuthApi.startForwardAuthSession).mockResolvedValue({ redirect: ACCEPTED })
    renderLogin(`?rd=${encodeURIComponent(ACCEPTED)}`, { role: 'user' })

    await waitFor(() => expect(location.assign).toHaveBeenCalledWith(ACCEPTED))
    expect(forwardAuthApi.startForwardAuthSession).toHaveBeenCalledTimes(1)
    expect(screen.queryByRole('button', { name: /Sign In/i })).not.toBeInTheDocument()
  })

  it('sends an already signed-in user with a foreign rd to the dashboard', async () => {
    vi.mocked(forwardAuthApi.startForwardAuthSession).mockResolvedValue({ redirect: null })
    renderLogin('?rd=' + encodeURIComponent('https://evil.example.org/'), { role: 'user' })

    await waitFor(() => expect(mockNavigate).toHaveBeenCalledWith('/', { replace: true }))
    expect(location.assign).not.toHaveBeenCalled()
  })

  it('keeps the form for a signed-in user when there is no rd', async () => {
    renderLogin('', { role: 'user' })

    expect(await screen.findByRole('button', { name: /Sign In/i })).toBeInTheDocument()
    expect(forwardAuthApi.startForwardAuthSession).not.toHaveBeenCalled()
    expect(mockNavigate).not.toHaveBeenCalled()
  })
})
