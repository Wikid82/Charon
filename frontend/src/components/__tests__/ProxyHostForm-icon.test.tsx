import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { AxiosError, type AxiosResponse } from 'axios'
import { toast } from 'react-hot-toast'
import { describe, it, expect, vi, beforeEach } from 'vitest'

import * as hostIconsApi from '../../api/hostIcons'
import ProxyHostForm from '../ProxyHostForm'

import type { ProxyHost } from '../../api/proxyHosts'

vi.mock('../../hooks/useAuth', () => ({
  useAuth: () => ({ user: { user_id: 1, role: 'admin' } }),
}))

vi.mock('../../api/uptime', () => ({
  syncMonitors: vi.fn(() => Promise.resolve({})),
}))

vi.mock('../../api/featureFlags', () => ({
  getFeatureFlags: vi.fn(() => Promise.resolve({})),
}))

vi.mock('../../api/hostIcons', () => ({
  getHostIcon: vi.fn(() => Promise.resolve(null)),
  searchIconLibrary: vi.fn(() => Promise.resolve({ icons: [], attribution: { text: '', license: 'CC BY 4.0', url: 'https://selfh.st/icons/' } })),
  setHostIcon: vi.fn(),
  uploadHostIcon: vi.fn(),
  deleteHostIcon: vi.fn(),
}))

vi.mock('react-hot-toast', () => ({
  toast: { error: vi.fn(), success: vi.fn() },
}))

vi.mock('../../hooks/useRemoteServers', () => ({
  useRemoteServers: vi.fn(() => ({ servers: [], isLoading: false, error: null })),
}))

vi.mock('../../hooks/useDocker', () => ({
  useDocker: vi.fn(() => ({ containers: [], isLoading: false, error: null, refetch: vi.fn() })),
}))

vi.mock('../../hooks/useDomains', () => ({
  useDomains: vi.fn(() => ({ domains: [], createDomain: vi.fn().mockResolvedValue({}), isLoading: false, error: null })),
}))

vi.mock('../../hooks/useCertificates', () => ({
  useCertificates: vi.fn(() => ({ certificates: [], isLoading: false, error: null })),
}))

vi.mock('../../hooks/useSecurityHeaders', () => ({
  useSecurityHeaderProfiles: vi.fn(() => ({ data: [], isLoading: false, error: null })),
}))

vi.mock('../../hooks/useAccessLists', () => ({
  useAccessLists: vi.fn(() => ({ data: [], isLoading: false, error: null })),
}))

vi.mock('../../hooks/useProxyGroups', () => ({
  useProxyGroups: vi.fn(() => ({ data: [], isLoading: false, error: null })),
}))

vi.mock('../../hooks/useDNSDetection', () => ({
  useDetectDNSProvider: vi.fn(() => ({ mutateAsync: vi.fn(), isPending: false, data: undefined, reset: vi.fn() })),
}))

vi.stubGlobal('fetch', vi.fn(() => Promise.resolve({ json: () => Promise.resolve({ internal_ip: '127.0.0.1' }) })))

const api = vi.mocked(hostIconsApi)
const savedHost = { uuid: 'saved-uuid', name: 'Saved' } as ProxyHost

function serverError(message: string): AxiosError {
  const response = { status: 400, data: { error: message } } as AxiosResponse
  return new AxiosError(message, 'ERR_BAD_REQUEST', undefined, undefined, response)
}

function renderForm(props: { host?: ProxyHost; onSubmit: (data: Partial<ProxyHost>) => Promise<Pick<ProxyHost, 'uuid'> | void>; onCancel?: () => void }) {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={queryClient}>
      <ProxyHostForm host={props.host} onSubmit={props.onSubmit} onCancel={props.onCancel ?? vi.fn()} />
    </QueryClientProvider>
  )
}

/** The icon picker's dialog. The host form is also a dialog, so it is found by its title. */
async function findPickerDialog(): Promise<HTMLElement> {
  return screen.findByRole('dialog', { name: /choose an icon/i })
}

/** Stages an emoji through the picker so the next save carries an icon choice. */
async function stageEmoji(user: ReturnType<typeof userEvent.setup>, emoji: string) {
  await user.click(screen.getByRole('button', { name: /change icon/i }))
  const dialog = await findPickerDialog()
  await user.click(within(dialog).getByRole('tab', { name: 'Emoji' }))
  await user.type(within(dialog).getByRole('textbox', { name: 'Emoji' }), emoji)
  await user.click(within(dialog).getByRole('button', { name: 'Use this icon' }))
  await waitFor(() => expect(screen.queryByRole('tab', { name: 'Emoji' })).not.toBeInTheDocument())
}

