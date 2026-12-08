import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { AxiosError, type AxiosResponse } from 'axios'
import { useState } from 'react'
import { describe, it, expect, vi, beforeEach } from 'vitest'

import * as hostIconsApi from '../../api/hostIcons'
import { loadImage } from '../../utils/iconCrop'
import HostIconPicker, { type PendingIcon } from '../HostIconPicker'

import type { HostIconCropperProps } from '../HostIconCropper'

vi.mock('../../api/hostIcons', () => ({
  getHostIcon: vi.fn(),
  searchIconLibrary: vi.fn(),
  setHostIcon: vi.fn(),
  uploadHostIcon: vi.fn(),
  deleteHostIcon: vi.fn(),
  previewIconLink: vi.fn(),
}))

// The real cropper needs a browser canvas, so the step is stubbed. The stub exposes the image it was given and
// two actions, Confirm crop (a cropped file that is not the original) and Back.
vi.mock('../HostIconCropper', () => ({
  default: ({ imageSrc, onConfirm, onBack }: HostIconCropperProps) => (
    <div>
      <span data-testid="cropper-image">{imageSrc}</span>
      <button
        type="button"
        onClick={() =>
          onConfirm({
            file: new File(['cropped'], 'icon.png', { type: 'image/png' }),
            previewUrl: 'data:image/png;base64,AAA',
          })
        }
      >
        Confirm crop
      </button>
      <button type="button" onClick={onBack}>
        Back
      </button>
    </div>
  ),
}))

// Image decoding and canvas work are not available in jsdom. The size rule itself stays real.
vi.mock('../../utils/iconCrop', async (importOriginal) => {
  const actual: Record<string, unknown> = await importOriginal()
  return { ...actual, loadImage: vi.fn() }
})

const api = vi.mocked(hostIconsApi)
const loadImageMock = vi.mocked(loadImage)

const LIBRARY_RESULT = {
  icons: [
    { reference: 'jellyfin', name: 'Jellyfin', preview_url: 'https://cdn.jsdelivr.net/gh/selfhst/icons@main/webp/jellyfin.webp' },
    { reference: 'plex', name: 'Plex', preview_url: 'https://cdn.jsdelivr.net/gh/selfhst/icons@main/webp/plex.webp' },
  ],
  attribution: { text: 'Icons from selfh.st', license: 'CC BY 4.0', url: 'https://selfh.st/icons/' },
}

const LINK = 'https://cdn.example.test/app.png'
const PREVIEW_DATA_URL = 'data:image/png;base64,eA=='
const PNG = (name = 'original.png') => new File([new Uint8Array([1, 2, 3])], name, { type: 'image/png' })

function decodedImage(width: number, height: number): HTMLImageElement {
  return { naturalWidth: width, naturalHeight: height } as HTMLImageElement
}

/** An Axios error whose response carries the server's error_code. */
function codedError(status: number, errorCode?: string, message = 'Request failed'): AxiosError {
  const data = errorCode ? { error: 'server message', error_code: errorCode } : { error: 'server message' }
  const response = { status, statusText: '', headers: {}, config: {}, data } as AxiosResponse
  return new AxiosError(message, 'ERR_BAD_RESPONSE', undefined, undefined, response)
}

function renderPicker(props: Partial<Parameters<typeof HostIconPicker>[0]> = {}) {
  const onPendingChange = vi.fn<(pending: PendingIcon | null) => void>()
  const utils = render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <HostIconPicker hostName="Jellyfin Box" pending={null} onPendingChange={onPendingChange} {...props} />
    </QueryClientProvider>
  )
  return { ...utils, onPendingChange }
}

/** Picker that keeps its pending choice in state, the way the host form does. */
function StatefulPicker() {
  const [pending, setPending] = useState<PendingIcon | null>(null)
  return <HostIconPicker hostName="Box" pending={pending} onPendingChange={setPending} />
}

function renderStatefulPicker() {
  return render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <StatefulPicker />
    </QueryClientProvider>
  )
}

async function openDialog(user: ReturnType<typeof userEvent.setup>) {
  await user.click(screen.getByRole('button', { name: /change icon/i }))
  return screen.findByRole('dialog')
}

