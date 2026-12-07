import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import * as securityApi from '../../../api/security'
import { useAuth } from '../../../hooks/useAuth'
import { ApiRateLimitCard } from '../ApiRateLimitCard'

vi.mock('../../../api/security')
vi.mock('../../../hooks/useAuth', () => ({ useAuth: vi.fn() }))

const budgetFixture = (overrides: Partial<securityApi.ApiRateLimitBudget> = {}): securityApi.ApiRateLimitBudget => ({
  enabled: true,
  requests: 100,
  window_sec: 60,
  burst: 20,
  sources: { requests: 'default', window_sec: 'setting', burst: 'environment' },
  bounds: { max_requests: 100000, max_window_sec: 86400, max_burst: 10000 },
  ...overrides,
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
      <ApiRateLimitCard />
    </QueryClientProvider>,
  )
}

/** Resolves once the budget has loaded and the inputs show it. */
const loaded = async () => {
  await screen.findByTestId('api-rate-limit-requests')
}

describe('ApiRateLimitCard', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    asAdmin()
    vi.mocked(securityApi.getApiRateLimit).mockResolvedValue(budgetFixture())
  })

  it('renders nothing for a standard user and never reads the admin-only budget', () => {
    asStandardUser()
    const { container } = renderCard()

    expect(container).toBeEmptyDOMElement()
    expect(securityApi.getApiRateLimit).not.toHaveBeenCalled()
  })

  it('shows the budget in force in each input with the source of each value', async () => {
    renderCard()
    await loaded()

    expect(screen.getByRole('heading', { name: 'Management API limit' })).toBeInTheDocument()
    expect(screen.getByTestId('api-rate-limit-requests')).toHaveValue(100)
    expect(screen.getByTestId('api-rate-limit-window')).toHaveValue(60)
    expect(screen.getByTestId('api-rate-limit-burst')).toHaveValue(20)
    expect(screen.getByTestId('api-rate-limit-requests-source')).toHaveTextContent('Default')
    expect(screen.getByTestId('api-rate-limit-window-source')).toHaveTextContent('Saved setting')
    expect(screen.getByTestId('api-rate-limit-burst-source')).toHaveTextContent('Environment')
  })

  it('gives each input its bounds and range helper', async () => {
    renderCard()
    await loaded()

    const requests = screen.getByTestId('api-rate-limit-requests')
    expect(requests).toHaveAttribute('min', '1')
    expect(requests).toHaveAttribute('max', '100000')
    expect(screen.getByTestId('api-rate-limit-window')).toHaveAttribute('max', '86400')
    expect(screen.getByTestId('api-rate-limit-burst')).toHaveAttribute('max', '10000')
    expect(screen.getByText('Allowed: 1 to 100000')).toBeInTheDocument()
  })

  it('says the budget is not applied while the rate limiting switch is off', async () => {
    vi.mocked(securityApi.getApiRateLimit).mockResolvedValue(budgetFixture({ enabled: false }))
    renderCard()
    await loaded()

    expect(
      screen.getByText('Rate limiting is off, so this limit is not applied. Turn on the switch above to apply it.'),
    ).toBeInTheDocument()
  })

  it('warns when the budget averages below one request per second', async () => {
    vi.mocked(securityApi.getApiRateLimit).mockResolvedValue(budgetFixture({ requests: 30, window_sec: 60 }))
    renderCard()
    await loaded()

    expect(screen.getByTestId('api-rate-limit-low-rate')).toHaveTextContent('below 1 request per second')
  })

  it('does not warn when the budget averages at least one request per second', async () => {
    renderCard()
    await loaded()

    expect(screen.queryByTestId('api-rate-limit-low-rate')).not.toBeInTheDocument()
  })

  it('keeps the save button disabled until a field is edited', async () => {
    renderCard()
    await loaded()

    expect(screen.getByTestId('api-rate-limit-save')).toBeDisabled()
  })

  it('saves only the edited fields as numbers and shows the budget the server returns', async () => {
    const user = userEvent.setup()
    const saved = budgetFixture({ burst: 30, sources: { requests: 'default', window_sec: 'setting', burst: 'setting' } })
    vi.mocked(securityApi.updateApiRateLimit).mockResolvedValue(saved)
    renderCard()
    await loaded()

    // The budget query refetches after the save, so the server reports the saved budget from then on.
    vi.mocked(securityApi.getApiRateLimit).mockResolvedValue(saved)
    await user.clear(screen.getByTestId('api-rate-limit-burst'))
    await user.type(screen.getByTestId('api-rate-limit-burst'), '30')
    await user.click(screen.getByTestId('api-rate-limit-save'))

    await waitFor(() => expect(securityApi.updateApiRateLimit).toHaveBeenCalledWith({ burst: 30 }))
    await waitFor(() => expect(screen.getByTestId('api-rate-limit-burst-source')).toHaveTextContent('Saved setting'))
    expect(screen.getByTestId('api-rate-limit-burst')).toHaveValue(30)
  })

  it('sends 120, 60 and 30 when all three fields are edited', async () => {
    const user = userEvent.setup()
    vi.mocked(securityApi.updateApiRateLimit).mockResolvedValue(budgetFixture({ requests: 120, burst: 30 }))
    renderCard()
    await loaded()

    for (const [testId, value] of [
      ['api-rate-limit-requests', '120'],
      ['api-rate-limit-window', '60'],
      ['api-rate-limit-burst', '30'],
    ] as const) {
      await user.clear(screen.getByTestId(testId))
      await user.type(screen.getByTestId(testId), value)
    }
    await user.click(screen.getByTestId('api-rate-limit-save'))

    await waitFor(() =>
      expect(securityApi.updateApiRateLimit).toHaveBeenCalledWith({ requests: 120, window_sec: 60, burst: 30 }),
    )
  })

  it('sends null for a field set to use its default', async () => {
    const user = userEvent.setup()
    vi.mocked(securityApi.getApiRateLimit).mockResolvedValue(
      budgetFixture({ sources: { requests: 'setting', window_sec: 'setting', burst: 'environment' } }),
    )
    vi.mocked(securityApi.updateApiRateLimit).mockResolvedValue(budgetFixture())
    renderCard()
    await loaded()

    await user.click(screen.getByRole('button', { name: 'Use default for Requests' }))
    expect(screen.getByTestId('api-rate-limit-requests')).toHaveValue(null)
    expect(screen.getByTestId('api-rate-limit-requests')).toHaveAttribute('placeholder', 'Default after save')
    await user.click(screen.getByTestId('api-rate-limit-save'))

    await waitFor(() => expect(securityApi.updateApiRateLimit).toHaveBeenCalledWith({ requests: null }))
  })

  it('disables use default for a field that already uses its default and was not edited', async () => {
    renderCard()
    await loaded()

    expect(screen.getByRole('button', { name: 'Use default for Requests' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Use default for Window (seconds)' })).toBeEnabled()
    expect(screen.getByRole('button', { name: 'Use default for Burst' })).toBeDisabled()
  })

  it('keeps use default available for an edited field that has no saved setting', async () => {
    const user = userEvent.setup()
    renderCard()
    await loaded()

    await user.clear(screen.getByTestId('api-rate-limit-requests'))
    await user.type(screen.getByTestId('api-rate-limit-requests'), '150')

    expect(screen.getByRole('button', { name: 'Use default for Requests' })).toBeEnabled()
  })

  it('does not send a value that is not a whole number and reports it on the field', async () => {
    const user = userEvent.setup()
    renderCard()
    await loaded()

    await user.clear(screen.getByTestId('api-rate-limit-requests'))
    await user.type(screen.getByTestId('api-rate-limit-requests'), '1.5')
    await user.click(screen.getByTestId('api-rate-limit-save'))

    expect(await screen.findByText('Enter a whole number.')).toBeInTheDocument()
    expect(securityApi.updateApiRateLimit).not.toHaveBeenCalled()
  })

  it('shows the backend error text for a value out of range', async () => {
    const user = userEvent.setup()
    vi.mocked(securityApi.updateApiRateLimit).mockRejectedValue(
      refusal(400, {
        error: 'requests must be between 1 and 100000',
        error_code: 'invalid_rate_limit_setting',
      }),
    )
    renderCard()
    await loaded()

    await user.clear(screen.getByTestId('api-rate-limit-requests'))
    await user.type(screen.getByTestId('api-rate-limit-requests'), '100001')
    await user.click(screen.getByTestId('api-rate-limit-save'))

    expect(await screen.findByTestId('api-rate-limit-error')).toHaveTextContent(
      'requests must be between 1 and 100000',
    )
  })

  it('shows the generic save failure when the refusal carries no message', async () => {
    const user = userEvent.setup()
    vi.mocked(securityApi.updateApiRateLimit).mockRejectedValue(new Error('network down'))
    renderCard()
    await loaded()

    await user.clear(screen.getByTestId('api-rate-limit-burst'))
    await user.type(screen.getByTestId('api-rate-limit-burst'), '5')
    await user.click(screen.getByTestId('api-rate-limit-save'))

    expect(await screen.findByTestId('api-rate-limit-error')).toHaveTextContent(
      'Failed to save the management API limit',
    )
  })

  it('shows a load error when the budget cannot be read', async () => {
    vi.mocked(securityApi.getApiRateLimit).mockRejectedValue(refusal(500, {}))
    renderCard()

    expect(await screen.findByText('Could not load the management API limit.')).toBeInTheDocument()
  })
})
