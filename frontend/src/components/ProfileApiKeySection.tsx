import { Key } from 'lucide-react'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { type UserProfile } from '../api/users'
import { useRegenerateApiKey, useRevokeApiKey } from '../hooks/useApiKey'
import { toast } from '../utils/toast'
import { ApiKeyRevealDialog } from './ApiKeyRevealDialog'
import { Button } from './ui/Button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from './ui/Dialog'

type PendingAction = 'issue' | 'revoke'

interface ProfileApiKeySectionProps {
  /** Signed-in user's profile; undefined while it loads. */
  profile: UserProfile | undefined
  /** Reports whether a key dialog (confirm or reveal) is open, so the parent can suspend its own Escape handling. */
  onDialogOpenChange?: (open: boolean) => void
}

/** Formats an RFC 3339 timestamp for display in the profile. */
function formatTimestamp(iso: string): string {
  return new Date(iso).toLocaleString()
}

/** Reads the server's `error` message from an Axios-style failure, if present. */
function errorMessage(error: unknown): string | undefined {
  return (error as { response?: { data?: { error?: string } } }).response?.data?.error
}

/**
 * Profile API key panel: shows the key's prefix and timestamps, and lets the user generate,
 * regenerate or revoke it. The full key exists only in this component's state while the
 * reveal dialog is open, and is dropped when that dialog closes.
 */
export function ProfileApiKeySection({ profile, onDialogOpenChange }: ProfileApiKeySectionProps) {
  const { t } = useTranslation()
  const [pendingAction, setPendingAction] = useState<PendingAction | null>(null)
  const [revealedKey, setRevealedKey] = useState<string | null>(null)

  const regenerate = useRegenerateApiKey(setRevealedKey)
  const revoke = useRevokeApiKey()
  const hasKey = profile?.has_api_key === true
  const isBusy = regenerate.isPending || revoke.isPending

  useEffect(() => {
    onDialogOpenChange?.(pendingAction !== null || revealedKey !== null)
  }, [pendingAction, revealedKey, onDialogOpenChange])

  const closeConfirm = () => setPendingAction(null)

  const handleConfirm = () => {
    if (pendingAction === 'issue') {
      regenerate.mutate(undefined, {
        onSuccess: () => toast.success(t(hasKey ? 'users.apiKeyRegenerated' : 'users.apiKeyGenerated')),
        onError: (error) => toast.error(errorMessage(error) || t('users.apiKeyUpdateFailed')),
        onSettled: closeConfirm,
      })
    } else if (pendingAction === 'revoke') {
      revoke.mutate(undefined, {
        onSuccess: () => toast.success(t('users.apiKeyRevoked')),
        onError: (error) => toast.error(errorMessage(error) || t('users.apiKeyRevokeFailed')),
        onSettled: closeConfirm,
      })
    }
  }

  const confirmCopy = {
    issue: {
      title: hasKey ? t('users.apiKeyRegenerateTitle') : t('users.apiKeyGenerateTitle'),
      description: hasKey ? t('users.apiKeyConfirm') : t('users.apiKeyGenerateConfirm'),
      action: hasKey ? t('users.apiKeyConfirmRegenerate') : t('users.apiKeyConfirmGenerate'),
      variant: 'primary' as const,
    },
    revoke: {
      title: t('users.apiKeyRevokeTitle'),
      description: t('users.apiKeyRevokeConfirm'),
      action: t('users.apiKeyConfirmRevoke'),
      variant: 'danger' as const,
    },
  }

  return (
    <section aria-labelledby="profile-api-key-heading" className="border-t border-gray-700 pt-4 space-y-3">
      <div className="flex items-center gap-2">
        <Key className="h-4 w-4 text-gray-400" aria-hidden="true" />
        <h4 id="profile-api-key-heading" className="text-sm font-medium text-gray-300">
          {t('users.apiKey')}
        </h4>
      </div>

      {profile && hasKey && (
        <dl className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-1 text-sm text-gray-400">
          <dt>{t('users.apiKeyPrefix')}</dt>
          <dd className="font-mono text-gray-300">{`${profile.api_key_prefix}…`}</dd>
          <dt>{t('users.apiKeyCreated')}</dt>
          <dd>{profile.api_key_created_at ? formatTimestamp(profile.api_key_created_at) : t('users.apiKeyNever')}</dd>
          <dt>{t('users.apiKeyLastUsed')}</dt>
          <dd>{profile.api_key_last_used_at ? formatTimestamp(profile.api_key_last_used_at) : t('users.apiKeyNever')}</dd>
        </dl>
      )}
      {profile && !hasKey && <p className="text-sm text-gray-400">{t('users.apiKeyNone')}</p>}

      <div className="flex flex-wrap gap-2">
        <Button
          variant="secondary"
          onClick={() => setPendingAction('issue')}
          disabled={!profile || isBusy}
        >
          {hasKey ? t('users.regenerateApiKey') : t('users.apiKeyGenerate')}
        </Button>
        {hasKey && (
          <Button
            variant="danger"
            onClick={() => setPendingAction('revoke')}
            disabled={isBusy}
          >
            {t('users.apiKeyRevoke')}
          </Button>
        )}
      </div>

      <Dialog open={pendingAction !== null} onOpenChange={(open) => !open && closeConfirm()}>
        <DialogContent role="alertdialog" showCloseButton={false}>
          {pendingAction && (
            <>
              <DialogHeader>
                <DialogTitle>{confirmCopy[pendingAction].title}</DialogTitle>
                <DialogDescription>{confirmCopy[pendingAction].description}</DialogDescription>
              </DialogHeader>
              <DialogFooter>
                <Button variant="secondary" onClick={closeConfirm}>
                  {t('common.cancel')}
                </Button>
                <Button
                  variant={confirmCopy[pendingAction].variant}
                  onClick={handleConfirm}
                  isLoading={isBusy}
                >
                  {confirmCopy[pendingAction].action}
                </Button>
              </DialogFooter>
            </>
          )}
        </DialogContent>
      </Dialog>

      <ApiKeyRevealDialog apiKey={revealedKey} onClose={() => setRevealedKey(null)} />
    </section>
  )
}
