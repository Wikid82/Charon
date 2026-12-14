/**
 * Client-side helpers for the square icon crop step. The browser crop is a convenience only: the cropped PNG goes
 * through the same server-side validation and re-encoding as any upload.
 */

/** Longest side of a stored icon. Mirrors `hosticon.OutputMaxSide`. */
export const ICON_OUTPUT_MAX_SIDE = 256
/** Longest side accepted for a source image. Mirrors `hosticon.MaxSourceSide`. */
export const MAX_SOURCE_SIDE = 2048
/** Largest source image area accepted, in pixels. Mirrors `hosticon.MaxSourcePixels`. */
export const MAX_SOURCE_PIXELS = 2048 * 2048

/** A square region of an image, in natural (unscaled) pixels. */
export interface CropArea {
  x: number
  y: number
  width: number
  height: number
}

/** A cropped icon: the PNG file to stage and a data: URL for the preview. */
export interface CroppedIcon {
  file: File
  previewUrl: string
}

/**
 * Loads a data: URL into an HTMLImageElement.
 * @param src - data: URL of the image
 * @returns The decoded image; rejects when the browser cannot decode it
 */
export function loadImage(src: string): Promise<HTMLImageElement> {
  return new Promise((resolve, reject) => {
    const image = new Image()
    image.onload = () => resolve(image)
    image.onerror = () => reject(new Error('image could not be decoded'))
    image.src = src
  })
}

/**
 * Fast client-side check that an image fits the server's source limits. The server re-checks authoritatively.
 * @param width - Natural width in pixels
 * @param height - Natural height in pixels
 */
export function checkSourceDimensions(width: number, height: number): boolean {
  return (
    width > 0 &&
    height > 0 &&
    width <= MAX_SOURCE_SIDE &&
    height <= MAX_SOURCE_SIDE &&
    width * height <= MAX_SOURCE_PIXELS
  )
}

/** Encodes a canvas as a PNG blob; rejects when the browser cannot produce one. */
function canvasToPngBlob(canvas: HTMLCanvasElement): Promise<Blob> {
  return new Promise((resolve, reject) => {
    canvas.toBlob((blob) => {
      if (blob) {
        resolve(blob)
      } else {
        reject(new Error('canvas could not be encoded as PNG'))
      }
    }, 'image/png')
  })
}

/**
 * Crops the square `area` of an image and encodes it as a PNG, keeping transparency. The output is at most
 * ICON_OUTPUT_MAX_SIDE pixels a side.
 * @param src - data: URL of the source image
 * @param area - Square region to keep, in natural pixels
 * @returns The PNG file and its preview data: URL
 */
export async function cropToSquarePng(src: string, area: CropArea): Promise<CroppedIcon> {
  const image = await loadImage(src)
  const side = Math.min(area.width, ICON_OUTPUT_MAX_SIDE)

  const canvas = document.createElement('canvas')
  canvas.width = side
  canvas.height = side
  const context = canvas.getContext('2d')
  if (!context) {
    throw new Error('canvas 2d context is unavailable')
  }
  context.imageSmoothingEnabled = true
  context.imageSmoothingQuality = 'high'
  context.drawImage(image, area.x, area.y, area.width, area.height, 0, 0, side, side)

  const blob = await canvasToPngBlob(canvas)
  return {
    file: new File([blob], 'icon.png', { type: 'image/png' }),
    previewUrl: canvas.toDataURL('image/png'),
  }
}
