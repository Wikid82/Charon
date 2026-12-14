import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useCallback, useState, useEffect, useRef } from 'react'
import { useTranslation } from 'react-i18next'
import { useLocation, useNavigate, useSearchParams } from 'react-router'

import client from '../api/client'
import { getSetupStatus } from '../api/setup'
import { ConfigReloadOverlay } from '../components/LoadingStates'
import { Alert } from '../components/ui/Alert'
import { Button } from '../components/ui/Button'
import { Card } from '../components/ui/Card'
import { Input } from '../components/ui/Input'
import { TRUSTED_PROXIES_DOCS_URL } from '../constants/docs'
import { type User } from '../context/AuthContextValue'
import { useAuth } from '../hooks/useAuth'
import { useStartForwardAuthSession } from '../hooks/useForwardAuth'
import { postLoginPath } from '../utils/postLoginPath'
import { rateLimitMessage } from '../utils/rateLimit'
import { toast } from '../utils/toast'

export default function Login() {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const location = useLocation()
  const queryClient = useQueryClient()
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const [loading, setLoading] = useState(false)
  const [showResetInfo, setShowResetInfo] = useState(false)
  const [throttleNotice, setThrottleNotice] = useState<string | null>(null)
  const { login, user } = useAuth()
  // The page the user asked for before signing in (rd), set by the sign-in gateway redirect.
  const [searchParams] = useSearchParams()
  const rd = searchParams.get('rd') ?? ''
  // The internal page RequireAuth was protecting when it sent the user here (react-router state.from).
  const from: unknown = (location.state as { from?: unknown } | null)?.from
  const { mutateAsync: startGatewaySession } = useStartForwardAuthSession()
  // Set once the page starts leaving, so the submit path and the already-signed-in path never both run.
  const leavingRef = useRef(false)

  // Leaves the sign-in page. With a valid rd the gateway issues its cookie and the browser goes to the URL it
  // returned; a foreign or rejected rd is ignored and the user goes to the page they first asked for, or to
  // their role's home page.
  const finishSignIn = useCallback(async (signedInUser: User | null) => {
    if (leavingRef.current) return
    leavingRef.current = true
    if (rd) {
      const redirect = await startGatewaySession(rd).then(
        (session) => session.redirect,
        () => null,
      )
      if (redirect) {
        window.location.assign(redirect)
        return
      }
    }
    navigate(postLoginPath(from, signedInUser?.role ?? user?.role), { replace: true })
  }, [rd, from, user, navigate, startGatewaySession])

  // A user who is already signed in and arrives with rd is sent on without seeing the form.
  useEffect(() => {
    if (rd && user) {
      void finishSignIn(user)
    }
  }, [rd, user, finishSignIn])

  // Guards against a "state update after unmount" race: if the component
  // unmounts (e.g. navigation away, or test teardown) while handleSubmit's
  // await chain is still in flight, the pending finally block must not call
  // setLoading on an unmounted component.
  const isMountedRef = useRef(true)
  useEffect(() => {
    return () => {
      isMountedRef.current = false
    }
  }, [])

  const { data: setupStatus, isLoading: isCheckingSetup } = useQuery({
    queryKey: ['setupStatus'],
    queryFn: getSetupStatus,
    retry: false,
  })

  useEffect(() => {
    if (setupStatus?.setupRequired) {
      navigate('/setup')
    }
  }, [setupStatus, navigate])

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault()
    setLoading(true)
    setThrottleNotice(null)

    try {
      const res = await client.post('/auth/login', { email, password })
      const token = (res.data as { token?: string }).token
      const signedInUser = await login(token)
      await queryClient.invalidateQueries({ queryKey: ['setupStatus'] })
      toast.success(t('auth.loginSuccess'))
      await finishSignIn(signedInUser)
    } catch (err) {
      const throttled = rateLimitMessage(t, err)
      if (throttled) {
        // Too many attempts: explain the wait inline instead of a transient toast
        if (isMountedRef.current) setThrottleNotice(throttled)
        return
      }
      const error = err as Error & { response?: { data?: { error?: string } } }
      // The axios interceptor extracts error.response.data.error to error.message
      const message = error.response?.data?.error || error.message || t('auth.loginFailed')
      toast.error(message)
    } finally {
      if (isMountedRef.current) {
        setLoading(false)
      }
    }
  }

  if (rd && user) {
    return (
      <ConfigReloadOverlay
        message={t('auth.loggingIn')}
        submessage={t('auth.loggingInSub')}
        type="coin"
      />
    )
  }

  if (isCheckingSetup) {
    return (
      <div className="min-h-screen bg-dark-bg flex items-center justify-center p-4">
        <div className="text-white">{t('auth.checkingSetup')}</div>
      </div>
    )
  }

  return (
    <>
      {loading && (
        <ConfigReloadOverlay
          message={t('auth.loggingIn')}
          submessage={t('auth.loggingInSub')}
          type="coin"
        />
      )}
      <div className="min-h-screen bg-dark-bg flex items-center justify-center p-4">
        <div className="w-full max-w-md space-y-4">
          <div className="flex items-center justify-center">
          <picture>
            <source srcSet="/banner.webp" type="image/webp" />
            <img src="/banner.png" alt="Charon" className="h-48 w-auto max-w-full object-contain" />
          </picture>
          </div>
          <Card className="w-full" title={t('auth.login')}>
          <form onSubmit={handleSubmit} className="space-y-6">
            <Input
              label={t('auth.email')}
              type="email"
              value={email}
              onChange={e => setEmail(e.target.value)}
              required
              placeholder="admin@example.com"
              disabled={loading}
              autoComplete="email"
            />
            <div className="space-y-1">
              <Input
                label={t('auth.password')}
                type="password"
                value={password}
                onChange={e => setPassword(e.target.value)}
                required
                placeholder="••••••••"
                disabled={loading}
                autoComplete="current-password"
              />
              <div className="flex justify-end">
                <button
                  type="button"
                  onClick={() => setShowResetInfo(!showResetInfo)}
                  className="text-sm text-blue-400 hover:text-blue-300"
                  disabled={loading}
                >
                  {t('auth.forgotPassword')}
                </button>
              </div>
            </div>

            {showResetInfo && (
              <div className="bg-blue-900/20 border border-blue-800 rounded-lg p-4 text-sm text-blue-200">
                <p className="mb-2 font-medium">{t('auth.resetPasswordTitle')}</p>
                <p className="mb-2">{t('auth.resetPasswordInstructions')}</p>
                <code className="block bg-black/50 p-2 rounded font-mono text-xs break-all select-all">
                  docker exec -it caddy-proxy-manager /app/backend reset-password &lt;email&gt; &lt;new-password&gt;
                </code>
              </div>
            )}

            <Button type="submit" className="w-full" isLoading={loading}>
              {t('auth.signIn')}
            </Button>

            {throttleNotice && (
              <Alert variant="warning" data-testid="login-rate-limit-notice">
                <span className="block">{throttleNotice}</span>
                <span className="mt-2 block">
                  {t('auth.rateLimitAdminHint')}{' '}
                  <a
                    href={TRUSTED_PROXIES_DOCS_URL}
                    target="_blank"
                    rel="noopener noreferrer"
                    className="underline text-blue-400 hover:text-blue-300"
                  >
                    {t('auth.rateLimitAdminHintLink')}
                  </a>
                </span>
              </Alert>
            )}
          </form>
        </Card>
        </div>
      </div>
    </>
  )
}
