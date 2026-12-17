import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { type ReactNode } from 'react'
import { BrowserRouter } from 'react-router'
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'

import client from '../../api/client'
import * as featureFlagsApi from '../../api/featureFlags'
import * as settingsApi from '../../api/settings'
import { ThemeProvider } from '../../context/ThemeContext'
import * as useMediaQueryModule from '../../hooks/useMediaQuery'
import { toast } from '../../utils/toast'
import Layout from '../Layout'

const mockLogout = vi.fn()

// Mutable auth state so individual tests can exercise role-based nav gating.
let mockUser: { role: string } | undefined

vi.mock('../../hooks/useMediaQuery', () => ({
  useMediaQuery: vi.fn().mockReturnValue(false),
}))

// Mock AuthContext
vi.mock('../../hooks/useAuth', () => ({
  useAuth: () => ({
    logout: mockLogout,
    user: mockUser,
  }),
}))

// Mock API
vi.mock('../../api/settings', async (importOriginal) => ({
  ...(await importOriginal<typeof settingsApi>()),
  getSettings: vi.fn().mockResolvedValue({}),
}))

vi.mock('../../api/health', () => ({
  checkHealth: vi.fn().mockResolvedValue({
    version: '0.1.0',
    git_commit: 'abcdef1',
  }),
}))

vi.mock('../../api/featureFlags', () => ({
  getFeatureFlags: vi.fn().mockResolvedValue({
    'feature.cerberus.enabled': true,
    'feature.uptime.enabled': true,
  }),
}))

// Mock System API to prevent unhandled network requests
vi.mock('../../api/system', () => ({
  getNotifications: vi.fn().mockResolvedValue([]),
  getActiveAlerts: vi.fn().mockResolvedValue([]),
  markNotificationRead: vi.fn(),
  markAllNotificationsRead: vi.fn(),
  checkUpdates: vi.fn().mockResolvedValue({ available: false }),
}))

// Layout mounts WhatsNewModal (mode="status") unconditionally — stub its
// hooks so the modal self-gates closed (show_changelog: false) and no
// unmocked network request is made during unrelated Layout tests.
vi.mock('../../hooks/useChangelog', () => ({
  useChangelogStatus: vi.fn().mockReturnValue({ data: { show_changelog: false, versions: [] }, isError: false }),
  useChangelogAll: vi.fn().mockReturnValue({ data: undefined, isError: false }),
  useAckChangelog: vi.fn().mockReturnValue({ mutate: vi.fn() }),
}))

// Layout renders its own toast notifications outside a mounted ToastContainer
// in these tests — mock the utility so we can assert on calls directly.
vi.mock('../../utils/toast', () => ({
  toast: {
    success: vi.fn(),
    error: vi.fn(),
    info: vi.fn(),
    warning: vi.fn(),
  },
}))

const renderWithProviders = (children: ReactNode) => {
  const queryClient = new QueryClient({
    defaultOptions: {
      queries: {
        retry: false,
      },
    },
  })

  return render(
    <QueryClientProvider client={queryClient}>
      <BrowserRouter>
        <ThemeProvider>
          {children}
        </ThemeProvider>
      </BrowserRouter>
    </QueryClientProvider>
  )
}

