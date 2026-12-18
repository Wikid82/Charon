import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, it, expect, vi, beforeEach } from 'vitest'

import * as notificationsApi from '../../api/notifications'
import { renderWithQueryClient } from '../../test-utils/renderWithQueryClient'
import { toast } from '../../utils/toast'
import Notifications from '../Notifications'

import type { NotificationProvider } from '../../api/notifications'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string) => key,
  }),
}))

vi.mock('../../api/notifications', () => ({
  getProviders: vi.fn(),
  createProvider: vi.fn(),
  updateProvider: vi.fn(),
  deleteProvider: vi.fn(),
  testProvider: vi.fn(),
  getTemplates: vi.fn(),
  previewProvider: vi.fn(),
  getExternalTemplates: vi.fn(),
  previewExternalTemplate: vi.fn(),
  createExternalTemplate: vi.fn(),
  updateExternalTemplate: vi.fn(),
  deleteExternalTemplate: vi.fn(),
  provisionWebPush: vi.fn(),
  getWebPushVapidPublicKey: vi.fn(),
  subscribeWebPush: vi.fn(),
  listWebPushSubscriptions: vi.fn(),
  unsubscribeWebPush: vi.fn(),
}))

vi.mock('../../utils/toast', () => ({
  toast: {
    success: vi.fn(),
    error: vi.fn(),
  },
}))

const mockUseAuth = vi.fn()
vi.mock('../../hooks/useAuth', () => ({
  useAuth: () => mockUseAuth(),
}))

const storedPinglet: NotificationProvider = {
  id: 'provider-pinglet',
  name: 'Pinglet Alerts',
  type: 'pinglet',
  url: 'https://pinglet.dev/acme/alerts',
  has_url: true,
  has_token: true,
  pinglet: { namespace: 'acme', topic: 'alerts', base_url: '', priority: 'urgent', level: 'warning' },
  template: 'minimal',
  enabled: true,
  notify_proxy_hosts: true,
  notify_remote_servers: true,
  notify_domains: true,
  notify_certs: true,
  notify_uptime: true,
  notify_security_waf_blocks: false,
  notify_security_acl_denies: false,
  notify_security_rate_limit_hits: false,
  notify_security_crowdsec_decisions: false,
  created_at: '2024-01-01T00:00:00Z',
}

const setupMocks = (providers: NotificationProvider[] = []) => {
  vi.mocked(notificationsApi.getProviders).mockResolvedValue(providers)
  vi.mocked(notificationsApi.getTemplates).mockResolvedValue([])
  vi.mocked(notificationsApi.getExternalTemplates).mockResolvedValue([])
  vi.mocked(notificationsApi.createProvider).mockResolvedValue(storedPinglet)
  vi.mocked(notificationsApi.updateProvider).mockResolvedValue(storedPinglet)
  vi.mocked(notificationsApi.previewProvider).mockResolvedValue({ rendered: '{"message":"x"}' })
  vi.mocked(notificationsApi.listWebPushSubscriptions).mockResolvedValue([])
  mockUseAuth.mockReturnValue({ user: { id: 'u1', username: 'admin', role: 'admin' } })
}

const fillCreateForm = async (user: ReturnType<typeof userEvent.setup>) => {
  await user.click(await screen.findByTestId('add-provider-btn'))
  await user.type(screen.getByTestId('provider-name'), 'Pinglet Alerts')
  await user.selectOptions(screen.getByTestId('provider-type'), 'pinglet')
  await user.type(screen.getByTestId('provider-pinglet-namespace'), 'acme')
  await user.type(screen.getByTestId('provider-pinglet-topic'), 'alerts')
  await user.type(screen.getByTestId('provider-gotify-token'), 'pinglet_secret')
}

const openEditForStoredPinglet = async (user: ReturnType<typeof userEvent.setup>) => {
  const row = await screen.findByTestId('provider-row-provider-pinglet')
  await user.click(within(row).getByRole('button', { name: 'common.edit' }))
}

let user: ReturnType<typeof userEvent.setup>

