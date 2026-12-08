import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'

import * as hostIconsApi from '../../api/hostIcons'
import HostIconPicker, { type PendingIcon } from '../HostIconPicker'

vi.mock('../../api/hostIcons', () => ({
  getHostIcon: vi.fn(),
  searchIconLibrary: vi.fn(),
  setHostIcon: vi.fn(),
  uploadHostIcon: vi.fn(),
  deleteHostIcon: vi.fn(),
}))

const api = vi.mocked(hostIconsApi)

const LIBRARY_RESULT = {
  icons: [
    { reference: 'jellyfin', name: 'Jellyfin', preview_url: 'https://cdn.jsdelivr.net/gh/selfhst/icons@main/webp/jellyfin.webp' },
    { reference: 'plex', name: 'Plex', preview_url: 'https://cdn.jsdelivr.net/gh/selfhst/icons@main/webp/plex.webp' },
  ],
  attribution: { text: 'Icons from selfh.st', license: 'CC BY 4.0', url: 'https://selfh.st/icons/' },
}

function renderPicker(
  props: Partial<Parameters<typeof HostIconPicker>[0]> = {},
  queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
) {
  const onPendingChange = vi.fn<(pending: PendingIcon | null) => void>()
  const utils = render(
    <QueryClientProvider client={queryClient}>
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
    <QueryClientProvider client={new QueryClient()}>
      <StatefulPicker />
    </QueryClientProvider>
  )
}

async function openDialog(user: ReturnType<typeof userEvent.setup>) {
  await user.click(screen.getByRole('button', { name: /change icon/i }))
  return screen.findByRole('dialog')
}

