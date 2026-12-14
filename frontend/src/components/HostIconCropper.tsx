import { useId, useState } from 'react'
import Cropper, { type Area, type Point } from 'react-easy-crop'
import 'react-easy-crop/react-easy-crop.css'
import { useTranslation } from 'react-i18next'

import { cropToSquarePng, type CropArea, type CroppedIcon } from '../utils/iconCrop'
import { Button } from './ui/Button'

export interface HostIconCropperProps {
  /** data: URL of the image to frame (file read locally, or the link preview). */
  imageSrc: string
  onConfirm: (icon: CroppedIcon) => void
  onBack: () => void
}

/** Zoom range of the framing area. 1 fits the whole image in the square; 4 is a close crop. */
const MIN_ZOOM = 1
const MAX_ZOOM = 4
const ZOOM_STEP = 0.01
/** Arrow-key pan distance, in pixels of the framing area. */
const KEYBOARD_STEP = 10

/**
 * Square framing step for an uploaded or linked image. The admin drags or uses arrow keys to pan, and a zoom slider
 * to scale. Confirming crops the square to a PNG and hands it to `onConfirm`. Loaded lazily by the upload panel so
 * the cropper library stays out of the initial bundle.
 */
export default function HostIconCropper({ imageSrc, onConfirm, onBack }: HostIconCropperProps) {
  const { t } = useTranslation()
  const zoomId = useId()
  const instructionsId = useId()
  const [crop, setCrop] = useState<Point>({ x: 0, y: 0 })
  const [zoom, setZoom] = useState(MIN_ZOOM)
  const [area, setArea] = useState<CropArea | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)

  /** Receives the framed square in natural image pixels, which is what `cropToSquarePng` expects. */
  const handleCropComplete = (_croppedArea: Area, croppedAreaPixels: Area) => {
    setArea(croppedAreaPixels)
  }

  const confirm = async () => {
    if (!area) return
    setBusy(true)
    setError(null)
    try {
      onConfirm(await cropToSquarePng(imageSrc, area))
    } catch {
      setBusy(false)
      setError(t('proxyHosts.icon.cropFailed'))
    }
  }

  return (
    <div className="space-y-4">
      <div className="relative h-64 w-full overflow-hidden rounded-lg bg-gray-950">
        <Cropper
          image={imageSrc}
          crop={crop}
          zoom={zoom}
          aspect={1}
          cropShape="rect"
          objectFit="contain"
          minZoom={MIN_ZOOM}
          maxZoom={MAX_ZOOM}
          restrictPosition
          keyboardStep={KEYBOARD_STEP}
          zoomWithScroll
          disableAutomaticStylesInjection
          onCropChange={setCrop}
          onZoomChange={setZoom}
          onCropComplete={handleCropComplete}
          cropperProps={{ 'aria-label': t('proxyHosts.icon.cropAreaLabel'), 'aria-describedby': instructionsId }}
          mediaProps={{ alt: '' }}
        />
      </div>

      <p id={instructionsId} className="text-xs text-gray-500">
        {t('proxyHosts.icon.cropInstructions')}
      </p>

      <div className="flex items-center gap-3">
        <label htmlFor={zoomId} className="shrink-0 text-sm font-medium text-gray-300">
          {t('proxyHosts.icon.cropZoom')}
        </label>
        <input
          id={zoomId}
          type="range"
          min={MIN_ZOOM}
          max={MAX_ZOOM}
          step={ZOOM_STEP}
          value={zoom}
          aria-valuetext={`${Math.round(zoom * 100)}%`}
          onChange={(e) => setZoom(Number(e.target.value))}
          className="w-full accent-blue-500"
        />
      </div>

      {error && (
        <p role="alert" className="text-sm text-red-400">
          {error}
        </p>
      )}

      <div className="flex justify-end gap-2">
        <Button type="button" variant="secondary" onClick={onBack}>
          {t('common.back')}
        </Button>
        <Button type="button" variant="primary" onClick={confirm} disabled={!area || busy}>
          {t('proxyHosts.icon.useThisIcon')}
        </Button>
      </div>
    </div>
  )
}
