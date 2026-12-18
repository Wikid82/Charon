import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useForm } from 'react-hook-form'
import { describe, it, expect, vi } from 'vitest'

import { PingletProviderFields } from '../PingletProviderFields'
import { EMPTY_PINGLET_SETTINGS } from '../pingletSettings'

import type { NotificationProvider } from '../../../api/notifications'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string) => key,
  }),
}))

type FormValues = Partial<NotificationProvider>

const onSubmitSpy = vi.fn<(values: FormValues) => void>()

const Harness = ({ initialData }: { initialData?: Partial<NotificationProvider> }) => {
  const { register, control, handleSubmit, formState: { errors } } = useForm<FormValues>({
    defaultValues: { gotify_token: '', pinglet: { ...EMPTY_PINGLET_SETTINGS, ...initialData?.pinglet } },
  })
  return (
    <form onSubmit={handleSubmit((values) => onSubmitSpy(values))}>
      <PingletProviderFields
        register={register}
        control={control}
        errors={errors}
        initialData={initialData}
      />
      <button type="submit">submit</button>
    </form>
  )
}

const storedProvider: Partial<NotificationProvider> = {
  id: 'provider-pinglet',
  type: 'pinglet',
  has_token: true,
  pinglet: { namespace: 'acme', topic: 'alerts', base_url: '', priority: 'urgent', level: 'warning' },
}

const mountFields = (initialData?: Partial<NotificationProvider>) => {
  render(<Harness initialData={initialData} />)
  return userEvent.setup({ delay: null })
}