describe('HostIconUploadPanel', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    api.searchIconLibrary.mockResolvedValue(LIBRARY_RESULT)
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  describe('upload tab', () => {
    it('rejects a file over the size limit before any request', async () => {
      const user = userEvent.setup()
      const { onPendingChange } = renderPicker()

      const dialog = await openDialog(user)
      await user.click(within(dialog).getByRole('tab', { name: 'Upload' }))
      const big = new File([new Uint8Array(512 * 1024 + 1)], 'big.png', { type: 'image/png' })
      await user.upload(within(dialog).getByLabelText(/upload an image/i), big)

      expect(await within(dialog).findByRole('alert')).toHaveTextContent('512 KB')
      expect(onPendingChange).not.toHaveBeenCalled()
      expect(api.uploadHostIcon).not.toHaveBeenCalled()
    })

    it('rejects a file type the server does not accept', async () => {
      const user = userEvent.setup()
      const { onPendingChange } = renderPicker()

      const dialog = await openDialog(user)
      await user.click(within(dialog).getByRole('tab', { name: 'Upload' }))
      // user.upload honours the accept attribute, so bypass it to exercise the client check itself.
      const input = within(dialog).getByLabelText(/upload an image/i)
      const svg = new File(['<svg/>'], 'icon.svg', { type: 'image/svg+xml' })
      Object.defineProperty(input, 'files', { value: [svg], configurable: true })
      input.dispatchEvent(new Event('change', { bubbles: true }))

      expect(await within(dialog).findByRole('alert')).toHaveTextContent('PNG, JPEG or WebP')
      expect(onPendingChange).not.toHaveBeenCalled()
    })

    it('stages a valid image as a pending upload and closes', async () => {
      const user = userEvent.setup()
      const { onPendingChange } = renderPicker()

      const dialog = await openDialog(user)
      await user.click(within(dialog).getByRole('tab', { name: 'Upload' }))
      const file = new File([new Uint8Array([1, 2, 3])], 'icon.png', { type: 'image/png' })
      await user.upload(within(dialog).getByLabelText(/upload an image/i), file)

      // The preview is read with FileReader, which finishes after user.upload resolves.
      await waitFor(() =>
        expect(onPendingChange).toHaveBeenCalledWith({
          kind: 'upload',
          file,
          previewUrl: expect.stringMatching(/^data:image\//),
        })
      )
      await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    })

    it('shows the uploaded image as a data: URL preview, which the CSP allows', async () => {
      const user = userEvent.setup()
      renderStatefulPicker()

      const dialog = await openDialog(user)
      await user.click(within(dialog).getByRole('tab', { name: 'Upload' }))
      await user.upload(
        within(dialog).getByLabelText(/upload an image/i),
        new File([new Uint8Array([1, 2, 3])], 'icon.png', { type: 'image/png' })
      )

      const img = await screen.findByTestId('host-icon-preview-image')
      expect(img.getAttribute('src')).toMatch(/^data:image\//)
    })

    it('shows a read error and stages nothing when the file cannot be read', async () => {
      const user = userEvent.setup()
      const { onPendingChange } = renderPicker()
      vi.spyOn(FileReader.prototype, 'readAsDataURL').mockImplementation(function (this: FileReader) {
        this.onerror?.(new ProgressEvent('error') as ProgressEvent<FileReader>)
      })

      const dialog = await openDialog(user)
      await user.click(within(dialog).getByRole('tab', { name: 'Upload' }))
      await user.upload(
        within(dialog).getByLabelText(/upload an image/i),
        new File([new Uint8Array([1, 2, 3])], 'icon.png', { type: 'image/png' })
      )

      expect(await within(dialog).findByText(/could not be read/i)).toBeInTheDocument()
      expect(onPendingChange).not.toHaveBeenCalled()
    })

    it('ignores a cleared file selection', async () => {
      const user = userEvent.setup()
      const { onPendingChange } = renderPicker()

      const dialog = await openDialog(user)
      await user.click(within(dialog).getByRole('tab', { name: 'Upload' }))
      const input = within(dialog).getByLabelText(/upload an image/i)
      Object.defineProperty(input, 'files', { value: [], configurable: true })
      input.dispatchEvent(new Event('change', { bubbles: true }))

      expect(onPendingChange).not.toHaveBeenCalled()
      expect(within(dialog).queryByRole('alert')).not.toBeInTheDocument()
    })
  })

  describe('import by link', () => {
    const LINK = 'https://cdn.example.test/app.png'

    beforeEach(() => {
      vi.clearAllMocks()
      api.searchIconLibrary.mockResolvedValue(LIBRARY_RESULT)
      api.getHostIcon.mockResolvedValue(null)
    })

    afterEach(() => {
      vi.restoreAllMocks()
    })

    /** Opens the dialog on the Upload tab and returns the dialog, the link field and its button. */
    async function openLinkTab(user: ReturnType<typeof userEvent.setup>) {
      const dialog = await openDialog(user)
      await user.click(within(dialog).getByRole('tab', { name: 'Upload' }))
      return {
        dialog,
        input: within(dialog).getByRole('textbox', { name: /import an image from a link/i }),
        button: within(dialog).getByRole('button', { name: 'Use this image' }),
      }
    }

    it('stages a trimmed https link as a set choice, sends no request, and closes', async () => {
      const user = userEvent.setup()
      const { onPendingChange } = renderPicker({ hostUuid: 'h1' })

      const { dialog, input, button } = await openLinkTab(user)
      await user.type(input, `  ${LINK}  `)
      await user.click(button)

      expect(onPendingChange).toHaveBeenCalledWith({
        kind: 'set',
        request: { source: 'link', url: LINK },
        preview: { source: 'upload', url: LINK },
      })
      expect(api.setHostIcon).not.toHaveBeenCalled()
      expect(api.uploadHostIcon).not.toHaveBeenCalled()
      await waitFor(() => expect(dialog).not.toBeInTheDocument())
    })

    it('stages the link for a new host that has no UUID yet', async () => {
      const user = userEvent.setup()
      const { onPendingChange } = renderPicker()

      const { input, button } = await openLinkTab(user)
      expect(input).toBeEnabled()
      await user.type(input, LINK)
      await user.click(button)

      expect(onPendingChange).toHaveBeenCalledWith({
        kind: 'set',
        request: { source: 'link', url: LINK },
        preview: { source: 'upload', url: LINK },
      })
    })

    it('stages the link when Enter is pressed in the link field', async () => {
      const user = userEvent.setup()
      const { onPendingChange } = renderPicker({ hostUuid: 'h1' })

      const { input } = await openLinkTab(user)
      await user.type(input, `${LINK}{Enter}`)

      await waitFor(() =>
        expect(onPendingChange).toHaveBeenCalledWith({
          kind: 'set',
          request: { source: 'link', url: LINK },
          preview: { source: 'upload', url: LINK },
        })
      )
    })

    it('shows the hint and stages nothing for an empty link', async () => {
      const user = userEvent.setup()
      const { onPendingChange } = renderPicker({ hostUuid: 'h1' })

      const { dialog, button } = await openLinkTab(user)
      await user.click(button)

      expect(await within(dialog).findByRole('alert')).toHaveTextContent('Paste a link to an image first.')
      expect(onPendingChange).not.toHaveBeenCalled()
    })

    it('shows the hint and stages nothing for a link that is not https', async () => {
      const user = userEvent.setup()
      const { onPendingChange } = renderPicker({ hostUuid: 'h1' })

      const { dialog, input, button } = await openLinkTab(user)
      await user.type(input, 'http://cdn.example.test/app.png')
      await user.click(button)

      expect(await within(dialog).findByRole('alert')).toHaveTextContent('must start with https://')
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

    it('previews a staged link from its own URL with no referrer', () => {
      renderPicker({
        pending: {
          kind: 'set',
          request: { source: 'link', url: LINK },
          preview: { source: 'upload', url: LINK },
        },
      })

      const img = screen.getByTestId('host-icon-preview-image')
      expect(img).toHaveAttribute('src', LINK)
      expect(img).toHaveAttribute('referrerpolicy', 'no-referrer')
    })
  })
})
