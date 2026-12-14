import { fireEvent, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'

import { ProxyHostBasicAuthSection, type ProxyHostBasicAuthSectionProps } from '../ProxyHostBasicAuthSection'

const baseProps = (overrides: Partial<ProxyHostBasicAuthSectionProps> = {}): ProxyHostBasicAuthSectionProps => ({
  enabled: false,
  username: '',
  password: '',
  passwordSet: false,
  forwardAuthEnabled: false,
  sslForced: true,
  onEnabledChange: vi.fn(),
  onUsernameChange: vi.fn(),
  onPasswordChange: vi.fn(),
  ...overrides,
})

const toggle = () => screen.getByTestId('basic-auth-toggle')
const usernameInput = () => screen.getByLabelText('Username')
const passwordInput = () => screen.getByLabelText('Password')

describe('ProxyHostBasicAuthSection', () => {
  it('shows only the toggle while the password prompt is off', () => {
    render(<ProxyHostBasicAuthSection {...baseProps()} />)

    expect(toggle()).not.toBeChecked()
    expect(toggle()).toBeEnabled()
    expect(screen.queryByLabelText('Username')).not.toBeInTheDocument()
    expect(screen.queryByLabelText('Password')).not.toBeInTheDocument()
  })

  it('reports a toggle change to the form', async () => {
    const user = userEvent.setup()
    const onEnabledChange = vi.fn()
    render(<ProxyHostBasicAuthSection {...baseProps({ onEnabledChange })} />)

    await user.click(toggle())

    expect(onEnabledChange).toHaveBeenCalledWith(true)
  })

  it('is disabled with a note while forward auth is on', () => {
    render(<ProxyHostBasicAuthSection {...baseProps({ forwardAuthEnabled: true })} />)

    expect(toggle()).toBeDisabled()
    expect(
      screen.getByText('Turn off Require Charon sign-in to use a password for this host.'),
    ).toBeInTheDocument()
  })

  it('renders the username and password fields with their attributes when enabled', () => {
    render(<ProxyHostBasicAuthSection {...baseProps({ enabled: true, username: 'alice' })} />)

    expect(usernameInput()).toHaveAttribute('id', 'basic-auth-username')
    expect(usernameInput()).toHaveValue('alice')
    expect(usernameInput()).toHaveAttribute('autocomplete', 'off')
    expect(usernameInput()).toHaveAttribute('maxlength', '64')
    expect(passwordInput()).toHaveAttribute('type', 'password')
    expect(passwordInput()).toHaveAttribute('autocomplete', 'new-password')
    expect(passwordInput()).toHaveValue('')
  })

  it('reports username and password edits to the form', async () => {
    const user = userEvent.setup()
    const onUsernameChange = vi.fn()
    const onPasswordChange = vi.fn()
    render(<ProxyHostBasicAuthSection {...baseProps({ enabled: true, onUsernameChange, onPasswordChange })} />)

    await user.type(usernameInput(), 'a')
    await user.type(passwordInput(), 'b')

    expect(onUsernameChange).toHaveBeenCalledWith('a')
    expect(onPasswordChange).toHaveBeenCalledWith('b')
  })

  it('asks to leave the password blank to keep it when one is already stored', () => {
    render(<ProxyHostBasicAuthSection {...baseProps({ enabled: true, passwordSet: true })} />)

    expect(passwordInput()).toHaveAttribute('placeholder', 'Leave blank to keep the current password')
  })

  it('asks for at least eight characters when no password is stored', () => {
    render(<ProxyHostBasicAuthSection {...baseProps({ enabled: true, passwordSet: false })} />)

    expect(passwordInput()).toHaveAttribute('placeholder', 'At least 8 characters')
  })

  it('toggles the password between hidden and visible with a translated button', async () => {
    const user = userEvent.setup()
    render(<ProxyHostBasicAuthSection {...baseProps({ enabled: true, password: 'secret-pass' })} />)

    const show = screen.getByRole('button', { name: 'Show password' })
    await user.click(show)
    expect(passwordInput()).toHaveAttribute('type', 'text')
    await user.click(screen.getByRole('button', { name: 'Hide password' }))
    expect(passwordInput()).toHaveAttribute('type', 'password')
  })

  it('shows the unencrypted note only when HTTPS is not forced', () => {
    const { rerender } = render(<ProxyHostBasicAuthSection {...baseProps({ enabled: true, sslForced: false })} />)
    expect(screen.getByText('Without HTTPS, the password is sent unencrypted.')).toBeInTheDocument()

    rerender(<ProxyHostBasicAuthSection {...baseProps({ enabled: true, sslForced: true })} />)
    expect(screen.queryByText('Without HTTPS, the password is sent unencrypted.')).not.toBeInTheDocument()
  })

  it('always shows the client header note while enabled', () => {
    render(<ProxyHostBasicAuthSection {...baseProps({ enabled: true })} />)

    expect(
      screen.getByText(
        'Apps or mobile clients that send their own login header may not work behind this prompt.',
      ),
    ).toBeInTheDocument()
  })

  it('shows the username charset error after the field loses focus', async () => {
    const user = userEvent.setup()
    render(<ProxyHostBasicAuthSection {...baseProps({ enabled: true, username: 'bob:x' })} />)

    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
    await user.click(usernameInput())
    await user.tab()

    expect(screen.getByRole('alert')).toHaveTextContent(/The username can use letters, numbers and symbols/)
    expect(usernameInput()).toHaveAttribute('aria-invalid', 'true')
  })

  it('treats a whitespace-only username as the trimmed value when checking its charset', async () => {
    const user = userEvent.setup()
    render(<ProxyHostBasicAuthSection {...baseProps({ enabled: true, username: '   ' })} />)

    await user.click(usernameInput())
    await user.tab()

    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  })

  it('asks for a username when a password is typed without one', async () => {
    const user = userEvent.setup()
    render(<ProxyHostBasicAuthSection {...baseProps({ enabled: true, username: '', password: 'longenough' })} />)

    await user.click(passwordInput())
    await user.tab()

    expect(screen.getByRole('alert')).toHaveTextContent('Enter a username for the password prompt.')
    expect(passwordInput()).toHaveAttribute('aria-invalid', 'true')
  })

  it('shows the too-short password error after blur', async () => {
    const user = userEvent.setup()
    render(<ProxyHostBasicAuthSection {...baseProps({ enabled: true, username: 'alice', password: 'short' })} />)

    await user.click(passwordInput())
    await user.tab()

    expect(screen.getByRole('alert')).toHaveTextContent('The password must be at least 8 characters.')
  })

  it('counts a password of eight emoji as valid (eight characters, thirty-two bytes)', async () => {
    const user = userEvent.setup()
    render(<ProxyHostBasicAuthSection {...baseProps({ enabled: true, username: 'alice', password: '😀'.repeat(8) })} />)

    await user.click(passwordInput())
    await user.tab()

    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  })

  it('shows the too-long password error when the UTF-8 byte length exceeds 72', () => {
    render(<ProxyHostBasicAuthSection {...baseProps({ enabled: true, username: 'alice', password: 'a'.repeat(73) })} />)

    fireEvent.blur(passwordInput())

    expect(screen.getByRole('alert')).toHaveTextContent(
      'The password is too long. Use at most 72 bytes (fewer if it has accents or emoji).',
    )
  })

  it('does not show a password error before the field has been visited', () => {
    render(<ProxyHostBasicAuthSection {...baseProps({ enabled: true, username: 'alice', password: 'short' })} />)

    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  })
})
