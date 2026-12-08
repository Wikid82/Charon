import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import {
  checkSourceDimensions,
  cropToSquarePng,
  ICON_OUTPUT_MAX_SIDE,
  loadImage,
  MAX_SOURCE_PIXELS,
  MAX_SOURCE_SIDE,
} from '../iconCrop'

const DATA_URL = 'data:image/png;base64,AAAA'

/** Stand-in for HTMLImageElement: `src` assignment fires onload, or onerror for a value containing "broken". */
class FakeImage {
  onload: (() => void) | null = null
  onerror: (() => void) | null = null
  private _src = ''
  get src(): string {
    return this._src
  }
  set src(value: string) {
    this._src = value
    queueMicrotask(() => {
      if (value.includes('broken')) {
        this.onerror?.()
      } else {
        this.onload?.()
      }
    })
  }
}

describe('iconCrop constants', () => {
  it('mirror the server limits', () => {
    expect(ICON_OUTPUT_MAX_SIDE).toBe(256)
    expect(MAX_SOURCE_SIDE).toBe(2048)
    expect(MAX_SOURCE_PIXELS).toBe(2048 * 2048)
  })
})

describe('checkSourceDimensions', () => {
  it('accepts images within the side and pixel limits', () => {
    expect(checkSourceDimensions(1, 1)).toBe(true)
    expect(checkSourceDimensions(2048, 2048)).toBe(true)
    expect(checkSourceDimensions(2048, 1)).toBe(true)
  })

  it('rejects a side above the limit', () => {
    expect(checkSourceDimensions(2049, 1)).toBe(false)
    expect(checkSourceDimensions(1, 2049)).toBe(false)
  })

  it('rejects a non-positive side', () => {
    expect(checkSourceDimensions(0, 100)).toBe(false)
    expect(checkSourceDimensions(100, -1)).toBe(false)
  })
})

describe('loadImage', () => {
  beforeEach(() => {
    vi.stubGlobal('Image', FakeImage)
  })

  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('resolves with the decoded image', async () => {
    const image = await loadImage(DATA_URL)
    expect(image).toBeInstanceOf(FakeImage)
    expect(image.src).toBe(DATA_URL)
  })

  it('rejects when the browser cannot decode the data', async () => {
    await expect(loadImage('data:image/png;broken')).rejects.toThrow('image could not be decoded')
  })
})

describe('cropToSquarePng', () => {
  let drawImage: ReturnType<typeof vi.fn>
  let toBlob: ReturnType<typeof vi.fn>
  let getContext: ReturnType<typeof vi.fn>
  let canvasWidth: number
  let canvasHeight: number
  const originalCreateElement = document.createElement.bind(document)

  /** Makes document.createElement('canvas') return a canvas whose methods are stubbed. */
  function stubCanvas(context: object | null): void {
    getContext = vi.fn(() => context)
    vi.spyOn(document, 'createElement').mockImplementation((tag: string, options?: ElementCreationOptions) => {
      if (tag !== 'canvas') {
        return originalCreateElement(tag, options)
      }
      const canvas = originalCreateElement('canvas')
      canvas.getContext = getContext as unknown as HTMLCanvasElement['getContext']
      canvas.toBlob = toBlob as unknown as HTMLCanvasElement['toBlob']
      canvas.toDataURL = vi.fn(() => 'data:image/png;base64,PREVIEW')
      Object.defineProperty(canvas, 'width', { get: () => canvasWidth, set: (v: number) => (canvasWidth = v) })
      Object.defineProperty(canvas, 'height', { get: () => canvasHeight, set: (v: number) => (canvasHeight = v) })
      return canvas
    })
  }

  beforeEach(() => {
    vi.stubGlobal('Image', FakeImage)
    drawImage = vi.fn()
    toBlob = vi.fn((callback: BlobCallback) => callback(new Blob([new Uint8Array([137, 80, 78, 71])], { type: 'image/png' })))
    canvasWidth = 0
    canvasHeight = 0
    stubCanvas({ drawImage, imageSmoothingEnabled: false, imageSmoothingQuality: 'low' } as unknown as object)
  })

  afterEach(() => {
    vi.unstubAllGlobals()
    vi.restoreAllMocks()
  })

  it('draws the selected square at full size when it is within the output limit', async () => {
    const result = await cropToSquarePng(DATA_URL, { x: 10, y: 20, width: 100, height: 100 })

    expect(canvasWidth).toBe(100)
    expect(canvasHeight).toBe(100)
    expect(drawImage).toHaveBeenCalledWith(expect.any(FakeImage), 10, 20, 100, 100, 0, 0, 100, 100)
    expect(result.previewUrl).toBe('data:image/png;base64,PREVIEW')
  })

  it('scales the output down to the icon output limit', async () => {
    await cropToSquarePng(DATA_URL, { x: 0, y: 0, width: 1024, height: 1024 })

    expect(canvasWidth).toBe(ICON_OUTPUT_MAX_SIDE)
    expect(canvasHeight).toBe(ICON_OUTPUT_MAX_SIDE)
    expect(drawImage).toHaveBeenCalledWith(
      expect.any(FakeImage),
      0,
      0,
      1024,
      1024,
      0,
      0,
      ICON_OUTPUT_MAX_SIDE,
      ICON_OUTPUT_MAX_SIDE
    )
  })

  it('enables high-quality smoothing on the context', async () => {
    const context = { drawImage, imageSmoothingEnabled: false, imageSmoothingQuality: 'low' }
    stubCanvas(context as unknown as object)

    await cropToSquarePng(DATA_URL, { x: 0, y: 0, width: 50, height: 50 })

    expect(context.imageSmoothingEnabled).toBe(true)
    expect(context.imageSmoothingQuality).toBe('high')
  })

  it('encodes a PNG file named icon.png', async () => {
    const result = await cropToSquarePng(DATA_URL, { x: 0, y: 0, width: 64, height: 64 })

    expect(toBlob).toHaveBeenCalledWith(expect.any(Function), 'image/png')
    expect(result.file).toBeInstanceOf(File)
    expect(result.file.name).toBe('icon.png')
    expect(result.file.type).toBe('image/png')
  })

  it('rejects when the source image cannot be decoded', async () => {
    await expect(
      cropToSquarePng('data:image/png;broken', { x: 0, y: 0, width: 64, height: 64 })
    ).rejects.toThrow('image could not be decoded')
  })

  it('rejects when the canvas 2d context is unavailable', async () => {
    stubCanvas(null)

    await expect(cropToSquarePng(DATA_URL, { x: 0, y: 0, width: 64, height: 64 })).rejects.toThrow(
      'canvas 2d context is unavailable'
    )
  })

  it('rejects when the canvas cannot encode a PNG', async () => {
    toBlob = vi.fn((callback: BlobCallback) => callback(null))
    stubCanvas({ drawImage } as unknown as object)

    await expect(cropToSquarePng(DATA_URL, { x: 0, y: 0, width: 64, height: 64 })).rejects.toThrow(
      'canvas could not be encoded as PNG'
    )
  })
})