describe('PingletProviderFields', () => {
  it('renders namespace, topic and API key inputs with the shared test ids', () => {
    mountFields()

    expect(screen.getByTestId('provider-pinglet-namespace')).toBeInTheDocument()
    expect(screen.getByTestId('provider-pinglet-topic')).toBeInTheDocument()
    expect(screen.getByTestId('provider-gotify-token')).toHaveAttribute('type', 'password')
  })

  it('keeps the Advanced section closed by default and renders its three controls inside it', () => {
    mountFields()

    const advanced = screen.getByTestId('provider-pinglet-advanced')
    expect(advanced).not.toHaveAttribute('open')
    expect(within(advanced).getByTestId('provider-pinglet-priority')).toBeInTheDocument()
    expect(within(advanced).getByTestId('provider-pinglet-level')).toBeInTheDocument()
    expect(within(advanced).getByTestId('provider-pinglet-base-url')).toBeInTheDocument()
  })

  it('shows an inline error and aria-invalid for a namespace with a slash', async () => {
    const user = mountFields()

    await user.type(screen.getByTestId('provider-pinglet-namespace'), 'a/b')
    await user.type(screen.getByTestId('provider-pinglet-topic'), 'alerts')
    await user.type(screen.getByTestId('provider-gotify-token'), 'pinglet_key')
    await user.click(screen.getByRole('button', { name: 'submit' }))

    const namespace = screen.getByTestId('provider-pinglet-namespace')
    expect(namespace).toHaveAttribute('aria-invalid', 'true')
    expect(screen.getByTestId('provider-pinglet-namespace-error')).toHaveTextContent('notificationProviders.pingletNamespaceInvalid')
    expect(onSubmitSpy).not.toHaveBeenCalled()
  })

  it.each(['.', '..'])('rejects the reserved namespace %s', async (namespace) => {
    const user = mountFields()

    await user.type(screen.getByTestId('provider-pinglet-namespace'), namespace)
    await user.type(screen.getByTestId('provider-pinglet-topic'), 'alerts')
    await user.type(screen.getByTestId('provider-gotify-token'), 'pinglet_key')
    await user.click(screen.getByRole('button', { name: 'submit' }))

    expect(screen.getByTestId('provider-pinglet-namespace-error')).toBeInTheDocument()
  })

  it.each(['Bad Topic', '-alerts', 'a'.repeat(33)])('rejects the topic %s', async (topic) => {
    const user = mountFields()

    await user.type(screen.getByTestId('provider-pinglet-namespace'), 'acme')
    await user.type(screen.getByTestId('provider-pinglet-topic'), topic)
    await user.type(screen.getByTestId('provider-gotify-token'), 'pinglet_key')
    await user.click(screen.getByRole('button', { name: 'submit' }))

    expect(screen.getByTestId('provider-pinglet-topic')).toHaveAttribute('aria-invalid', 'true')
    expect(screen.getByTestId('provider-pinglet-topic-error')).toHaveTextContent('notificationProviders.pingletTopicInvalid')
  })

  it('accepts a valid namespace, topic and key and submits the typed settings', async () => {
    onSubmitSpy.mockClear()
    const user = mountFields()

    await user.type(screen.getByTestId('provider-pinglet-namespace'), 'acme.team_1')
    await user.type(screen.getByTestId('provider-pinglet-topic'), 'charon-alerts')
    await user.type(screen.getByTestId('provider-gotify-token'), 'pinglet_abc')
    await user.click(screen.getByRole('button', { name: 'submit' }))

    await waitFor(() => expect(onSubmitSpy).toHaveBeenCalledTimes(1))
    const values = onSubmitSpy.mock.calls[0][0]
    expect(values.pinglet).toMatchObject({ namespace: 'acme.team_1', topic: 'charon-alerts' })
    expect(values.gotify_token).toBe('pinglet_abc')
  })

  it('shows the key format hint only when the key does not start with pinglet_', async () => {
    const user = mountFields()
    const keyInput = screen.getByTestId('provider-gotify-token')

    await user.type(keyInput, 'abc123')
    expect(screen.getByTestId('provider-pinglet-key-format-hint')).toBeInTheDocument()

    await user.clear(keyInput)
    await user.type(keyInput, 'pinglet_abc123')
    expect(screen.queryByTestId('provider-pinglet-key-format-hint')).not.toBeInTheDocument()
  })

  it('does not enforce the pinglet_ prefix on the key', async () => {
    onSubmitSpy.mockClear()
    const user = mountFields()

    await user.type(screen.getByTestId('provider-pinglet-namespace'), 'acme')
    await user.type(screen.getByTestId('provider-pinglet-topic'), 'alerts')
    await user.type(screen.getByTestId('provider-gotify-token'), 'plain-key')
    await user.click(screen.getByRole('button', { name: 'submit' }))

    await waitFor(() => expect(onSubmitSpy).toHaveBeenCalledTimes(1))
  })

  it('rejects a key that contains whitespace', async () => {
    const user = mountFields()

    await user.type(screen.getByTestId('provider-pinglet-namespace'), 'acme')
    await user.type(screen.getByTestId('provider-pinglet-topic'), 'alerts')
    await user.type(screen.getByTestId('provider-gotify-token'), 'bad key')
    await user.click(screen.getByRole('button', { name: 'submit' }))

    expect(screen.getByTestId('provider-gotify-token-error')).toHaveTextContent('notificationProviders.pingletApiKeyInvalid')
  })

  it('requires the API key on create', async () => {
    const user = mountFields()

    await user.type(screen.getByTestId('provider-pinglet-namespace'), 'acme')
    await user.type(screen.getByTestId('provider-pinglet-topic'), 'alerts')
    await user.click(screen.getByRole('button', { name: 'submit' }))

    expect(screen.getByTestId('provider-gotify-token-error')).toHaveTextContent('errors.required')
  })

  it('shows the stored-key hint and keeps the key optional when editing with an unchanged host', () => {
    mountFields(storedProvider)

    expect(screen.getByTestId('gotify-token-stored-indicator')).toBeInTheDocument()
    expect(screen.getByTestId('provider-gotify-token')).toHaveAttribute('placeholder', 'notificationProviders.gotifyTokenKeepPlaceholder')
  })

  it('requires the API key again when the custom server host changes on edit', async () => {
    onSubmitSpy.mockClear()
    const user = mountFields(storedProvider)

    await user.type(screen.getByTestId('provider-pinglet-base-url'), 'https://self.example.com')
    expect(screen.getByTestId('provider-pinglet-reenter-hint')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'submit' }))

    expect(screen.getByTestId('provider-gotify-token-error')).toHaveTextContent('notificationProviders.pingletApiKeyReenterError')
    expect(onSubmitSpy).not.toHaveBeenCalled()
  })

  it('blocks an http:// custom server URL inline and marks the field invalid', async () => {
    onSubmitSpy.mockClear()
    const user = mountFields()

    await user.type(screen.getByTestId('provider-pinglet-base-url'), 'http://self.example.com')
    await user.click(screen.getByRole('button', { name: 'submit' }))

    const input = screen.getByTestId('provider-pinglet-base-url')
    await waitFor(() => expect(screen.getByTestId('provider-pinglet-base-url-error')).toHaveTextContent('notificationProviders.pingletBaseUrlInvalid'))
    expect(input).toHaveAttribute('aria-invalid', 'true')
    expect(onSubmitSpy).not.toHaveBeenCalled()
  })

  it('accepts an https:// custom server URL', async () => {
    onSubmitSpy.mockClear()
    const user = mountFields()

    await user.type(screen.getByTestId('provider-pinglet-base-url'), 'https://self.example.com')
    expect(screen.getByTestId('provider-pinglet-base-url')).toHaveAttribute('aria-invalid', 'false')
    expect(screen.queryByTestId('provider-pinglet-base-url-error')).not.toBeInTheDocument()
  })

  it('accepts a blank custom server URL to use the default server', async () => {
    onSubmitSpy.mockClear()
    const user = mountFields(storedProvider)

    await user.click(screen.getByRole('button', { name: 'submit' }))

    await waitFor(() => expect(onSubmitSpy).toHaveBeenCalledTimes(1))
    expect(screen.getByTestId('provider-pinglet-base-url')).toHaveAttribute('aria-invalid', 'false')
  })

  it('does not require the key again when the base URL points at the same host', async () => {
    onSubmitSpy.mockClear()
    const user = mountFields(storedProvider)

    await user.type(screen.getByTestId('provider-pinglet-base-url'), 'https://PINGLET.dev/')
    await user.click(screen.getByRole('button', { name: 'submit' }))

    await waitFor(() => expect(onSubmitSpy).toHaveBeenCalledTimes(1))
    expect(screen.queryByTestId('provider-pinglet-reenter-hint')).not.toBeInTheDocument()
  })

  it('submits the priority and level selections', async () => {
    onSubmitSpy.mockClear()
    const user = mountFields()

    await user.type(screen.getByTestId('provider-pinglet-namespace'), 'acme')
    await user.type(screen.getByTestId('provider-pinglet-topic'), 'alerts')
    await user.type(screen.getByTestId('provider-gotify-token'), 'pinglet_abc')
    await user.selectOptions(screen.getByTestId('provider-pinglet-priority'), 'urgent')
    await user.selectOptions(screen.getByTestId('provider-pinglet-level'), 'warning')
    await user.click(screen.getByRole('button', { name: 'submit' }))

    await waitFor(() => expect(onSubmitSpy).toHaveBeenCalledTimes(1))
    expect(onSubmitSpy.mock.calls[0][0].pinglet).toMatchObject({ priority: 'urgent', level: 'warning' })
  })
})