describe('Layout', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockUser = { role: 'admin' }
    localStorage.clear()
    localStorage.setItem('sidebarCollapsed', 'false')
    // Default: all features enabled
    vi.mocked(featureFlagsApi.getFeatureFlags).mockResolvedValue({
      'feature.cerberus.enabled': true,
      'feature.uptime.enabled': true,
    })
  })

  it('renders the application logo', () => {
    renderWithProviders(
      <Layout>
        <div>Test Content</div>
      </Layout>
    )

    const logos = screen.getAllByAltText('Charon')
    expect(logos.length).toBeGreaterThan(0)
    expect(logos[0]).toBeInTheDocument()
  })

  it('keeps the default logo when a settings value is a boolean flag rather than a URL', async () => {
    vi.mocked(settingsApi.getSettings).mockResolvedValue({ 'ui.logo_url': true })
    renderWithProviders(
      <Layout>
        <div>Test Content</div>
      </Layout>
    )

    await waitFor(() => expect(settingsApi.getSettings).toHaveBeenCalled())
    expect(screen.getAllByAltText('Charon')[0].getAttribute('src')).toBe('/logo.png')
  })

  it('shows the logo (not the banner) at the top of the sidebar when expanded', () => {
    localStorage.setItem('sidebarCollapsed', 'false')
    renderWithProviders(
      <Layout>
        <div>Test Content</div>
      </Layout>
    )

    expect(document.querySelector('picture')).toBeNull()
    const logo = screen.getAllByAltText('Charon')[0]
    expect(logo.getAttribute('src')).toBe('/logo.png')
  })

  it('shows the logo at the top of the sidebar when collapsed', () => {
    localStorage.setItem('sidebarCollapsed', 'true')
    renderWithProviders(
      <Layout>
        <div>Test Content</div>
      </Layout>
    )

    expect(document.querySelector('picture')).toBeNull()
    const logo = screen.getAllByAltText('Charon')[0]
    expect(logo.getAttribute('src')).toBe('/logo.png')
  })

  it('renders all navigation items', async () => {
    const user = userEvent.setup()
    renderWithProviders(
      <Layout>
        <div>Test Content</div>
      </Layout>
    )

    expect(await screen.findByText('Dashboard')).toBeInTheDocument()
    expect(await screen.findByText('Proxy Hosts')).toBeInTheDocument()
    expect(await screen.findByText('Domains')).toBeInTheDocument()
    expect(await screen.findByText('Certificates')).toBeInTheDocument()
    expect(await screen.findByText('DNS')).toBeInTheDocument()
    expect(await screen.findByText('Settings')).toBeInTheDocument()

    // Expand Hecate to see nested items
    await user.click(await screen.findByRole('button', { name: /hecate/i }))
    expect(await screen.findByText('Sources')).toBeInTheDocument()
    expect(await screen.findByText('Tunnels')).toBeInTheDocument()
    expect(await screen.findByText('Providers')).toBeInTheDocument()
    expect(await screen.findByText('Agent')).toBeInTheDocument()

    // Expand DNS to see nested items
    await user.click(await screen.findByRole('button', { name: /dns/i }))
    expect(await screen.findByText('DNS Providers')).toBeInTheDocument()
    expect(await screen.findByText('Plugins')).toBeInTheDocument()

    // Expand Security to see nested items
    await user.click(await screen.findByRole('button', { name: /cerberus/i }))
    expect(await screen.findByText('Access Lists')).toBeInTheDocument()
    expect(await screen.findByText('Rate Limiting')).toBeInTheDocument()

    // Expand Tasks and Import to see nested items
    await user.click(await screen.findByRole('button', { name: /tasks/i }))
    expect(await screen.findByText('Import')).toBeInTheDocument()
    await user.click(await screen.findByRole('button', { name: /import/i }))
    expect(await screen.findByText('Caddyfile')).toBeInTheDocument()
    const crowdSecLinks = await screen.findAllByRole('link', { name: 'CrowdSec' })
    expect(crowdSecLinks.some(link => link.getAttribute('href') === '/tasks/import/crowdsec')).toBe(true)
    expect(await screen.findByText('Import NPM')).toBeInTheDocument()
    expect(await screen.findByText('Import JSON')).toBeInTheDocument()
  })

  it('renders children content', () => {
    renderWithProviders(
      <Layout>
        <div data-testid="test-content">Test Content</div>
      </Layout>
    )

    expect(screen.getByTestId('test-content')).toBeInTheDocument()
  })

  it('displays version information', async () => {
    renderWithProviders(
      <Layout>
        <div>Test Content</div>
      </Layout>
    )

    expect(await screen.findByText('Version 0.1.0')).toBeInTheDocument()
  })

  it('renders support/donation links in the sidebar footer', async () => {
    renderWithProviders(
      <Layout>
        <div>Test Content</div>
      </Layout>
    )

    const sponsorLink = await screen.findByRole('link', {
      name: 'Sponsor Charon on GitHub',
    })
    expect(sponsorLink).toHaveAttribute('href', 'https://github.com/sponsors/Wikid82')
    expect(sponsorLink).toHaveAttribute('target', '_blank')
    expect(sponsorLink).toHaveAttribute('rel', 'noopener noreferrer')

    const coffeeLink = await screen.findByRole('link', {
      name: 'Support Charon on Buy Me a Coffee',
    })
    expect(coffeeLink).toHaveAttribute('href', 'https://buymeacoffee.com/Wikid82')
    expect(coffeeLink).toHaveAttribute('target', '_blank')
    expect(coffeeLink).toHaveAttribute('rel', 'noopener noreferrer')
  })

  describe('share button in the sidebar footer', () => {
    const shareUrl = 'https://github.com/StyxWorks/charon'

    afterEach(() => {
      // @ts-expect-error -- restoring jsdom's undefined default between tests
      delete navigator.share
      vi.restoreAllMocks()
    })

    it('uses the Web Share API when available', async () => {
      const shareMock = vi.fn().mockResolvedValue(undefined)
      Object.defineProperty(navigator, 'share', {
        value: shareMock,
        configurable: true,
        writable: true,
      })
      const clipboardSpy = vi.spyOn(navigator.clipboard, 'writeText')

      renderWithProviders(
        <Layout>
          <div>Test Content</div>
        </Layout>
      )

      const shareButton = await screen.findByRole('button', { name: 'Share Charon' })
      await userEvent.click(shareButton)

      expect(shareMock).toHaveBeenCalledWith(
        expect.objectContaining({ title: 'Charon', url: shareUrl })
      )
      expect(clipboardSpy).not.toHaveBeenCalled()
    })

    it('silently no-ops when the user cancels the native share sheet', async () => {
      const abortError = Object.assign(new Error('cancelled'), { name: 'AbortError' })
      const shareMock = vi.fn().mockRejectedValue(abortError)
      Object.defineProperty(navigator, 'share', {
        value: shareMock,
        configurable: true,
        writable: true,
      })
      const clipboardSpy = vi.spyOn(navigator.clipboard, 'writeText')

      renderWithProviders(
        <Layout>
          <div>Test Content</div>
        </Layout>
      )

      const shareButton = await screen.findByRole('button', { name: 'Share Charon' })
      await userEvent.click(shareButton)

      expect(shareMock).toHaveBeenCalled()
      expect(clipboardSpy).not.toHaveBeenCalled()
    })

    it('falls back to clipboard copy with a success toast when the Web Share API is unavailable', async () => {
      // @ts-expect-error -- simulating an environment without the Web Share API
      delete navigator.share
      const clipboardSpy = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue(undefined)

      renderWithProviders(
        <Layout>
          <div>Test Content</div>
        </Layout>
      )

      const shareButton = await screen.findByRole('button', { name: 'Share Charon' })
      await userEvent.click(shareButton)

      await waitFor(() => {
        expect(clipboardSpy).toHaveBeenCalledWith(shareUrl)
      })
      expect(toast.success).toHaveBeenCalledWith('Link copied to clipboard')
      expect(toast.error).not.toHaveBeenCalled()
    })

    it('shows an error toast when the clipboard fallback fails', async () => {
      // @ts-expect-error -- simulating an environment without the Web Share API
      delete navigator.share
      vi.spyOn(navigator.clipboard, 'writeText').mockRejectedValue(new Error('denied'))

      renderWithProviders(
        <Layout>
          <div>Test Content</div>
        </Layout>
      )

      const shareButton = await screen.findByRole('button', { name: 'Share Charon' })
      await userEvent.click(shareButton)

      await waitFor(() => {
        expect(toast.error).toHaveBeenCalledWith('Failed to copy link to clipboard')
      })
      expect(toast.success).not.toHaveBeenCalled()
    })
  })

  it('orders the sidebar footer as icon row, then version block, then logout button, with GitHub Sponsors before Buy Me a Coffee', async () => {
    renderWithProviders(
      <Layout>
        <div>Test Content</div>
      </Layout>
    )

    const sponsorLink = await screen.findByRole('link', { name: 'Sponsor Charon on GitHub' })
    const coffeeLink = await screen.findByRole('link', { name: 'Support Charon on Buy Me a Coffee' })
    const versionText = await screen.findByText('Version 0.1.0')
    const logoutButton = await screen.findByRole('button', { name: /logout/i })

    // Sponsors icon precedes Coffee icon in the DOM.
    expect(sponsorLink.compareDocumentPosition(coffeeLink) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()

    // Icon row precedes the version block, which precedes the logout button.
    expect(coffeeLink.compareDocumentPosition(versionText) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(versionText.compareDocumentPosition(logoutButton) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('calls logout when logout button is clicked', async () => {
    renderWithProviders(
      <Layout>
        <div>Test Content</div>
      </Layout>
    )

    await userEvent.click(screen.getByText('Logout'))

    expect(mockLogout).toHaveBeenCalled()
  })

  it('toggles sidebar on mobile', async () => {
    vi.mocked(useMediaQueryModule.useMediaQuery).mockReturnValue(true)

    renderWithProviders(
      <Layout>
        <div>Test Content</div>
      </Layout>
    )

    // The mobile sidebar toggle is found by test-id
    const toggleButton = screen.getByTestId('mobile-menu-toggle')

    // Click to open the sidebar
    await userEvent.click(toggleButton)

    // The overlay should be present when mobile sidebar is open
    // The overlay has class 'fixed inset-0 bg-gray-900/50 z-20 lg:hidden'
    // Click the toggle again to close
    await userEvent.click(toggleButton)

    // Toggle button should still be in the document
    expect(toggleButton).toBeInTheDocument()
  })

  it('persists collapse state to localStorage', async () => {
    localStorage.clear()
    renderWithProviders(
      <Layout>
        <div>Test Content</div>
      </Layout>
    )

    const collapseBtn = await screen.findByTitle('Collapse sidebar')
    await userEvent.click(collapseBtn)
    expect(JSON.parse(localStorage.getItem('sidebarCollapsed') || 'false')).toBe(true)
  })

  it('restores collapsed state from localStorage on load', async () => {
    localStorage.setItem('sidebarCollapsed', 'true')

    renderWithProviders(
      <Layout>
        <div>Test Content</div>
      </Layout>
    )

    expect(await screen.findByTitle('Expand sidebar')).toBeInTheDocument()
  })

  describe('Feature Flags - Conditional Sidebar Items', () => {
    it('displays Cerberus nav item when Cerberus is enabled', async () => {
      vi.mocked(featureFlagsApi.getFeatureFlags).mockResolvedValue({
        'feature.cerberus.enabled': true,
        'feature.uptime.enabled': true,
      })

      renderWithProviders(
        <Layout>
          <div>Test Content</div>
        </Layout>
      )

      await waitFor(() => {
        expect(screen.getByText('Cerberus')).toBeInTheDocument()
      })
    })

    it('hides Cerberus nav item when Cerberus is disabled', async () => {
      vi.mocked(featureFlagsApi.getFeatureFlags).mockResolvedValue({
        'feature.cerberus.enabled': false,
        'feature.uptime.enabled': true,
      })

      renderWithProviders(
        <Layout>
          <div>Test Content</div>
        </Layout>
      )

      await waitFor(() => {
        expect(screen.queryByText('Cerberus')).not.toBeInTheDocument()
      })
    })

    it('displays Uptime nav item when Uptime is enabled', async () => {
      vi.mocked(featureFlagsApi.getFeatureFlags).mockResolvedValue({
        'feature.cerberus.enabled': true,
        'feature.uptime.enabled': true,
      })

      renderWithProviders(
        <Layout>
          <div>Test Content</div>
        </Layout>
      )

      await waitFor(() => {
        expect(screen.getByText('Uptime')).toBeInTheDocument()
      })
    })

    it('hides Uptime nav item when Uptime is disabled', async () => {
      vi.mocked(featureFlagsApi.getFeatureFlags).mockResolvedValue({
        'feature.cerberus.enabled': true,
        'feature.uptime.enabled': false,
      })

      renderWithProviders(
        <Layout>
          <div>Test Content</div>
        </Layout>
      )

      await waitFor(() => {
        expect(screen.queryByText('Uptime')).not.toBeInTheDocument()
      })
    })

    it('shows Cerberus and Uptime when both features are enabled', async () => {
      vi.mocked(featureFlagsApi.getFeatureFlags).mockResolvedValue({
        'feature.cerberus.enabled': true,
        'feature.uptime.enabled': true,
      })

      renderWithProviders(
        <Layout>
          <div>Test Content</div>
        </Layout>
      )

      await waitFor(() => {
        expect(screen.getByText('Cerberus')).toBeInTheDocument()
        expect(screen.getByText('Uptime')).toBeInTheDocument()
      })
    })

    it('hides both Cerberus and Uptime when both features are disabled', async () => {
      vi.mocked(featureFlagsApi.getFeatureFlags).mockResolvedValue({
        'feature.cerberus.enabled': false,
        'feature.uptime.enabled': false,
      })

      renderWithProviders(
        <Layout>
          <div>Test Content</div>
        </Layout>
      )

      await waitFor(() => {
        expect(screen.queryByText('Cerberus')).not.toBeInTheDocument()
        expect(screen.queryByText('Uptime')).not.toBeInTheDocument()
      })
    })

    it('defaults to showing Cerberus and Uptime when feature flags are loading', async () => {
      vi.mocked(featureFlagsApi.getFeatureFlags).mockResolvedValue({})

      renderWithProviders(
        <Layout>
          <div>Test Content</div>
        </Layout>
      )

      // When flags are undefined, items should be visible by default (conservative approach)
      await waitFor(() => {
        expect(screen.getByText('Cerberus')).toBeInTheDocument()
        expect(screen.getByText('Uptime')).toBeInTheDocument()
      })
    })

    it('shows other nav items regardless of feature flags', async () => {
      vi.mocked(featureFlagsApi.getFeatureFlags).mockResolvedValue({
        'feature.cerberus.enabled': false,
        'feature.uptime.enabled': false,
      })

      renderWithProviders(
        <Layout>
          <div>Test Content</div>
        </Layout>
      )

      await waitFor(() => {
        expect(screen.getByText('Dashboard')).toBeInTheDocument()
        expect(screen.getByText('Proxy Hosts')).toBeInTheDocument()
        expect(screen.getByText('Certificates')).toBeInTheDocument()
      })

      // Sources is now nested under Hecate — expand to verify
      const hecateBtn = await screen.findByRole('button', { name: /hecate/i })
      await userEvent.setup().click(hecateBtn)
      expect(await screen.findByText('Sources')).toBeInTheDocument()
    })
  })

  describe('aria-current on nav links', () => {
    afterEach(() => {
      // Reset the URL between tests since BrowserRouter reads window.location
      // at mount time and jsdom's location persists across tests in this file.
      window.history.pushState({}, '', '/')
    })

    it('adds aria-current="page" to the collapsed group nav link when its path is active', async () => {
      localStorage.setItem('sidebarCollapsed', 'true')
      window.history.pushState({}, '', '/hecate/tunnels')

      renderWithProviders(
        <Layout>
          <div>Test Content</div>
        </Layout>
      )

      const link = await screen.findByTitle('Hecate')
      expect(link).toHaveAttribute('aria-current', 'page')
    })

    it('omits aria-current from the collapsed group nav link when its path is not active', async () => {
      localStorage.setItem('sidebarCollapsed', 'true')
      window.history.pushState({}, '', '/domains')

      renderWithProviders(
        <Layout>
          <div>Test Content</div>
        </Layout>
      )

      const link = await screen.findByTitle('Hecate')
      expect(link).not.toHaveAttribute('aria-current')
    })

    it('adds aria-current="page" to a top-level nav link when its path is active', async () => {
      localStorage.setItem('sidebarCollapsed', 'false')
      window.history.pushState({}, '', '/proxy-hosts')

      renderWithProviders(
        <Layout>
          <div>Test Content</div>
        </Layout>
      )

      const link = await screen.findByRole('link', { name: /Proxy Hosts/ })
      expect(link).toHaveAttribute('aria-current', 'page')
    })

    it('omits aria-current from a top-level nav link when its path is not active', async () => {
      localStorage.setItem('sidebarCollapsed', 'false')
      window.history.pushState({}, '', '/domains')

      renderWithProviders(
        <Layout>
          <div>Test Content</div>
        </Layout>
      )

      const link = await screen.findByRole('link', { name: /Proxy Hosts/ })
      expect(link).not.toHaveAttribute('aria-current')
    })

    it('adds aria-current="page" to an expanded child nav link when its path is active', async () => {
      window.history.pushState({}, '', '/hecate/remote-servers')
      const user = userEvent.setup()

      renderWithProviders(
        <Layout>
          <div>Test Content</div>
        </Layout>
      )

      await user.click(await screen.findByRole('button', { name: /hecate/i }))
      const link = await screen.findByRole('link', { name: 'Sources' })
      expect(link).toHaveAttribute('aria-current', 'page')
    })

    it('omits aria-current from an expanded child nav link when its path is not active', async () => {
      window.history.pushState({}, '', '/hecate/tunnels')
      const user = userEvent.setup()

      renderWithProviders(
        <Layout>
          <div>Test Content</div>
        </Layout>
      )

      await user.click(await screen.findByRole('button', { name: /hecate/i }))
      const link = await screen.findByRole('link', { name: 'Sources' })
      expect(link).not.toHaveAttribute('aria-current')
    })

    it('adds aria-current="page" to a nested sub-item link when its path is active', async () => {
      window.history.pushState({}, '', '/tasks/import/caddyfile')
      const user = userEvent.setup()

      renderWithProviders(
        <Layout>
          <div>Test Content</div>
        </Layout>
      )

      await user.click(await screen.findByRole('button', { name: /tasks/i }))
      await user.click(await screen.findByRole('button', { name: /import/i }))
      const link = await screen.findByRole('link', { name: 'Caddyfile' })
      expect(link).toHaveAttribute('aria-current', 'page')
    })

    it('omits aria-current from a nested sub-item link when its path is not active', async () => {
      window.history.pushState({}, '', '/tasks/import/npm')
      const user = userEvent.setup()

      renderWithProviders(
        <Layout>
          <div>Test Content</div>
        </Layout>
      )

      await user.click(await screen.findByRole('button', { name: /tasks/i }))
      await user.click(await screen.findByRole('button', { name: /import/i }))
      const link = await screen.findByRole('link', { name: 'Caddyfile' })
      expect(link).not.toHaveAttribute('aria-current')
    })
  })

  describe('CrowdSec nav gating by role', () => {
    const expandCerberus = async () => {
      const user = userEvent.setup()
      await user.click(await screen.findByRole('button', { name: /cerberus/i }))
    }

    it('shows the CrowdSec security nav item for an admin', async () => {
      mockUser = { role: 'admin' }
      renderWithProviders(
        <Layout>
          <div>Test Content</div>
        </Layout>
      )

      await expandCerberus()

      const links = await screen.findAllByRole('link', { name: 'CrowdSec' })
      expect(links.some((l) => l.getAttribute('href') === '/security/crowdsec')).toBe(true)
    })

    it('hides the CrowdSec security nav item for a non-admin user', async () => {
      mockUser = { role: 'user' }
      renderWithProviders(
        <Layout>
          <div>Test Content</div>
        </Layout>
      )

      await expandCerberus()

      // Sibling Cerberus items still render for a non-admin...
      expect(await screen.findByRole('link', { name: 'Access Lists' })).toBeInTheDocument()
      // ...but the CrowdSec security config link is gone.
      const links = screen.queryAllByRole('link', { name: 'CrowdSec' })
      expect(links.some((l) => l.getAttribute('href') === '/security/crowdsec')).toBe(false)
    })
  })

  describe('admin-only nav gating by role', () => {
    const expandHecate = async () => {
      const user = userEvent.setup()
      await user.click(await screen.findByRole('button', { name: /hecate/i }))
    }
    const expandCerberus = async () => {
      const user = userEvent.setup()
      await user.click(await screen.findByRole('button', { name: /cerberus/i }))
    }

    it('shows the Hecate Agent nav child for an admin', async () => {
      mockUser = { role: 'admin' }
      renderWithProviders(
        <Layout>
          <div>Test Content</div>
        </Layout>
      )

      await expandHecate()

      const links = await screen.findAllByRole('link', { name: 'Agent' })
      expect(links.some((l) => l.getAttribute('href') === '/hecate/agent')).toBe(true)
    })

    it('hides the Hecate Agent nav child for a non-admin user', async () => {
      mockUser = { role: 'user' }
      renderWithProviders(
        <Layout>
          <div>Test Content</div>
        </Layout>
      )

      await expandHecate()

      // Sibling Hecate items still render for a non-admin...
      expect(await screen.findByRole('link', { name: 'Tunnels' })).toBeInTheDocument()
      // ...but the agent-management link is gone.
      const links = screen.queryAllByRole('link', { name: 'Agent' })
      expect(links.some((l) => l.getAttribute('href') === '/hecate/agent')).toBe(false)
    })

    it('shows the Encryption nav child for an admin', async () => {
      mockUser = { role: 'admin' }
      renderWithProviders(
        <Layout>
          <div>Test Content</div>
        </Layout>
      )

      await expandCerberus()

      const links = await screen.findAllByRole('link', { name: 'Encryption' })
      expect(links.some((l) => l.getAttribute('href') === '/security/encryption')).toBe(true)
    })

    it('hides the Encryption nav child for a non-admin user', async () => {
      mockUser = { role: 'user' }
      renderWithProviders(
        <Layout>
          <div>Test Content</div>
        </Layout>
      )

      await expandCerberus()

      // Sibling Cerberus items still render for a non-admin...
      expect(await screen.findByRole('link', { name: 'Access Lists' })).toBeInTheDocument()
      // ...but the Encryption link is gone.
      const links = screen.queryAllByRole('link', { name: 'Encryption' })
      expect(links.some((l) => l.getAttribute('href') === '/security/encryption')).toBe(false)
    })

    it('shows the commit next to a version that does not contain it', async () => {
      renderWithProviders(
        <Layout>
          <div>Test Content</div>
        </Layout>
      )

      expect(await screen.findByText('(abcdef1)')).toBeInTheDocument()
    })

    it('hides the separate commit when the version already includes it', async () => {
      const { checkHealth } = await import('../../api/health')
      vi.mocked(checkHealth).mockResolvedValueOnce({
        version: '0.46.5+dev.abcdef1',
        git_commit: 'abcdef1234567890',
      } as Awaited<ReturnType<typeof checkHealth>>)

      renderWithProviders(
        <Layout>
          <div>Test Content</div>
        </Layout>
      )

      expect(await screen.findByText('Version 0.46.5+dev.abcdef1')).toBeInTheDocument()
      expect(screen.queryByText('(abcdef1)')).not.toBeInTheDocument()
    })

    it('shows the Appearance link under Settings for any user', async () => {
      mockUser = { role: 'user' }
      const user = userEvent.setup()
      renderWithProviders(
        <Layout>
          <div>Test Content</div>
        </Layout>
      )

      const buttons = await screen.findAllByRole('button', { name: /settings/i })
      await user.click(buttons.find((b) => b.textContent?.trim().endsWith('Settings')) ?? buttons[0])

      const links = await screen.findAllByRole('link', { name: 'Appearance' })
      expect(links.some((l) => l.getAttribute('href') === '/settings/appearance')).toBe(true)
    })

    describe('Tasks -> Database nav child', () => {
      const expandTasks = async () => {
        const user = userEvent.setup()
        await user.click(await screen.findByRole('button', { name: /tasks/i }))
      }

      it('shows the Database nav child for an admin, as a plain link', async () => {
        mockUser = { role: 'admin' }
        renderWithProviders(
          <Layout>
            <div>Test Content</div>
          </Layout>
        )

        await expandTasks()

        const links = await screen.findAllByRole('link', { name: 'Database' })
        expect(links.some((l) => l.getAttribute('href') === '/tasks/database')).toBe(true)
      })

      it('hides the Database nav child for a non-admin user', async () => {
        mockUser = { role: 'user' }
        renderWithProviders(
          <Layout>
            <div>Test Content</div>
          </Layout>
        )

        await expandTasks()

        // Sibling Tasks items still render for a non-admin...
        expect(await screen.findByRole('link', { name: 'Backups' })).toBeInTheDocument()
        // ...but the Database link is gone.
        const links = screen.queryAllByRole('link', { name: 'Database' })
        expect(links.some((l) => l.getAttribute('href') === '/tasks/database')).toBe(false)
      })

      it('never requests the database status itself', async () => {
        mockUser = { role: 'admin' }
        const getSpy = vi.spyOn(client, 'get')
        renderWithProviders(
          <Layout>
            <div>Test Content</div>
          </Layout>
        )

        await expandTasks()
        await screen.findAllByRole('link', { name: 'Database' })

        expect(getSpy.mock.calls.some(([url]) => String(url).includes('/system/database'))).toBe(false)
        getSpy.mockRestore()
      })
    })
  })
})
