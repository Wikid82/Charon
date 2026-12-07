import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import * as launcherApi from '../../api/launcher'
import * as authHook from '../../hooks/useAuth'
import PassthroughLanding from '../PassthroughLanding'

import type { AuthContextType } from '../../context/AuthContextValue'

vi.mock('../../api/launcher', () => ({
  getAccessibleHosts: vi.fn(),
}))

const api = vi.mocked(launcherApi)

const HOSTS: launcherApi.AccessibleHost[] = [
  { uuid: 'a-uuid', name: 'Audiobooks', url: 'https://audiobooks.example.com', icon: null },
  { uuid: 'b-uuid', name: 'Recipes', url: 'http://recipes.example.com', icon: { source: 'emoji', emoji: '🍲' } },
]

const logout = vi.fn()

function renderPage() {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  vi.spyOn(authHook, 'useAuth').mockReturnValue({
    user: { user_id: 7, role: 'passthrough', name: 'Pat Passthrough' },
    logout,
  } as unknown as AuthContextType)
  return render(
    <QueryClientProvider client={queryClient}>
      <PassthroughLanding />
    </QueryClientProvider>
  )
}

describe('PassthroughLanding', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('shows a loading status while the launcher list is in flight', () => {
    api.getAccessibleHosts.mockReturnValue(new Promise(() => {}))

    renderPage()

    const status = screen.getByRole('status')
    expect(status).toHaveAttribute('aria-busy', 'true')
    expect(within(status).getByText('Loading your apps')).toBeInTheDocument()
    expect(screen.queryByRole('link')).not.toBeInTheDocument()
  })

  it('shows an error alert with a retry button that refetches the list', async () => {
    api.getAccessibleHosts.mockRejectedValueOnce(new Error('offline')).mockResolvedValueOnce(HOSTS)
    const user = userEvent.setup()

    renderPage()

    expect(await screen.findByText('Your apps could not be loaded.')).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'Try again' }))

    expect(await screen.findByRole('link', { name: 'Audiobooks' })).toBeInTheDocument()
    expect(api.getAccessibleHosts).toHaveBeenCalledTimes(2)
  })

  it('shows the empty state when no apps are granted', async () => {
    api.getAccessibleHosts.mockResolvedValue([])

    renderPage()

    expect(await screen.findByText('No apps yet')).toBeInTheDocument()
    expect(
      screen.getByText('No apps have been shared with you yet. Ask the person who runs this server.')
    ).toBeInTheDocument()
    expect(screen.queryByRole('link')).not.toBeInTheDocument()
  })

  it('renders one tile per granted app in server order', async () => {
    api.getAccessibleHosts.mockResolvedValue(HOSTS)

    renderPage()

    const list = await screen.findByRole('list', { name: 'Your apps' })
    const items = within(list).getAllByRole('listitem')
    expect(items).toHaveLength(2)
    expect(within(items[0]).getByRole('link', { name: 'Audiobooks' })).toHaveAttribute(
      'href',
      'https://audiobooks.example.com'
    )
    expect(within(items[1]).getByRole('link', { name: 'Recipes' })).toHaveAttribute('href', 'http://recipes.example.com')
  })

  it('shows the signed-in user name under the heading', async () => {
    api.getAccessibleHosts.mockResolvedValue([])

    renderPage()

    expect(await screen.findByText('Pat Passthrough')).toBeInTheDocument()
  })

  it('focuses the level-1 heading on mount', async () => {
    api.getAccessibleHosts.mockResolvedValue(HOSTS)

    renderPage()

    const heading = screen.getByRole('heading', { level: 1, name: 'Your apps' })
    await waitFor(() => expect(heading).toHaveFocus())
    expect(heading).toHaveAttribute('tabindex', '-1')
  })

  it('signs the user out from the logout button', async () => {
    api.getAccessibleHosts.mockResolvedValue(HOSTS)
    const user = userEvent.setup()

    renderPage()

    await user.click(screen.getByRole('button', { name: 'Logout' }))

    expect(logout).toHaveBeenCalledTimes(1)
  })

  it('moves keyboard focus through the tiles in DOM order', async () => {
    api.getAccessibleHosts.mockResolvedValue(HOSTS)
    const user = userEvent.setup()

    renderPage()

    const first = await screen.findByRole('link', { name: 'Audiobooks' })
    first.focus()
    await user.tab()

    expect(screen.getByRole('link', { name: 'Recipes' })).toHaveFocus()
  })
})
