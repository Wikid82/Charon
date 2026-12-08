import { lazy, Suspense, useId, useState, type ChangeEvent, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { hostIconLinkErrorMessage } from '../api/errorBody'
import { useIconLinkPreview } from '../hooks/useHostIcon'
import { INPUT_CLASS } from '../utils/hostIconPickerClasses'
import { checkSourceDimensions, loadImage, type CroppedIcon } from '../utils/iconCrop'
import { Button } from './ui/Button'

import type { PendingIcon } from './HostIconPicker'

/** The cropper pulls in `react-easy-crop`, so it is loaded only when a crop step opens. */
const HostIconCropper = lazy(() => import('./HostIconCropper'))

/** Upload size limit mirrored from the server. The server is the authority; this is a fast path. */
const MAX_UPLOAD_BYTES = 512 * 1024
/** Image types the server accepts. SVG is refused by the server by content, not only here. */
const ACCEPTED_UPLOAD_TYPES: readonly string[] = ['image/png', 'image/jpeg', 'image/webp']
/** Scheme every imported link must use. The server enforces this too; the check here only spares a wasted request. */
const HTTPS_PREFIX = 'https://'

/**
 * What the upload tab is showing. `pick` is the file input and link field. The two crop steps frame an image before
 * it is staged: a local file (`imageSrc` is its data: URL) or a link (`url` is the trimmed link to preview).
 */
type UploadStep = { step: 'pick' } | { step: 'crop-file'; imageSrc: string } | { step: 'crop-link'; url: string }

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
 * Uploads an image or takes an https image link. Either one opens a square crop step; the cropped square is staged
 * until the host form is saved. The server stores a file, and fetches a link, only then.
 */
export function UploadPanel({ onChoose }: { onChoose: (choice: PendingIcon) => void }) {
  const { t } = useTranslation()
  const inputId = useId()
  const linkInputId = useId()
  const linkErrorId = useId()
  const [step, setStep] = useState<UploadStep>({ step: 'pick' })
  const [error, setError] = useState<string | null>(null)
  const [link, setLink] = useState('')
  const [linkError, setLinkError] = useState<string | null>(null)

  const backToPick = () => {
    setStep({ step: 'pick' })
    setError(null)
    setLinkError(null)
  }

  const confirmCrop = (icon: CroppedIcon) => {
    onChoose({ kind: 'upload', file: icon.file, previewUrl: icon.previewUrl })
  }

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
    let imageSrc: string
    try {
      imageSrc = await readAsDataUrl(file)
    } catch {
      setError(t('proxyHosts.icon.uploadReadFailed'))
      return
    }
    let image: HTMLImageElement
    try {
      image = await loadImage(imageSrc)
    } catch {
      setError(t('proxyHosts.icon.uploadDecodeFailed'))
      return
    }
    if (!checkSourceDimensions(image.naturalWidth, image.naturalHeight)) {
      setError(t('proxyHosts.icon.uploadDimensionsTooLarge'))
      return
    }
    setStep({ step: 'crop-file', imageSrc })
  }

  /** Opens the crop step for the link. The preview is fetched there, so a fetch error appears in that step. */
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
    setStep({ step: 'crop-link', url })
  }

  if (step.step === 'crop-file') {
    return <CropFrame imageSrc={step.imageSrc} onConfirm={confirmCrop} onBack={backToPick} />
  }
  if (step.step === 'crop-link') {
    return <LinkCropStep url={step.url} onConfirm={confirmCrop} onBack={backToPick} />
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

/** Heading and lazily loaded cropper for an image that is ready to frame. */
function CropFrame({
  imageSrc,
  onConfirm,
  onBack,
}: {
  imageSrc: string
  onConfirm: (icon: CroppedIcon) => void
  onBack: () => void
}) {
  const { t } = useTranslation()
  return (
    <div className="space-y-3 pt-3">
      <h3 className="text-sm font-medium text-gray-300">{t('proxyHosts.icon.cropTitle')}</h3>
      <Suspense fallback={null}>
        <HostIconCropper imageSrc={imageSrc} onConfirm={onConfirm} onBack={onBack} />
      </Suspense>
    </div>
  )
}

/**
 * Crop step for a link. Shows a loading status while the server fetches the preview, the localized error with a
 * retry, or the cropper once the preview arrives. Back works in every state and cancels an in-flight preview.
 */
function LinkCropStep({
  url,
  onConfirm,
  onBack,
}: {
  url: string
  onConfirm: (icon: CroppedIcon) => void
  onBack: () => void
}) {
  const { t } = useTranslation()
  const preview = useIconLinkPreview(url)

  if (preview.data) {
    return <CropFrame imageSrc={preview.data.data_url} onConfirm={onConfirm} onBack={onBack} />
  }

  let body: ReactNode
  if (preview.isError && !preview.isFetching) {
    body = (
      <>
        <p role="alert" className="text-sm text-red-400">
          {hostIconLinkErrorMessage(preview.error, t)}
        </p>
        <Button type="button" variant="secondary" onClick={() => void preview.refetch()}>
          {t('proxyHosts.icon.cropRetry')}
        </Button>
      </>
    )
  } else {
    body = (
      <p role="status" className="text-sm text-gray-300">
        {t('proxyHosts.icon.cropLoading')}
      </p>
    )
  }

  return (
    <div className="space-y-3 pt-3">
      {body}
      <div className="flex justify-end">
        <Button type="button" variant="secondary" onClick={onBack}>
          {t('common.back')}
        </Button>
      </div>
    </div>
  )
}