/** Opens the dialog on the Upload tab. */
async function openUploadTab(user: ReturnType<typeof userEvent.setup>) {
  const dialog = await openDialog(user)
  await user.click(within(dialog).getByRole('tab', { name: 'Upload' }))
  return dialog
}

/** Opens the Upload tab and returns its link field and button. */
async function openLinkTab(user: ReturnType<typeof userEvent.setup>) {
  const dialog = await openUploadTab(user)
  return {
    dialog,
    input: within(dialog).getByRole('textbox', { name: /import an image from a link/i }),
    button: within(dialog).getByRole('button', { name: 'Use this image' }),
  }
}

describe('HostIconUploadPanel', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    api.searchIconLibrary.mockResolvedValue(LIBRARY_RESULT)
    api.getHostIcon.mockResolvedValue(null)
    loadImageMock.mockResolvedValue(decodedImage(100, 100))
  })

  describe('file upload', () => {
    it('rejects a file over the size limit before any request', async () => {
      const user = userEvent.setup()
      const { onPendingChange } = renderPicker()

      const dialog = await openUploadTab(user)
      const big = new File([new Uint8Array(512 * 1024 + 1)], 'big.png', { type: 'image/png' })
      await user.upload(within(dialog).getByLabelText(/upload an image/i), big)

      expect(await within(dialog).findByRole('alert')).toHaveTextContent('512 KB')
      expect(onPendingChange).not.toHaveBeenCalled()
      expect(api.uploadHostIcon).not.toHaveBeenCalled()
    })

    it('rejects a file type the server does not accept', async () => {
      const user = userEvent.setup()
      const { onPendingChange } = renderPicker()

      const dialog = await openUploadTab(user)
      // user.upload honours the accept attribute, so bypass it to exercise the client check itself.
      const input = within(dialog).getByLabelText(/upload an image/i)
      const svg = new File(['<svg/>'], 'icon.svg', { type: 'image/svg+xml' })
      Object.defineProperty(input, 'files', { value: [svg], configurable: true })
      input.dispatchEvent(new Event('change', { bubbles: true }))

      expect(await within(dialog).findByRole('alert')).toHaveTextContent('PNG, JPEG or WebP')
      expect(onPendingChange).not.toHaveBeenCalled()
    })

    it('opens the crop step for a valid file without any API call or staging', async () => {
      const user = userEvent.setup()
      const { onPendingChange } = renderPicker()

      const dialog = await openUploadTab(user)
      await user.upload(within(dialog).getByLabelText(/upload an image/i), PNG())

      expect(await within(dialog).findByRole('button', { name: 'Confirm crop' })).toBeInTheDocument()
      expect(within(dialog).getByText('Frame your icon')).toBeInTheDocument()
      expect(screen.getByTestId('cropper-image')).toHaveTextContent(/^data:image\/png;base64,/)
      expect(onPendingChange).not.toHaveBeenCalled()
      expect(api.uploadHostIcon).not.toHaveBeenCalled()
      expect(api.previewIconLink).not.toHaveBeenCalled()
    })

    it('stages the cropped file, not the original, and closes when the crop is confirmed', async () => {
      const user = userEvent.setup()
      const { onPendingChange } = renderPicker()

      const dialog = await openUploadTab(user)
      await user.upload(within(dialog).getByLabelText(/upload an image/i), PNG())
      await user.click(await within(dialog).findByRole('button', { name: 'Confirm crop' }))

      expect(onPendingChange).toHaveBeenCalledTimes(1)
      const staged = onPendingChange.mock.calls[0][0]
      expect(staged).toMatchObject({ kind: 'upload', previewUrl: 'data:image/png;base64,AAA' })
      expect(staged).toMatchObject({ file: expect.objectContaining({ name: 'icon.png' }) })
      expect(api.uploadHostIcon).not.toHaveBeenCalled()
      await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    })

    it('shows the cropped image as a data: URL preview on the form row', async () => {
      const user = userEvent.setup()
      renderStatefulPicker()

      const dialog = await openUploadTab(user)
      await user.upload(within(dialog).getByLabelText(/upload an image/i), PNG())
      await user.click(await within(dialog).findByRole('button', { name: 'Confirm crop' }))

      const img = await screen.findByTestId('host-icon-preview-image')
      expect(img.getAttribute('src')).toMatch(/^data:image\//)
    })

    it('shows a read error and stays on the pick step when the file cannot be read', async () => {
      const user = userEvent.setup()
      const { onPendingChange } = renderPicker()
      vi.spyOn(FileReader.prototype, 'readAsDataURL').mockImplementation(function (this: FileReader) {
        this.onerror?.(new ProgressEvent('error') as ProgressEvent<FileReader>)
      })

      const dialog = await openUploadTab(user)
      await user.upload(within(dialog).getByLabelText(/upload an image/i), PNG())

      expect(await within(dialog).findByText(/could not be read/i)).toBeInTheDocument()
      expect(within(dialog).queryByRole('button', { name: 'Confirm crop' })).not.toBeInTheDocument()
      expect(onPendingChange).not.toHaveBeenCalled()
      vi.restoreAllMocks()
    })

    it('shows a decode error and stays on the pick step when the browser cannot open the image', async () => {
      const user = userEvent.setup()
      const { onPendingChange } = renderPicker()
      loadImageMock.mockRejectedValue(new Error('image could not be decoded'))

      const dialog = await openUploadTab(user)
      await user.upload(within(dialog).getByLabelText(/upload an image/i), PNG())

      expect(await within(dialog).findByRole('alert')).toHaveTextContent('This image could not be opened.')
      expect(within(dialog).getByLabelText(/upload an image/i)).toBeInTheDocument()
      expect(onPendingChange).not.toHaveBeenCalled()
    })

    it('refuses an image over the source dimension limit before the crop step', async () => {
      const user = userEvent.setup()
      const { onPendingChange } = renderPicker()
      loadImageMock.mockResolvedValue(decodedImage(2049, 10))

      const dialog = await openUploadTab(user)
      await user.upload(within(dialog).getByLabelText(/upload an image/i), PNG())

      expect(await within(dialog).findByRole('alert')).toHaveTextContent('2048 pixels or smaller')
      expect(within(dialog).queryByRole('button', { name: 'Confirm crop' })).not.toBeInTheDocument()
      expect(onPendingChange).not.toHaveBeenCalled()
    })

    it('returns to the pick step with nothing staged on Back, and reopens the crop for the same file', async () => {
      const user = userEvent.setup()
      const { onPendingChange } = renderPicker()

      const dialog = await openUploadTab(user)
      const file = PNG()
      await user.upload(within(dialog).getByLabelText(/upload an image/i), file)
      await user.click(await within(dialog).findByRole('button', { name: 'Back' }))

      const input = within(dialog).getByLabelText(/upload an image/i) as HTMLInputElement
      expect(input.files?.length ?? 0).toBe(0)
      expect(onPendingChange).not.toHaveBeenCalled()

      await user.upload(input, file)
      expect(await within(dialog).findByRole('button', { name: 'Confirm crop' })).toBeInTheDocument()
    })

    it('ignores a cleared file selection', async () => {
      const user = userEvent.setup()
      const { onPendingChange } = renderPicker()

      const dialog = await openUploadTab(user)
      const input = within(dialog).getByLabelText(/upload an image/i)
      Object.defineProperty(input, 'files', { value: [], configurable: true })
      input.dispatchEvent(new Event('change', { bubbles: true }))

      expect(onPendingChange).not.toHaveBeenCalled()
      expect(within(dialog).queryByRole('alert')).not.toBeInTheDocument()
    })
  })

  describe('import by link', () => {
    it('opens the crop step with a loading status and fetches the trimmed link once, with no staging', async () => {
      const user = userEvent.setup()
      const { onPendingChange } = renderPicker({ hostUuid: 'h1' })
      api.previewIconLink.mockReturnValue(new Promise(() => {}))

      const { dialog, input, button } = await openLinkTab(user)
      await user.type(input, `  ${LINK}  `)
      await user.click(button)

      expect(await within(dialog).findByRole('status')).toHaveTextContent('Getting the image from that link')
      expect(api.previewIconLink).toHaveBeenCalledTimes(1)
      expect(api.previewIconLink).toHaveBeenCalledWith(LINK, expect.any(AbortSignal))
      expect(onPendingChange).not.toHaveBeenCalled()
      expect(api.setHostIcon).not.toHaveBeenCalled()
    })

    it('starts the preview for a link typed into a new host with no UUID', async () => {
      const user = userEvent.setup()
      api.previewIconLink.mockReturnValue(new Promise(() => {}))
      renderPicker()

      const { input, button } = await openLinkTab(user)
      await user.type(input, LINK)
      await user.click(button)

      expect(await screen.findByRole('status')).toBeInTheDocument()
      expect(api.previewIconLink).toHaveBeenCalledWith(LINK, expect.any(AbortSignal))
    })

    it('starts the preview when Enter is pressed in the link field', async () => {
      const user = userEvent.setup()
      api.previewIconLink.mockReturnValue(new Promise(() => {}))
      renderPicker({ hostUuid: 'h1' })

      const { input } = await openLinkTab(user)
      await user.type(input, `${LINK}{Enter}`)

      await waitFor(() => expect(api.previewIconLink).toHaveBeenCalledWith(LINK, expect.any(AbortSignal)))
    })

    it('opens the cropper with the preview and stages the confirmed crop as an upload', async () => {
      const user = userEvent.setup()
      const { onPendingChange } = renderPicker({ hostUuid: 'h1' })
      api.previewIconLink.mockResolvedValue({ data_url: PREVIEW_DATA_URL })

      const { dialog, input, button } = await openLinkTab(user)
      await user.type(input, LINK)
      await user.click(button)
      expect(await within(dialog).findByTestId('cropper-image')).toHaveTextContent(PREVIEW_DATA_URL)
      await user.click(within(dialog).getByRole('button', { name: 'Confirm crop' }))

      expect(onPendingChange).toHaveBeenCalledWith({
        kind: 'upload',
        file: expect.objectContaining({ name: 'icon.png' }),
        previewUrl: 'data:image/png;base64,AAA',
      })
      expect(api.setHostIcon).not.toHaveBeenCalled()
    })

    it('shows the hint and stages nothing for an empty link', async () => {
      const user = userEvent.setup()
      const { onPendingChange } = renderPicker({ hostUuid: 'h1' })

      const { dialog, button } = await openLinkTab(user)
      await user.click(button)

      expect(await within(dialog).findByRole('alert')).toHaveTextContent('Paste a link to an image first.')
      expect(api.previewIconLink).not.toHaveBeenCalled()
      expect(onPendingChange).not.toHaveBeenCalled()
    })

    it('shows the hint and does not fetch a link that is not https', async () => {
      const user = userEvent.setup()
      const { onPendingChange } = renderPicker({ hostUuid: 'h1' })

      const { dialog, input, button } = await openLinkTab(user)
      await user.type(input, 'http://cdn.example.test/app.png')
      await user.click(button)

      expect(await within(dialog).findByRole('alert')).toHaveTextContent('must start with https://')
      expect(api.previewIconLink).not.toHaveBeenCalled()
      expect(onPendingChange).not.toHaveBeenCalled()
    })

    it('links the field to its alert and marks it invalid while the hint is shown', async () => {
      const user = userEvent.setup()
      renderPicker({ hostUuid: 'h1' })

      const { dialog, input, button } = await openLinkTab(user)
      await user.click(button)

      const alert = await within(dialog).findByRole('alert')
      expect(input).toHaveAttribute('aria-invalid', 'true')
      expect(input).toHaveAttribute('aria-describedby', alert.id)
    })

    it.each([
      ['icon_link_invalid', 'That link can\'t be used.'],
      ['icon_download_failed', "Charon couldn't download an image from that link."],
      ['icon_too_large', 'The image at that link is larger than 512 KB.'],
      ['icon_type_unsupported', "The link doesn't point to a PNG, JPEG or WebP image."],
      ['icon_image_invalid', 'The image at that link could not be read.'],
      ['icon_dimensions_too_large', 'The image at that link is larger than 2048 pixels on a side.'],
    ])('shows the localized text for the %s refusal, with Try again and Back', async (code, text) => {
      const user = userEvent.setup()
      renderPicker({ hostUuid: 'h1' })
      api.previewIconLink.mockRejectedValue(codedError(422, code))

      const { dialog, input, button } = await openLinkTab(user)
      await user.type(input, LINK)
      await user.click(button)

      expect(await within(dialog).findByRole('alert')).toHaveTextContent(text)
      expect(within(dialog).getByRole('button', { name: 'Try again' })).toBeInTheDocument()
      expect(within(dialog).getByRole('button', { name: 'Back' })).toBeInTheDocument()
    })

    it('shows the generic text for a network failure', async () => {
      const user = userEvent.setup()
      renderPicker({ hostUuid: 'h1' })
      api.previewIconLink.mockRejectedValue(new AxiosError('Network Error', 'ERR_NETWORK'))

      const { dialog, input, button } = await openLinkTab(user)
      await user.type(input, LINK)
      await user.click(button)

      expect(await within(dialog).findByRole('alert')).toHaveTextContent('The image could not be loaded from that link.')
    })

    it('shows the interceptor message for a throttled preview', async () => {
      const user = userEvent.setup()
      renderPicker({ hostUuid: 'h1' })
      api.previewIconLink.mockRejectedValue(codedError(429, undefined, 'Too many requests. Wait 30 seconds.'))

      const { dialog, input, button } = await openLinkTab(user)
      await user.type(input, LINK)
      await user.click(button)

      expect(await within(dialog).findByRole('alert')).toHaveTextContent('Too many requests. Wait 30 seconds.')
    })

    it('Try again sends a second preview request and opens the cropper on success', async () => {
      const user = userEvent.setup()
      renderPicker({ hostUuid: 'h1' })
      api.previewIconLink
        .mockRejectedValueOnce(codedError(422, 'icon_download_failed'))
        .mockResolvedValueOnce({ data_url: PREVIEW_DATA_URL })

      const { dialog, input, button } = await openLinkTab(user)
      await user.type(input, LINK)
      await user.click(button)
      await user.click(await within(dialog).findByRole('button', { name: 'Try again' }))

      expect(await within(dialog).findByRole('button', { name: 'Confirm crop' })).toBeInTheDocument()
      expect(api.previewIconLink).toHaveBeenCalledTimes(2)
      expect(within(dialog).getByTestId('cropper-image')).toHaveTextContent(PREVIEW_DATA_URL)
    })

    it('Back while loading returns to pick with the link kept and drops a late preview', async () => {
      const user = userEvent.setup()
      const { onPendingChange } = renderPicker({ hostUuid: 'h1' })
      let resolvePreview: (value: { data_url: string }) => void = () => {}
      api.previewIconLink.mockReturnValue(new Promise((resolve) => (resolvePreview = resolve)))

      const { dialog, input, button } = await openLinkTab(user)
      await user.type(input, LINK)
      await user.click(button)
      await user.click(await within(dialog).findByRole('button', { name: 'Back' }))

      expect(within(dialog).getByRole('textbox', { name: /import an image from a link/i })).toHaveValue(LINK)
      resolvePreview({ data_url: PREVIEW_DATA_URL })

      await waitFor(() => expect(within(dialog).queryByRole('button', { name: 'Confirm crop' })).not.toBeInTheDocument())
      expect(onPendingChange).not.toHaveBeenCalled()
    })

    it('Back from the error returns to pick, and a file then opens the file crop step', async () => {
      const user = userEvent.setup()
      renderPicker({ hostUuid: 'h1' })
      api.previewIconLink.mockRejectedValue(codedError(422, 'icon_image_invalid'))

      const { dialog, input, button } = await openLinkTab(user)
      await user.type(input, LINK)
      await user.click(button)
      await user.click(await within(dialog).findByRole('button', { name: 'Back' }))

      await user.upload(within(dialog).getByLabelText(/upload an image/i), PNG())
      expect(await within(dialog).findByRole('button', { name: 'Confirm crop' })).toBeInTheDocument()
      expect(api.previewIconLink).toHaveBeenCalledTimes(1)
    })

    it('switching tabs during the crop step and back shows the pick step', async () => {
      const user = userEvent.setup()
      renderPicker({ hostUuid: 'h1' })
      api.previewIconLink.mockReturnValue(new Promise(() => {}))

      const { dialog, input, button } = await openLinkTab(user)
      await user.type(input, LINK)
      await user.click(button)
      await within(dialog).findByRole('status')

      await user.click(within(dialog).getByRole('tab', { name: 'Library' }))
      await user.click(within(dialog).getByRole('tab', { name: 'Upload' }))

      expect(within(dialog).getByRole('textbox', { name: /import an image from a link/i })).toBeInTheDocument()
      expect(within(dialog).queryByRole('status')).not.toBeInTheDocument()
    })
  })
})