describe('Notifications page with a Pinglet provider', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    setupMocks()
    user = userEvent.setup({ delay: null })
  })

  it('offers Pinglet in the type select and hides the generic URL field for it', async () => {
    renderWithQueryClient(<Notifications />)

    await user.click(await screen.findByTestId('add-provider-btn'))
    const typeSelect = screen.getByTestId('provider-type') as HTMLSelectElement
    expect(Array.from(typeSelect.options).map((option) => option.value)).toContain('pinglet')

    await user.selectOptions(typeSelect, 'pinglet')
    expect(screen.queryByTestId('provider-url')).not.toBeInTheDocument()
    expect(screen.getByTestId('provider-pinglet-namespace')).toBeInTheDocument()
    expect(screen.getByTestId('provider-config')).toBeInTheDocument()
  })

  it('switches the template presets to Pinglet-shaped toJSON templates', async () => {
    renderWithQueryClient(<Notifications />)

    await user.click(await screen.findByTestId('add-provider-btn'))
    await user.selectOptions(screen.getByTestId('provider-type'), 'pinglet')
    await user.click(screen.getByRole('button', { name: 'notificationProviders.minimalTemplate' }))

    expect(screen.getByTestId('provider-config')).toHaveValue(
      '{"message": {{toJSON .Message}}, "title": {{toJSON .Title}}}',
    )
    expect(screen.queryByTestId('provider-pinglet-detailed-warning')).not.toBeInTheDocument()
  })

  it('shows the Detailed Pro warning when the Detailed preset is chosen', async () => {
    renderWithQueryClient(<Notifications />)

    await user.click(await screen.findByTestId('add-provider-btn'))
    await user.selectOptions(screen.getByTestId('provider-type'), 'pinglet')
    await user.click(screen.getByRole('button', { name: 'notificationProviders.detailedTemplate' }))

    expect(screen.getByTestId('provider-pinglet-detailed-warning')).toHaveTextContent('notificationProviders.pingletDetailedProWarning')
    expect((screen.getByTestId('provider-config') as HTMLTextAreaElement).value).toContain('"data": {')
  })

  it('submits the typed pinglet object and token without a URL', async () => {
    renderWithQueryClient(<Notifications />)
    await fillCreateForm(user)

    await user.click(screen.getByTestId('provider-save-btn'))

    await waitFor(() => expect(notificationsApi.createProvider).toHaveBeenCalledTimes(1))
    const payload = vi.mocked(notificationsApi.createProvider).mock.calls[0][0]
    expect(payload.type).toBe('pinglet')
    expect(payload.token).toBe('pinglet_secret')
    expect(payload.pinglet).toMatchObject({ namespace: 'acme', topic: 'alerts' })
    expect(payload.url).toBeFalsy()
    expect(payload.gotify_token).toBeUndefined()
  })

  it('blocks submit with an inline error for an invalid topic', async () => {
    renderWithQueryClient(<Notifications />)
    await fillCreateForm(user)
    await user.clear(screen.getByTestId('provider-pinglet-topic'))
    await user.type(screen.getByTestId('provider-pinglet-topic'), 'Bad Topic')

    await user.click(screen.getByTestId('provider-save-btn'))

    expect(screen.getByTestId('provider-pinglet-topic-error')).toHaveTextContent('notificationProviders.pingletTopicInvalid')
    expect(notificationsApi.createProvider).not.toHaveBeenCalled()
  })

  it('shows the server validation message in a toast when a save is rejected', async () => {
    vi.mocked(notificationsApi.createProvider).mockRejectedValue(
      Object.assign(new Error('Topic must be 1-32 characters'), { isAxiosError: true }),
    )
    renderWithQueryClient(<Notifications />)
    await fillCreateForm(user)

    await user.click(screen.getByTestId('provider-save-btn'))

    await waitFor(() => expect(toast.error).toHaveBeenCalledWith('Topic must be 1-32 characters'))
  })

  it('opens an existing provider with its settings pre-filled and the key left blank', async () => {
    vi.mocked(notificationsApi.getProviders).mockResolvedValue([storedPinglet])
    renderWithQueryClient(<Notifications />)

    await openEditForStoredPinglet(user)

    expect(screen.getByTestId('provider-pinglet-namespace')).toHaveValue('acme')
    expect(screen.getByTestId('provider-pinglet-topic')).toHaveValue('alerts')
    expect(screen.getByTestId('provider-gotify-token')).toHaveValue('')
    expect(screen.getByTestId('gotify-token-stored-indicator')).toBeInTheDocument()
    expect(screen.getByTestId('provider-pinglet-priority')).toHaveValue('urgent')
    expect(screen.getByTestId('provider-pinglet-level')).toHaveValue('warning')
  })

  it('updates without sending a token when the stored key is kept', async () => {
    vi.mocked(notificationsApi.getProviders).mockResolvedValue([storedPinglet])
    renderWithQueryClient(<Notifications />)
    await openEditForStoredPinglet(user)

    await user.clear(screen.getByTestId('provider-pinglet-topic'))
    await user.type(screen.getByTestId('provider-pinglet-topic'), 'new-alerts')
    await user.click(screen.getByTestId('provider-save-btn'))

    await waitFor(() => expect(notificationsApi.updateProvider).toHaveBeenCalledTimes(1))
    const [id, payload] = vi.mocked(notificationsApi.updateProvider).mock.calls[0]
    expect(id).toBe('provider-pinglet')
    expect(payload.token).toBeUndefined()
    expect(payload.pinglet).toMatchObject({ topic: 'new-alerts' })
  })

  it('asks for the API key again before saving a changed server host', async () => {
    vi.mocked(notificationsApi.getProviders).mockResolvedValue([storedPinglet])
    renderWithQueryClient(<Notifications />)
    await openEditForStoredPinglet(user)

    await user.type(screen.getByTestId('provider-pinglet-base-url'), 'https://self.example.com')
    await user.click(screen.getByTestId('provider-save-btn'))

    expect(screen.getByTestId('provider-gotify-token-error')).toHaveTextContent('notificationProviders.pingletApiKeyReenterError')
    expect(notificationsApi.updateProvider).not.toHaveBeenCalled()
  })

  it('previews with the form pinglet settings in the request', async () => {
    renderWithQueryClient(<Notifications />)
    await fillCreateForm(user)
    await user.selectOptions(screen.getByTestId('provider-pinglet-priority'), 'silent')

    await user.click(screen.getByTestId('provider-preview-btn'))

    await waitFor(() => expect(notificationsApi.previewProvider).toHaveBeenCalledTimes(1))
    const [previewed] = vi.mocked(notificationsApi.previewProvider).mock.calls[0]
    expect(previewed.type).toBe('pinglet')
    expect(previewed.pinglet).toMatchObject({ namespace: 'acme', topic: 'alerts', priority: 'silent' })
  })

  it('clears the API key field when switching from Pinglet to Discord', async () => {
    renderWithQueryClient(<Notifications />)
    await fillCreateForm(user)

    await user.selectOptions(screen.getByTestId('provider-type'), 'discord')

    expect(screen.queryByTestId('provider-pinglet-namespace')).not.toBeInTheDocument()
    expect(screen.getByTestId('provider-url')).toBeInTheDocument()
    expect(screen.queryByTestId('provider-gotify-token')).not.toBeInTheDocument()
  })
})
