import { CircleHelp, Eye, EyeOff } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { BASIC_AUTH_HOST_CODE_KEYS } from '../api/errorBody'
import { basicAuthInlineErrors, BASIC_AUTH_USERNAME_MAX_LENGTH } from '../utils/basicAuthValidation'

export interface ProxyHostBasicAuthSectionProps {
  enabled: boolean
  username: string
  password: string                 // local form state only
  passwordSet: boolean             // from the loaded host
  forwardAuthEnabled: boolean      // disables the toggle with a hint when true
  sslForced: boolean               // shows a passive "sent unencrypted without HTTPS" note when false
  onEnabledChange: (enabled: boolean) => void
  onUsernameChange: (username: string) => void
  onPasswordChange: (password: string) => void
}

const INPUT_CLASS = 'w-full bg-gray-900 border border-gray-700 rounded-lg px-4 py-2 text-white focus:outline-none focus:ring-2 focus:ring-blue-500'

/**
 * Per-host password prompt editor: the enable toggle, and when enabled the username and password fields with inline
 * validation and passive notes. The password is local form state only and is never seeded from the host.
 */
export function ProxyHostBasicAuthSection({
  enabled,
  username,
  password,
  passwordSet,
  forwardAuthEnabled,
  sslForced,
  onEnabledChange,
  onUsernameChange,
  onPasswordChange,
}: ProxyHostBasicAuthSectionProps) {
  const { t } = useTranslation()
  const [showPassword, setShowPassword] = useState(false)
  // Inline errors appear once a field has lost focus, as the path prefix field does.
  const [usernameBlurred, setUsernameBlurred] = useState(false)
  const [passwordBlurred, setPasswordBlurred] = useState(false)

  const inlineErrors = basicAuthInlineErrors({ username, password })
  const usernameError = usernameBlurred && inlineErrors.username ? t(BASIC_AUTH_HOST_CODE_KEYS[inlineErrors.username]) : null
  const passwordError = passwordBlurred && inlineErrors.password ? t(BASIC_AUTH_HOST_CODE_KEYS[inlineErrors.password]) : null

  return (
    <div className="space-y-2">
      <div className="space-y-1">
        <label className="flex items-center gap-3">
          <input
            type="checkbox"
            data-testid="basic-auth-toggle"
            checked={enabled}
            disabled={forwardAuthEnabled}
            onChange={e => onEnabledChange(e.target.checked)}
            className="w-4 h-4 text-blue-600 bg-gray-900 border-gray-700 rounded focus:ring-blue-500 disabled:opacity-50"
          />
          <span className="text-sm text-gray-300">{t('proxyHosts.basicAuth.toggleLabel')}</span>
          <div title={t('proxyHosts.basicAuth.toggleHelp')} className="text-gray-500 hover:text-gray-300 cursor-help">
            <CircleHelp size={14} />
          </div>
        </label>
        {forwardAuthEnabled && (
          <p className="text-xs text-gray-400 pl-7">{t('proxyHosts.basicAuth.forwardAuthExclusive')}</p>
        )}
      </div>

      {enabled && (
        <div className="space-y-3 pl-7">
          <div>
            <label htmlFor="basic-auth-username" className="block text-sm font-medium text-gray-300 mb-2">
              {t('proxyHosts.basicAuth.username')}
            </label>
            <input
              id="basic-auth-username"
              type="text"
              value={username}
              autoComplete="off"
              maxLength={BASIC_AUTH_USERNAME_MAX_LENGTH}
              onChange={e => onUsernameChange(e.target.value)}
              onBlur={() => setUsernameBlurred(true)}
              aria-invalid={usernameError ? true : undefined}
              aria-describedby={usernameError ? 'basic-auth-username-error' : undefined}
              className={INPUT_CLASS}
            />
            {usernameError && (
              <p id="basic-auth-username-error" role="alert" className="text-xs text-red-400 mt-1">
                {usernameError}
              </p>
            )}
          </div>

          <div>
            <label htmlFor="basic-auth-password" className="block text-sm font-medium text-gray-300 mb-2">
              {t('proxyHosts.basicAuth.password')}
            </label>
            <div className="relative">
              <input
                id="basic-auth-password"
                type={showPassword ? 'text' : 'password'}
                value={password}
                autoComplete="new-password"
                placeholder={passwordSet ? t('proxyHosts.basicAuth.passwordPlaceholderKeep') : t('proxyHosts.basicAuth.passwordPlaceholderNew')}
                onChange={e => onPasswordChange(e.target.value)}
                onBlur={() => setPasswordBlurred(true)}
                aria-invalid={passwordError ? true : undefined}
                aria-describedby={passwordError ? 'basic-auth-password-error' : undefined}
                className={`${INPUT_CLASS} pr-10`}
              />
              <button
                type="button"
                onClick={() => setShowPassword(prev => !prev)}
                aria-label={showPassword ? t('proxyHosts.basicAuth.hidePassword') : t('proxyHosts.basicAuth.showPassword')}
                className="absolute inset-y-0 right-0 flex items-center px-3 text-gray-400 hover:text-gray-200 focus:outline-none focus-visible:ring-2 focus-visible:ring-blue-500 rounded-r-lg"
              >
                {showPassword ? <EyeOff className="w-4 h-4" aria-hidden="true" /> : <Eye className="w-4 h-4" aria-hidden="true" />}
              </button>
            </div>
            {passwordError && (
              <p id="basic-auth-password-error" role="alert" className="text-xs text-red-400 mt-1">
                {passwordError}
              </p>
            )}
          </div>

          {!sslForced && <p className="text-xs text-gray-400">{t('proxyHosts.basicAuth.httpWarning')}</p>}
          <p className="text-xs text-gray-400">{t('proxyHosts.basicAuth.clientHeaderNote')}</p>
        </div>
      )}
    </div>
  )
}
