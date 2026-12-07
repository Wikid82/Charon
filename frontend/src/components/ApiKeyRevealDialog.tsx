import { Check, Copy } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { toast } from '../utils/toast'
import { Button } from './ui/Button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from './ui/Dialog'

/** Interval after which the "Copied" confirmation reverts to the copy action. */
const COPIED_FEEDBACK_MS = 2000

interface ApiKeyRevealDialogProps {
  /** The plaintext key to reveal, or null while the dialog is closed. */
  apiKey: string | null
  onClose: () => void
}

/**
 * One-time reveal of a freshly issued API key. The key is shown only while this dialog is
 * open; closing it hands control back so the caller can drop the plaintext.
 */
export function ApiKeyRevealDialog({ apiKey, onClose }: ApiKeyRevealDialogProps) {
  const { t } = useTranslation()
  const [copied, setCopied] = useState(false)

  const handleCopy = async () => {
    if (!apiKey) return
    try {
      await navigator.clipboard.writeText(apiKey)
      setCopied(true)
      toast.success(t('users.apiKeyCopied'))
      setTimeout(() => setCopied(false), COPIED_FEEDBACK_MS)
    } catch {
      toast.error(t('users.apiKeyCopyFailed'))
    }
  }

  return (
    <Dialog open={apiKey !== null} onOpenChange={(open) => !open && onClose()}>
      <DialogContent showCloseButton={false}>
        <DialogHeader>
          <DialogTitle>{t('users.apiKeyRevealTitle')}</DialogTitle>
          <DialogDescription>{t('users.apiKeyRevealWarning')}</DialogDescription>
        </DialogHeader>
        <div className="px-6 pb-2">
          <div className="flex items-start gap-2">
            <code
              data-testid="api-key-value"
              className="flex-1 break-all select-all rounded-md border border-border bg-surface-muted px-3 py-2 font-mono text-sm text-content-primary"
            >
              {apiKey}
            </code>
            <Button variant="secondary" onClick={handleCopy}>
              {copied ? <Check className="h-4 w-4" aria-hidden="true" /> : <Copy className="h-4 w-4" aria-hidden="true" />}
              {copied ? t('users.apiKeyCopiedLabel') : t('users.apiKeyCopy')}
            </Button>
          </div>
        </div>
        <DialogFooter>
          <Button onClick={onClose}>{t('users.apiKeyDone')}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
