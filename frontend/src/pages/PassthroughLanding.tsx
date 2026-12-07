import { LogOut, Shield } from 'lucide-react'
import { useEffect, useRef, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import LauncherTile from '../components/LauncherTile'
import { Alert } from '../components/ui/Alert'
import { Button } from '../components/ui/Button'
import { EmptyState } from '../components/ui/EmptyState'
import { Skeleton } from '../components/ui/Skeleton'
import { useAuth } from '../hooks/useAuth'
import { useAccessibleHosts } from '../hooks/useLauncher'

/** Placeholder tiles shown while the launcher list loads. */
const LOADING_TILE_COUNT = 4

/**
 * Launcher for passthrough accounts: one tile per app granted to the signed-in user. The server sends the hosts
 * already sorted by name, so the grid keeps that order and the DOM order is the keyboard order.
 */
export default function PassthroughLanding() {
  const { t } = useTranslation()
  const { user, logout } = useAuth()
  const headingRef = useRef<HTMLHeadingElement>(null)
  const launcher = useAccessibleHosts()

  useEffect(() => {
    headingRef.current?.focus()
  }, [])

  let body: ReactNode
  if (launcher.status === 'pending') {
    body = (
      <div role="status" aria-live="polite" aria-busy="true" className="space-y-4">
        <span className="sr-only">{t('passthrough.loading')}</span>
        <div className="grid grid-cols-2 gap-4 sm:grid-cols-3 md:grid-cols-4" aria-hidden="true">
          {Array.from({ length: LOADING_TILE_COUNT }, (_, index) => (
            <Skeleton key={index} className="h-36 rounded-xl" />
          ))}
        </div>
      </div>
    )
  } else if (launcher.status === 'error') {
    body = (
      <Alert variant="error" title={t('passthrough.loadError')}>
        <Button variant="secondary" onClick={() => void launcher.refetch()}>
          {t('passthrough.retry')}
        </Button>
      </Alert>
    )
  } else if (launcher.data.length === 0) {
    body = <EmptyState title={t('passthrough.emptyTitle')} description={t('passthrough.empty')} />
  } else {
    body = (
      <ul className="grid grid-cols-2 gap-4 sm:grid-cols-3 md:grid-cols-4" aria-label={t('passthrough.title')}>
        {launcher.data.map((host) => (
          <li key={host.uuid} className="flex">
            <LauncherTile host={host} />
          </li>
        ))}
      </ul>
    )
  }

  return (
    <div className="min-h-screen bg-light-bg dark:bg-dark-bg p-4 sm:p-8">
      <div className="mx-auto w-full max-w-5xl space-y-8">
        <header className="flex items-center justify-between gap-4">
          <div className="flex items-center gap-3">
            <Shield className="h-8 w-8 text-blue-400" aria-hidden="true" />
            <div>
              <h1
                ref={headingRef}
                tabIndex={-1}
                className="text-2xl font-bold text-gray-900 outline-none dark:text-white"
              >
                {t('passthrough.title')}
              </h1>
              {user?.name && <p className="text-sm text-gray-500 dark:text-gray-400">{user.name}</p>}
            </div>
          </div>
          <Button onClick={logout} variant="secondary">
            <LogOut className="mr-2 h-4 w-4" aria-hidden="true" />
            {t('auth.logout')}
          </Button>
        </header>

        <main>{body}</main>
      </div>
    </div>
  )
}
