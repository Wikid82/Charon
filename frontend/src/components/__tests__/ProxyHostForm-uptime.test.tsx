import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor, fireEvent } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { type Mock } from 'vitest'

import ProxyHostForm from '../ProxyHostForm'

// Components under test read the caller's role; default to an administrator.
vi.mock('../../hooks/useAuth', () => ({
  useAuth: () => ({ user: { user_id: 1, role: 'admin' } }),
}))

vi.mock('../../api/uptime', () => ({
  syncMonitors: vi.fn(() => Promise.resolve({})),
}))

vi.mock('../../api/featureFlags', () => ({
  getFeatureFlags: vi.fn(() => Promise.resolve({})),
}))

// Minimal hook mocks used by the component
vi.mock('../../hooks/useRemoteServers', () => ({
  useRemoteServers: vi.fn(() => ({
    servers: [],
    isLoading: false,
    error: null,
    createRemoteServer: vi.fn(),
    updateRemoteServer: vi.fn(),
    deleteRemoteServer: vi.fn(),
  })),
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
  useAccessLists: vi.fn(() => ({
    data: [],
    isLoading: false,
    error: null,
  })),
}))

vi.mock('../../hooks/useProxyGroups', () => ({
  useProxyGroups: vi.fn(() => ({
    data: [],
    isLoading: false,
    error: null,
  })),
}))

vi.mock('../../hooks/useDNSDetection', () => ({
  useDetectDNSProvider: vi.fn(() => ({
    mutateAsync: vi.fn(),
    isPending: false,
    data: undefined,
    reset: vi.fn(),
  })),
}))

// stub global fetch for health endpoint
vi.stubGlobal('fetch', vi.fn(() => Promise.resolve({ json: () => Promise.resolve({ internal_ip: '127.0.0.1' }) })))

const UPTIME_FLAG = 'feature.uptime.enabled'

async function fillRequiredFields(): Promise<void> {
  await userEvent.type(screen.getByPlaceholderText('My Service'), 'My Service')
  await userEvent.type(screen.getByPlaceholderText('example.com, www.example.com'), 'example.com')
  await userEvent.type(screen.getByLabelText(/^Host$/), '127.0.0.1')
  await userEvent.clear(screen.getByLabelText(/^Port$/))
  await userEvent.type(screen.getByLabelText(/^Port$/), '8080')
}

