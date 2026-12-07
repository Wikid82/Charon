import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import * as forwardAuthApi from '../../../api/forwardAuth'
import { useAuth } from '../../../hooks/useAuth'
import { ForwardAuthCard } from '../ForwardAuthCard'

vi.mock('../../../api/forwardAuth')
vi.mock('../../../hooks/useAuth', () => ({ useAuth: vi.fn() }))

const readyStatus = (overrides: Partial<forwardAuthApi.ForwardAuthStatus> = {}): forwardAuthApi.ForwardAuthStatus => ({
  cookie_domain: 'example.com',
  public_url: 'https://charon.example.com',
  ready: true,
  problems: [],
  protected_hosts: 3,
  ...overrides,
})

const notReadyStatus = (): forwardAuthApi.ForwardAuthStatus =>
  readyStatus({
    cookie_domain: '',
    public_url: '',
    ready: false,
    problems: [
      { code: 'cookie_domain_missing', message: 'server text' },
      { code: 'public_url_missing', message: 'server text' },
    ],
    protected_hosts: 0,
  })

/** An HTTP refusal the way the shared client surfaces it: an AxiosError-shaped error with a response. */
const refusal = (status: number, data: Record<string, unknown>) =>
  Object.assign(new Error(`Request failed with status code ${status}`), {
    isAxiosError: true,
    response: { status, data },
  })

const asAdmin = () => vi.mocked(useAuth).mockReturnValue({ user: { role: 'admin' } } as unknown as ReturnType<typeof useAuth>)
const asStandardUser = () =>
  vi.mocked(useAuth).mockReturnValue({ user: { role: 'user' } } as unknown as ReturnType<typeof useAuth>)

const renderCard = () => {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } })
  return render(
    <QueryClientProvider client={queryClient}>
      <ForwardAuthCard />
    </QueryClientProvider>,
  )
}

describe('ForwardAuthCard', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    asAdmin()
  })

  it('renders nothing for a standard user and never reads the admin-only settings', () => {
    asStandardUser()
    const { container } = renderCard()

    expect(container).toBeEmptyDOMElement()
    expect(forwardAuthApi.getForwardAuthStatus).not.toHaveBeenCalled()
  })

  it('shows the ready state, the protected host count and the public URL', async () => {
    vi.mocked(forwardAuthApi.getForwardAuthStatus).mockResolvedValue(readyStatus())
    renderCard()

    expect(await screen.findByText('Ready')).toBeInTheDocument()
    expect(screen.getByText('Protected hosts: 3')).toBeInTheDocument()
    expect(screen.getByText('Public URL: https://charon.example.com')).toBeInTheDocument()
    expect(screen.queryByText('Needed before hosts can require sign-in')).not.toBeInTheDocument()
    expect(screen.getByLabelText('Cookie domain')).toHaveValue('example.com')
  })

  it('lists each readiness problem with its translated message', async () => {
    vi.mocked(forwardAuthApi.getForwardAuthStatus).mockResolvedValue(notReadyStatus())
    renderCard()

    expect(await screen.findByText('Not ready')).toBeInTheDocument()
    expect(screen.getByText('Needed before hosts can require sign-in')).toBeInTheDocument()
    expect(
      screen.getByText('Set a cookie domain, the parent domain that Charon and your apps share.'),
    ).toBeInTheDocument()
    expect(
      screen.getByText('Set the public URL of Charon in System Settings. Visitors are sent there to sign in.'),
    ).toBeInTheDocument()
    expect(screen.queryByText('server text')).not.toBeInTheDocument()
  })

  it('shows the server message for a readiness code the client does not translate', async () => {
    vi.mocked(forwardAuthApi.getForwardAuthStatus).mockResolvedValue(
      readyStatus({ ready: false, problems: [{ code: 'future_code' as never, message: 'Server says no.' }] }),
    )
    renderCard()

    expect(await screen.findByText('Server says no.')).toBeInTheDocument()
  })

  it('saves the cookie domain and reports success', async () => {
    const user = userEvent.setup()
    vi.mocked(forwardAuthApi.getForwardAuthStatus).mockResolvedValue(notReadyStatus())
    vi.mocked(forwardAuthApi.setForwardAuthCookieDomain).mockResolvedValue(readyStatus())
    renderCard()

    const field = await screen.findByLabelText('Cookie domain')
    await user.type(field, 'example.com')
    await user.click(screen.getByRole('button', { name: 'Save cookie domain' }))

    await waitFor(() => expect(forwardAuthApi.setForwardAuthCookieDomain).toHaveBeenCalledWith('example.com'))
    expect(await screen.findByRole('status')).toHaveTextContent('Cookie domain saved.')
  })

  it('surfaces an invalid cookie domain refusal', async () => {
    const user = userEvent.setup()
    vi.mocked(forwardAuthApi.getForwardAuthStatus).mockResolvedValue(notReadyStatus())
    vi.mocked(forwardAuthApi.setForwardAuthCookieDomain).mockRejectedValue(
      refusal(400, { error_code: 'invalid_cookie_domain' }),
    )
    renderCard()

    await user.type(await screen.findByLabelText('Cookie domain'), 'not a domain')
    await user.click(screen.getByRole('button', { name: 'Save cookie domain' }))

    expect(
      await screen.findByText('That cookie domain is not valid. Use a plain domain name such as example.com.'),
    ).toBeInTheDocument()
  })

  it('names the proxy hosts that block a cookie domain change', async () => {
    const user = userEvent.setup()
    vi.mocked(forwardAuthApi.getForwardAuthStatus).mockResolvedValue(readyStatus())
    vi.mocked(forwardAuthApi.setForwardAuthCookieDomain).mockRejectedValue(
      refusal(409, {
        error_code: 'forward_auth_domain_mismatch',
        hosts: [{ uuid: 'a', name: 'wiki.other.org' }],
      }),
    )
    renderCard()

    await user.clear(await screen.findByLabelText('Cookie domain'))
    await user.type(screen.getByLabelText('Cookie domain'), 'example.org')
    await user.click(screen.getByRole('button', { name: 'Save cookie domain' }))

    expect(await screen.findByText(/not under the cookie domain: wiki\.other\.org/)).toBeInTheDocument()
    expect(screen.getByTestId('forward-auth-mismatch-hosts')).toHaveTextContent('wiki.other.org')
  })

  it('shows the generic save failure for an unrecognised error', async () => {
    const user = userEvent.setup()
    vi.mocked(forwardAuthApi.getForwardAuthStatus).mockResolvedValue(readyStatus())
    vi.mocked(forwardAuthApi.setForwardAuthCookieDomain).mockRejectedValue(new Error('boom'))
    renderCard()

    await user.type(await screen.findByLabelText('Cookie domain'), 'x')
    await user.click(screen.getByRole('button', { name: 'Save cookie domain' }))

    expect(await screen.findByText('The cookie domain could not be saved.')).toBeInTheDocument()
  })

  it('shows a load error when the settings cannot be read', async () => {
    vi.mocked(forwardAuthApi.getForwardAuthStatus).mockRejectedValue(new Error('down'))
    renderCard()

    expect(await screen.findByText('The sign-in gateway settings could not be loaded.')).toBeInTheDocument()
  })
})
