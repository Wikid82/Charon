import { render, screen } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import App from '../App'

import type { User } from '../context/AuthContextValue'

const authState = vi.hoisted(() => ({
  user: null as User | null,
}))

vi.mock('../hooks/useAuth', () => ({
  useAuth: () => ({
    user: authState.user,
    isAuthenticated: authState.user !== null,
    isLoading: false,
    login: vi.fn(),
    logout: vi.fn(),
    changePassword: vi.fn(),
    refetchUser: vi.fn(),
  }),
}))

vi.mock('../components/SetupGuard', () => ({
  SetupGuard: ({ children }: { children: React.ReactNode }) => children,
}))

vi.mock('../components/Layout', () => ({
  default: ({ children }: { children: React.ReactNode }) => (
    <div data-testid="admin-layout">{children}</div>
  ),
}))

vi.mock('../pages/PassthroughLanding', () => ({
  default: () => <h1>Passthrough launcher page</h1>,
}))

vi.mock('../pages/Dashboard', () => ({
  default: () => <h1>Dashboard page</h1>,
}))

vi.mock('../pages/ProxyHosts', () => ({
  default: () => <h1>Proxy hosts page</h1>,
}))

vi.mock('../pages/Settings', async () => {
  const { Outlet } = await import('react-router')
  return {
    default: () => (
      <div>
        <h1>Settings page</h1>
        <Outlet />
      </div>
    ),
  }
})

vi.mock('../pages/SystemSettings', () => ({
  default: () => <p>System settings section</p>,
}))

const renderAt = (path: string) => {
  window.history.pushState({}, '', path)
  return render(<App />)
}

describe('App routing for passthrough users', () => {
  beforeEach(() => {
    localStorage.setItem('charon_auth_token', 'test-token')
    authState.user = null
  })

  it('sends a passthrough user from the dashboard route to /passthrough without the admin shell', async () => {
    authState.user = { user_id: 2, role: 'passthrough' }

    renderAt('/')

    expect(await screen.findByRole('heading', { name: 'Passthrough launcher page' })).toBeInTheDocument()
    expect(window.location.pathname).toBe('/passthrough')
    expect(screen.queryByTestId('admin-layout')).not.toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: 'Dashboard page' })).not.toBeInTheDocument()
  })

  it('sends a passthrough user from an admin page to /passthrough', async () => {
    authState.user = { user_id: 2, role: 'passthrough' }

    renderAt('/proxy-hosts')

    expect(await screen.findByRole('heading', { name: 'Passthrough launcher page' })).toBeInTheDocument()
    expect(window.location.pathname).toBe('/passthrough')
    expect(screen.queryByRole('heading', { name: 'Proxy hosts page' })).not.toBeInTheDocument()
  })

  it('sends a passthrough user from settings to /passthrough', async () => {
    authState.user = { user_id: 2, role: 'passthrough' }

    renderAt('/settings')

    expect(await screen.findByRole('heading', { name: 'Passthrough launcher page' })).toBeInTheDocument()
    expect(window.location.pathname).toBe('/passthrough')
    expect(screen.queryByRole('heading', { name: 'Settings page' })).not.toBeInTheDocument()
  })

  it('renders the launcher directly for a passthrough user at /passthrough', async () => {
    authState.user = { user_id: 2, role: 'passthrough' }

    renderAt('/passthrough')

    expect(await screen.findByRole('heading', { name: 'Passthrough launcher page' })).toBeInTheDocument()
    expect(window.location.pathname).toBe('/passthrough')
  })
})

describe('App routing for admin and user roles', () => {
  beforeEach(() => {
    localStorage.setItem('charon_auth_token', 'test-token')
    authState.user = null
  })

  it('renders the settings page inside the admin layout for a user role', async () => {
    authState.user = { user_id: 3, role: 'user' }

    renderAt('/settings')

    expect(await screen.findByRole('heading', { name: 'Settings page' })).toBeInTheDocument()
    expect(screen.getByTestId('admin-layout')).toBeInTheDocument()
    expect(await screen.findByText('System settings section')).toBeInTheDocument()
    expect(window.location.pathname).toBe('/settings')
  })

  it('renders the settings page for an admin role', async () => {
    authState.user = { user_id: 1, role: 'admin' }

    renderAt('/settings')

    expect(await screen.findByRole('heading', { name: 'Settings page' })).toBeInTheDocument()
    expect(window.location.pathname).toBe('/settings')
  })

  it('renders the dashboard for a user role at /', async () => {
    authState.user = { user_id: 3, role: 'user' }

    renderAt('/')

    expect(await screen.findByRole('heading', { name: 'Dashboard page' })).toBeInTheDocument()
    expect(window.location.pathname).toBe('/')
  })
})

describe('App toast layering', () => {
  beforeEach(() => {
    localStorage.setItem('charon_auth_token', 'test-token')
    authState.user = null
  })

  const readZIndexClassValue = (element: Element): number | null => {
    const token = Array.from(element.classList).find(cls => cls.startsWith('z-'))
    if (!token) return null
    const parsed = Number(token.slice(2).replace(/[[\]]/g, ''))
    return Number.isNaN(parsed) ? null : parsed
  }

  it('keeps the react-hot-toast container below modal z-index tiers', async () => {
    authState.user = { user_id: 3, role: 'user' }

    renderAt('/')

    expect(await screen.findByRole('heading', { name: 'Dashboard page' })).toBeInTheDocument()
    // react-hot-toast's container has no accessible role or text — use DOM query
    // eslint-disable-next-line testing-library/no-node-access
    const toasterContainer = document.querySelector<HTMLElement>('[data-rht-toaster]')
    expect(toasterContainer).not.toBeNull()
    const zIndex = Number(toasterContainer?.style.zIndex)
    expect(Number.isNaN(zIndex)).toBe(false)
    expect(zIndex).toBeLessThan(40)
  })

  it('keeps the custom toast container below modal z-index tiers', async () => {
    authState.user = { user_id: 3, role: 'user' }

    renderAt('/')

    expect(await screen.findByRole('heading', { name: 'Dashboard page' })).toBeInTheDocument()
    const customContainer = screen.getByTestId('toast-container')
    const zIndex = readZIndexClassValue(customContainer)
    expect(zIndex).not.toBeNull()
    expect(zIndex as number).toBeLessThan(40)
  })
})