describe('ProxyHostForm Add Uptime flow', () => {
  it('hides the uptime option and never syncs monitors when feature.uptime.enabled is false', async () => {
    const onSubmit = vi.fn(() => Promise.resolve())
    const onCancel = vi.fn()

    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    queryClient.setQueryData(['feature-flags'], { [UPTIME_FLAG]: false })

    render(
      <QueryClientProvider client={queryClient}>
        <ProxyHostForm onSubmit={onSubmit} onCancel={onCancel} />
      </QueryClientProvider>
    )

    await fillRequiredFields()

    expect(screen.queryByLabelText(/Add Uptime monitoring for this host/i)).not.toBeInTheDocument()
    expect(screen.queryByLabelText('Check Interval (seconds)')).not.toBeInTheDocument()

    await userEvent.click(screen.getByRole('button', { name: 'Save' }))

    await waitFor(() => expect(onSubmit).toHaveBeenCalled())
    const uptime = await import('../../api/uptime')
    expect(uptime.syncMonitors).not.toHaveBeenCalled()
  })

  it('shows the uptime option checked by default when feature.uptime.enabled is true', async () => {
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    queryClient.setQueryData(['feature-flags'], { [UPTIME_FLAG]: true })

    render(
      <QueryClientProvider client={queryClient}>
        <ProxyHostForm onSubmit={vi.fn(() => Promise.resolve())} onCancel={vi.fn()} />
      </QueryClientProvider>
    )

    expect(screen.getByLabelText(/Add Uptime monitoring for this host/i)).toBeChecked()
  })

  it('submits host and requests uptime sync when Add Uptime is checked', async () => {
    const onSubmit = vi.fn(() => Promise.resolve())
    const onCancel = vi.fn()

    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })

    render(
      <QueryClientProvider client={queryClient}>
        <ProxyHostForm onSubmit={onSubmit} onCancel={onCancel} />
      </QueryClientProvider>
    )

    // Fill required fields
    await userEvent.type(screen.getByPlaceholderText('My Service'), 'My Service')
    await userEvent.type(screen.getByPlaceholderText('example.com, www.example.com'), 'example.com')
    await userEvent.type(screen.getByLabelText(/^Host$/), '127.0.0.1')
    await userEvent.clear(screen.getByLabelText(/^Port$/))
    await userEvent.type(screen.getByLabelText(/^Port$/), '8080')

    // Add Uptime is enabled by default
    const addUptimeCheckbox = screen.getByLabelText(/Add Uptime monitoring for this host/i)
    expect(addUptimeCheckbox).toBeChecked()

    // Adjust uptime options — locate the container for the uptime inputs
    const uptimeCheckbox = screen.getByLabelText(/Add Uptime monitoring for this host/i)
    const uptimeContainer = uptimeCheckbox.closest('label')?.parentElement
    if (!uptimeContainer) throw new Error('Uptime container not found')

    const { within } = await import('@testing-library/react')
    const spinbuttons = within(uptimeContainer).getAllByRole('spinbutton')
    // first spinbutton is interval, second is max retries
    expect(screen.getByLabelText('Check Interval (seconds)')).toBe(spinbuttons[0])
    expect(screen.getByLabelText('Max Retries')).toBe(spinbuttons[1])
    fireEvent.change(spinbuttons[0], { target: { value: '30' } })
    fireEvent.change(spinbuttons[1], { target: { value: '2' } })

    // Submit
    const submitBtn = document.querySelector('button[type="submit"]') as HTMLButtonElement
    if (!submitBtn) throw new Error('Submit button not found')
    await userEvent.click(submitBtn)

    // wait for onSubmit to have been called
    await waitFor(() => expect(onSubmit).toHaveBeenCalled())

    // Ensure uptime API was called with provided options
    const uptime = await import('../../api/uptime')
    await waitFor(() => expect(uptime.syncMonitors).toHaveBeenCalledWith({ interval: 30, max_retries: 2 }))

    // Ensure onSubmit payload does not include temporary uptime keys
    const onSubmitMock = onSubmit as unknown as Mock
    const submittedPayload = onSubmitMock.mock.calls[0][0]
    expect(submittedPayload).not.toHaveProperty('addUptime')
    expect(submittedPayload).not.toHaveProperty('uptimeInterval')
    expect(submittedPayload).not.toHaveProperty('uptimeMaxRetries')
  })

  it('shows uptime sync fallback error toast when monitor request fails with empty string error', async () => {
    const onSubmit = vi.fn(() => Promise.resolve())
    const onCancel = vi.fn()

    const uptime = await import('../../api/uptime')
    const syncMock = uptime.syncMonitors as unknown as Mock
    syncMock.mockRejectedValueOnce('')

    const toastModule = await import('react-hot-toast')
    const errorSpy = vi.spyOn(toastModule.toast, 'error')

    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })

    render(
      <QueryClientProvider client={queryClient}>
        <ProxyHostForm onSubmit={onSubmit} onCancel={onCancel} />
      </QueryClientProvider>
    )

    await userEvent.type(screen.getByPlaceholderText('My Service'), 'My Service')
    await userEvent.type(screen.getByPlaceholderText('example.com, www.example.com'), 'example.com')
    await userEvent.type(screen.getByLabelText(/^Host$/), '127.0.0.1')
    await userEvent.clear(screen.getByLabelText(/^Port$/))
    await userEvent.type(screen.getByLabelText(/^Port$/), '8080')

    expect(screen.getByLabelText(/Add Uptime monitoring for this host/i)).toBeChecked()
    await userEvent.click(screen.getByRole('button', { name: 'Save' }))

    await waitFor(() => {
      expect(onSubmit).toHaveBeenCalled()
      expect(syncMock).toHaveBeenCalled()
      expect(errorSpy).toHaveBeenCalledWith('Failed to request uptime creation')
    })
  })
})