async function saveForm(user: ReturnType<typeof userEvent.setup>, name: string) {
  const nameInput = screen.getByLabelText(/^name/i)
  await user.clear(nameInput)
  await user.type(nameInput, name)
  await user.type(screen.getByPlaceholderText('example.com, www.example.com'), 'icon.example.test')
  await user.type(screen.getByLabelText(/^Host$/), '127.0.0.1')
  await user.clear(screen.getByLabelText(/^Port$/))
  await user.type(screen.getByLabelText(/^Port$/), '8080')
  await user.click(screen.getByRole('button', { name: /^save$/i }))
}

describe('ProxyHostForm icon submit chain', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('saves a new host first, then sets the staged icon on the UUID the create returned', async () => {
    const user = userEvent.setup()
    const onSubmit = vi.fn(() => Promise.resolve({ uuid: 'new-uuid' }))
    const onCancel = vi.fn()
    api.setHostIcon.mockResolvedValue({ host_uuid: 'new-uuid', icon: { source: 'emoji', emoji: '🎁' }, updated_at: '' })
    renderForm({ onSubmit, onCancel })

    await stageEmoji(user, '🎁')
    await saveForm(user, 'New host')

    await waitFor(() => expect(onCancel).toHaveBeenCalled())
    expect(onSubmit).toHaveBeenCalledTimes(1)
    expect(api.setHostIcon).toHaveBeenCalledWith('new-uuid', { source: 'emoji', emoji: '🎁' })
    expect(onSubmit.mock.invocationCallOrder[0]).toBeLessThan(api.setHostIcon.mock.invocationCallOrder[0])
  })

  it('sets the staged icon on an edited host using its existing UUID', async () => {
    const user = userEvent.setup()
    const onSubmit = vi.fn(() => Promise.resolve(savedHost))
    api.setHostIcon.mockResolvedValue({ host_uuid: 'saved-uuid', icon: { source: 'emoji', emoji: '🎁' }, updated_at: '' })
    renderForm({ host: { ...savedHost, domain_names: 'icon.example.test', forward_host: '127.0.0.1', forward_port: 8080, forward_scheme: 'http' } as ProxyHost, onSubmit })

    await stageEmoji(user, '🎁')
    await user.click(screen.getByRole('button', { name: /^save$/i }))

    await waitFor(() => expect(api.setHostIcon).toHaveBeenCalledWith('saved-uuid', { source: 'emoji', emoji: '🎁' }))
  })

  it('keeps the form open with the icon staged when the icon call fails after the host save', async () => {
    const user = userEvent.setup()
    const onSubmit = vi.fn(() => Promise.resolve({ uuid: 'new-uuid' }))
    const onCancel = vi.fn()
    api.setHostIcon.mockRejectedValue(serverError('Choose a single emoji'))
    renderForm({ onSubmit, onCancel })

    await stageEmoji(user, '🎁')
    await saveForm(user, 'Kept host')

    await waitFor(() => expect(toast.error).toHaveBeenCalledWith(expect.stringContaining('Choose a single emoji')))
    expect(onCancel).not.toHaveBeenCalled()
    expect(screen.getByRole('button', { name: /^save$/i })).toBeEnabled()
  })

  it('retries only the icon on the next save, without creating the host again', async () => {
    const user = userEvent.setup()
    const onSubmit = vi.fn(() => Promise.resolve({ uuid: 'new-uuid' }))
    const onCancel = vi.fn()
    api.setHostIcon
      .mockRejectedValueOnce(serverError('Icon service unavailable'))
      .mockResolvedValueOnce({ host_uuid: 'new-uuid', icon: { source: 'emoji', emoji: '🎁' }, updated_at: '' })
    renderForm({ onSubmit, onCancel })

    await stageEmoji(user, '🎁')
    await saveForm(user, 'Retried host')
    await waitFor(() => expect(toast.error).toHaveBeenCalled())

    await user.click(screen.getByRole('button', { name: /^save$/i }))

    await waitFor(() => expect(onCancel).toHaveBeenCalled())
    expect(onSubmit).toHaveBeenCalledTimes(1)
    expect(api.setHostIcon).toHaveBeenCalledTimes(2)
    expect(api.setHostIcon).toHaveBeenLastCalledWith('new-uuid', { source: 'emoji', emoji: '🎁' })
  })

  it('shows a note on create while the icon retry is pending, and does not re-send the host', async () => {
    const user = userEvent.setup()
    const onSubmit = vi.fn(() => Promise.resolve({ uuid: 'new-uuid' }))
    api.setHostIcon
      .mockRejectedValueOnce(serverError('Icon service unavailable'))
      .mockResolvedValueOnce({ host_uuid: 'new-uuid', icon: { source: 'emoji', emoji: '🎁' }, updated_at: '' })
    renderForm({ onSubmit })

    expect(screen.queryByText('Host saved. Save retries only the icon.')).not.toBeInTheDocument()

    await stageEmoji(user, '🎁')
    await saveForm(user, 'Note host')
    await waitFor(() => expect(toast.error).toHaveBeenCalled())

    expect(screen.getByRole('status')).toHaveTextContent('Host saved. Save retries only the icon.')

    await user.click(screen.getByRole('button', { name: /^save$/i }))
    await waitFor(() => expect(api.setHostIcon).toHaveBeenCalledTimes(2))
    expect(onSubmit).toHaveBeenCalledTimes(1)
  })

  it('sends host-field edits made during an icon retry on edit, so they are not dropped', async () => {
    const user = userEvent.setup()
    const onSubmit = vi.fn((_data: Partial<ProxyHost>) => Promise.resolve(savedHost))
    const onCancel = vi.fn()
    api.setHostIcon
      .mockRejectedValueOnce(serverError('Icon service unavailable'))
      .mockResolvedValueOnce({ host_uuid: 'saved-uuid', icon: { source: 'emoji', emoji: '🎁' }, updated_at: '' })
    renderForm({ host: { ...savedHost, domain_names: 'icon.example.test', forward_host: '127.0.0.1', forward_port: 8080, forward_scheme: 'http' } as ProxyHost, onSubmit, onCancel })

    await stageEmoji(user, '🎁')
    await user.click(screen.getByRole('button', { name: /^save$/i }))
    await waitFor(() => expect(toast.error).toHaveBeenCalled())
    expect(screen.queryByRole('status')).not.toBeInTheDocument()

    const nameInput = screen.getByLabelText(/^name/i)
    await user.clear(nameInput)
    await user.type(nameInput, 'Renamed during retry')
    await user.click(screen.getByRole('button', { name: /^save$/i }))

    await waitFor(() => expect(onCancel).toHaveBeenCalled())
    expect(onSubmit).toHaveBeenCalledTimes(2)
    expect(onSubmit.mock.calls[1][0]).toMatchObject({ name: 'Renamed during retry' })
    expect(api.setHostIcon).toHaveBeenCalledTimes(2)
    expect(api.setHostIcon).toHaveBeenLastCalledWith('saved-uuid', { source: 'emoji', emoji: '🎁' })
  })

  it('removes an existing icon on edit when the choice is removal', async () => {
    const user = userEvent.setup()
    const onSubmit = vi.fn(() => Promise.resolve(savedHost))
    api.getHostIcon.mockResolvedValue({ host_uuid: 'saved-uuid', icon: { source: 'emoji', emoji: '🎁' }, updated_at: '' })
    api.deleteHostIcon.mockResolvedValue(undefined)
    renderForm({ host: { ...savedHost, domain_names: 'icon.example.test', forward_host: '127.0.0.1', forward_port: 8080, forward_scheme: 'http' } as ProxyHost, onSubmit })

    await user.click(screen.getByRole('button', { name: /change icon/i }))
    const dialog = await findPickerDialog()
    await user.click(within(dialog).getByRole('button', { name: /remove icon/i }))
    await user.click(screen.getByRole('button', { name: /^save$/i }))

    await waitFor(() => expect(api.deleteHostIcon).toHaveBeenCalledWith('saved-uuid'))
  })

  it('does not call the icon API on create when the only choice is removal', async () => {
    const user = userEvent.setup()
    const onSubmit = vi.fn(() => Promise.resolve({ uuid: 'new-uuid' }))
    const onCancel = vi.fn()
    renderForm({ onSubmit, onCancel })

    await stageEmoji(user, '🎁')
    await user.click(screen.getByRole('button', { name: /change icon/i }))
    const dialog = await findPickerDialog()
    await user.click(within(dialog).getByRole('button', { name: /remove icon/i }))
    await saveForm(user, 'No icon host')

    await waitFor(() => expect(onCancel).toHaveBeenCalled())
    expect(api.deleteHostIcon).not.toHaveBeenCalled()
    expect(api.setHostIcon).not.toHaveBeenCalled()
  })

  it('makes no icon call when nothing was staged', async () => {
    const user = userEvent.setup()
    const onSubmit = vi.fn(() => Promise.resolve({ uuid: 'new-uuid' }))
    const onCancel = vi.fn()
    renderForm({ onSubmit, onCancel })

    await saveForm(user, 'Plain host')

    await waitFor(() => expect(onCancel).toHaveBeenCalled())
    expect(api.setHostIcon).not.toHaveBeenCalled()
    expect(api.uploadHostIcon).not.toHaveBeenCalled()
    expect(api.deleteHostIcon).not.toHaveBeenCalled()
  })
})
