import { screen, waitFor, within } from '@testing-library/react'
import { describe, it, expect, vi, beforeEach } from 'vitest'

import { renderWithQueryClient } from '../../test-utils/renderWithQueryClient'
import Uptime from '../Uptime'

import type { IconView } from '../../api/hostIconTypes'
import type { MonitorSummary } from '../../api/uptime'

vi.mock('../../hooks/useAuth', () => ({
  useAuth: () => ({ user: { user_id: 1, role: 'admin' } }),
}))

vi.mock('react-hot-toast', () => ({
  toast: { success: vi.fn(), error: vi.fn(), loading: vi.fn(), dismiss: vi.fn() },
}))

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string) => key,
  }),
}))

vi.mock('../../api/uptime', () => ({
  getMonitors: vi.fn(),
  getMonitorsSummary: vi.fn(),
  getUptimeHealth: vi.fn(),
  getMonitorHistory: vi.fn(),
  updateMonitor: vi.fn(),
  deleteMonitor: vi.fn(),
  checkMonitor: vi.fn(),
  createMonitor: vi.fn(),
  syncMonitors: vi.fn(),
}))

const baseMonitor: MonitorSummary = {
  id: 'monitor-icon',
  name: 'API Server',
  type: 'http',
  url: 'https://api.example.com',
  interval: 60,
  enabled: true,
  status: 'up',
  latency: 42,
  last_check: new Date().toISOString(),
  proxy_host_id: 1,
  remote_server_id: null,
  uptime_24h: null,
  recent_beats: [],
  max_retries: 3,
}

const renderMonitor = async (monitor: MonitorSummary) => {
  const { getMonitorsSummary } = await import('../../api/uptime')
  vi.mocked(getMonitorsSummary).mockResolvedValue([monitor])
  renderWithQueryClient(<Uptime />)
  await screen.findByRole('heading', { name: monitor.name })
}

describe('Uptime monitor card icon', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it.each<[string, IconView, string]>([
    ['selfhst', { source: 'selfhst', url: '/api/v1/auth/host-icons/a1?v=1' }, '/api/v1/auth/host-icons/a1?v=1'],
    ['upload', { source: 'upload', url: '/api/v1/auth/host-icons/b2?v=2' }, '/api/v1/auth/host-icons/b2?v=2'],
  ])('shows a %s image icon before the name in the header row', async (_label, icon, src) => {
    await renderMonitor({ ...baseMonitor, icon })

    const group = screen.getByTestId('monitor-name-with-icon')
    expect(within(group).getByTestId('host-icon-image')).toHaveAttribute('src', src)
    expect(group).toHaveClass('flex', 'items-center', 'gap-2', 'flex-1', 'min-w-0')
    const heading = within(group).getByRole('heading', { name: 'API Server' })
    expect(heading).toHaveClass('min-w-0', 'truncate')
    expect(heading).not.toHaveClass('flex-1')
    expect(heading).toHaveAttribute('title', 'API Server')
  })

  it('shows an emoji icon as text before the name', async () => {
    await renderMonitor({ ...baseMonitor, icon: { source: 'emoji', emoji: '🚀' } })

    const group = screen.getByTestId('monitor-name-with-icon')
    expect(within(group).getByText('🚀')).toBeInTheDocument()
    expect(within(group).getByRole('heading', { name: 'API Server' })).toBeInTheDocument()
  })

  it('shows a Lucide icon in its colours once the glyph module loads', async () => {
    await renderMonitor({
      ...baseMonitor,
      icon: { source: 'lucide', lucide_name: 'gift', fg_color: '#ffffff', bg_color: '#7c3aed' },
    })

    const group = screen.getByTestId('monitor-name-with-icon')
    await waitFor(() => {
      expect(within(group).getByTestId('host-icon-box')).toHaveStyle({ backgroundColor: '#7c3aed', color: '#ffffff' })
    })
  })

  it('keeps the card unchanged when the monitor has no icon', async () => {
    await renderMonitor({ ...baseMonitor, icon: null })

    expect(screen.queryByTestId('monitor-name-with-icon')).not.toBeInTheDocument()
    expect(screen.queryByTestId('host-icon-image')).not.toBeInTheDocument()
    const heading = screen.getByRole('heading', { name: 'API Server' })
    expect(heading).toHaveClass('flex-1', 'min-w-0', 'truncate')
    expect(heading).not.toHaveAttribute('title')
  })

  it('treats an absent icon field the same as null', async () => {
    await renderMonitor({ ...baseMonitor })

    expect(screen.queryByTestId('monitor-name-with-icon')).not.toBeInTheDocument()
    expect(screen.getByRole('heading', { name: 'API Server' })).toHaveClass('flex-1')
  })

  it('keeps the status badge in the right-hand cluster when an icon is shown', async () => {
    await renderMonitor({ ...baseMonitor, icon: { source: 'emoji', emoji: '🚀' } })

    expect(screen.getByTestId('monitor-name-with-icon')).not.toContainElement(screen.getByTestId('status-badge'))
    expect(screen.getByTestId('status-badge')).toBeInTheDocument()
  })
})
