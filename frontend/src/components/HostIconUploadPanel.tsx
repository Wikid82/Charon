import { useId, useState, type ChangeEvent } from 'react'
import { useTranslation } from 'react-i18next'

import { INPUT_CLASS } from '../utils/hostIconPickerClasses'
import { Button } from './ui/Button'

import type { PendingIcon } from './HostIconPicker'

/** Upload size limit mirrored from the server. The server is the authority; this is a fast path. */
const MAX_UPLOAD_BYTES = 512 * 1024
/** Image types the server accepts. SVG is refused by the server by content, not only here. */
const ACCEPTED_UPLOAD_TYPES: readonly string[] = ['image/png', 'image/jpeg', 'image/webp']
/** Scheme every imported link must use. The server enforces this too; the check here only spares a wasted request. */
const HTTPS_PREFIX = 'https://'

/**
 * Reads a file as a `data:` URL for the preview. A data URL is used rather than a `blob:` object URL because the
 * app's Content-Security-Policy allows `img-src data:` but not `blob:`.
 */
function readAsDataUrl(file: File): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.onload = () => resolve(String(reader.result))
    reader.onerror = () => reject(reader.error ?? new Error('Failed to read the selected file'))
    reader.readAsDataURL(file)
  })
}

/**
 * Uploads an image after a client-side check of its type and size, or takes an https image link. Both are staged
 * until the host form is saved. The server stores a file, and fetches a link, only then.
 */
export function UploadPanel({ onChoose }: { onChoose: (choice: PendingIcon) => void }) {
  const { t } = useTranslation()
  const inputId = useId()
  const linkInputId = useId()
  const linkErrorId = useId()
  const [error, setError] = useState<string | null>(null)
  const [link, setLink] = useState('')
  const [linkError, setLinkError] = useState<string | null>(null)

  const handleFile = async (event: ChangeEvent<HTMLInputElement>) => {
    const file = event.target.files?.[0]
    if (!file) {
      return
    }
    if (!ACCEPTED_UPLOAD_TYPES.includes(file.type)) {
      setError(t('proxyHosts.icon.uploadType'))
      return
    }
    if (file.size > MAX_UPLOAD_BYTES) {
      setError(t('proxyHosts.icon.uploadTooLarge'))
      return
    }
    setError(null)
    try {
      const previewUrl = await readAsDataUrl(file)
      onChoose({ kind: 'upload', file, previewUrl })
    } catch {
      setError(t('proxyHosts.icon.uploadReadFailed'))
    }
  }

  /** Stages the link. The server fetches it when the host form is saved, so a fetch error appears after Save. */
  const stageLink = () => {
    const url = link.trim()
    if (url === '') {
      setLinkError(t('proxyHosts.icon.linkEmpty'))
      return
    }
    if (!url.toLowerCase().startsWith(HTTPS_PREFIX)) {
      setLinkError(t('proxyHosts.icon.linkNotHttps'))
      return
    }
    setLinkError(null)
    onChoose({ kind: 'set', request: { source: 'link', url }, preview: { source: 'upload', url } })
  }

  return (
    <div className="space-y-5 pt-3">
      <div className="space-y-3">
        <label htmlFor={inputId} className="block text-sm font-medium text-gray-300">
          {t('proxyHosts.icon.uploadLabel')}
        </label>
        <input
          id={inputId}
          type="file"
          accept={ACCEPTED_UPLOAD_TYPES.join(',')}
          onChange={handleFile}
          className="block w-full text-sm text-gray-300 file:mr-3 file:rounded-md file:border-0 file:bg-gray-700 file:px-3 file:py-2 file:text-white"
        />
        {error && (
          <p role="alert" className="text-sm text-red-400">
            {error}
          </p>
        )}
      </div>

      <div className="space-y-3 border-t border-gray-800 pt-4">
        <label htmlFor={linkInputId} className="block text-sm font-medium text-gray-300">
          {t('proxyHosts.icon.linkLabel')}
        </label>
        <div className="flex gap-2">
          <input
            id={linkInputId}
            type="url"
            inputMode="url"
            autoComplete="off"
            placeholder={t('proxyHosts.icon.linkPlaceholder')}
            value={link}
            aria-invalid={linkError !== null}
            aria-describedby={linkError ? linkErrorId : undefined}
            onChange={(e) => setLink(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter') {
                e.preventDefault()
                stageLink()
              }
            }}
            className={INPUT_CLASS}
          />
          <Button type="button" variant="secondary" onClick={stageLink}>
            {t('proxyHosts.icon.linkUse')}
          </Button>
        </div>
        <p className="text-xs text-gray-500">{t('proxyHosts.icon.linkHint')}</p>
        {linkError && (
          <p id={linkErrorId} role="alert" className="text-sm text-red-400">
            {linkError}
          </p>
        )}
      </div>
    </div>
  )
}
