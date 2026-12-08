import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { AxiosError, type AxiosResponse } from 'axios'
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

function httpError(status: number): AxiosError {
  return new AxiosError('failed', 'ERR_BAD_RESPONSE', undefined, undefined, { status } as AxiosResponse)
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

describe('HostIconPicker', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    api.searchIconLibrary.mockResolvedValue(LIBRARY_RESULT)
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  describe('current icon', () => {
    it('shows the first letter of the host name when there is no icon', () => {
      renderPicker()

      expect(screen.getByText('J')).toBeInTheDocument()
      expect(api.getHostIcon).not.toHaveBeenCalled()
    })

    it('loads and shows the saved icon of an existing host', async () => {
      api.getHostIcon.mockResolvedValue({
        host_uuid: 'h1',
        icon: { source: 'emoji', emoji: '🎁' },
        updated_at: '',
      })
      renderPicker({ hostUuid: 'h1' })

      expect(await screen.findByText('🎁')).toBeInTheDocument()
      expect(api.getHostIcon).toHaveBeenCalledWith('h1')
    })

    it('shows the pending choice in place of the saved icon', () => {
      renderPicker({
        pending: { kind: 'set', request: { source: 'emoji', emoji: '⭐' }, preview: { source: 'emoji', emoji: '⭐' } },
      })

      expect(screen.getByText('⭐')).toBeInTheDocument()
    })

    it('previews an uploaded file from its data URL', () => {
      renderPicker({
        pending: { kind: 'upload', file: new File(['x'], 'a.png', { type: 'image/png' }), previewUrl: 'data:image/png;base64,eA==' },
      })

      const img = screen.getByTestId('host-icon-preview-image')
      expect(img).toHaveAttribute('src', 'data:image/png;base64,eA==')
      expect(img).toHaveClass('max-w-none')
    })

    it('previews a selfh.st choice from its CDN preview with no referrer', () => {
      renderPicker({
        pending: {
          kind: 'set',
          request: { source: 'selfhst', reference: 'plex' },
          preview: { source: 'selfhst', url: 'https://cdn.example.test/plex.webp' },
        },
      })

      const img = screen.getByTestId('host-icon-preview-image')
      expect(img).toHaveAttribute('src', 'https://cdn.example.test/plex.webp')
      expect(img).toHaveAttribute('referrerpolicy', 'no-referrer')
      expect(img).toHaveClass('max-w-none')
    })

    it('shows the letter for a pending removal', () => {
      renderPicker({ pending: { kind: 'remove' } })

      expect(screen.getByText('J')).toBeInTheDocument()
    })

  })

  describe('dialog', () => {
    it('opens with four tabs in order, Library first', async () => {
      const user = userEvent.setup()
      renderPicker()

      const dialog = await openDialog(user)
      const tabs = within(dialog).getAllByRole('tab')
      expect(tabs.map((tab) => tab.textContent)).toEqual(['Library', 'Upload', 'Symbol', 'Emoji'])
      expect(tabs[0]).toHaveAttribute('aria-selected', 'true')
    })

    it('omits Remove icon when the host has no icon', async () => {
      const user = userEvent.setup()
      renderPicker()

      const dialog = await openDialog(user)
      expect(within(dialog).queryByRole('button', { name: /remove icon/i })).not.toBeInTheDocument()
    })

    it('sends a removal and closes when Remove icon is used', async () => {
      const user = userEvent.setup()
      const { onPendingChange } = renderPicker({
        pending: { kind: 'set', request: { source: 'emoji', emoji: '⭐' }, preview: { source: 'emoji', emoji: '⭐' } },
      })

      const dialog = await openDialog(user)
      await user.click(within(dialog).getByRole('button', { name: /remove icon/i }))

      expect(onPendingChange).toHaveBeenCalledWith({ kind: 'remove' })
      await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    })

    it('closes when the close button is used', async () => {
      const user = userEvent.setup()
      renderPicker()

      await openDialog(user)
      await user.click(screen.getByRole('button', { name: 'Close' }))

      await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    })
  })

  describe('library tab', () => {
    it('suggests the first result from the host name when the host has no icon', async () => {
      const user = userEvent.setup()
      renderPicker()

      await openDialog(user)

      expect(await screen.findByText('Suggested')).toBeInTheDocument()
      expect(api.searchIconLibrary).toHaveBeenCalledWith('Jellyfin Box', 24)
    })

    it('does not suggest anything for a host that already has an icon', async () => {
      const user = userEvent.setup()
      api.getHostIcon.mockResolvedValue({ host_uuid: 'h1', icon: { source: 'emoji', emoji: '🎁' }, updated_at: '' })
      renderPicker({ hostUuid: 'h1' })

      await openDialog(user)

      await screen.findByRole('button', { name: 'Jellyfin' })
      expect(screen.queryByText('Suggested')).not.toBeInTheDocument()
    })

    it('shows the CC BY 4.0 attribution with a link to selfh.st', async () => {
      const user = userEvent.setup()
      renderPicker()

      await openDialog(user)

      expect(await screen.findByText(/icons from/i)).toBeInTheDocument()
      expect(screen.getByText(/CC BY 4\.0/)).toBeInTheDocument()
      expect(screen.getByRole('link', { name: 'selfh.st' })).toHaveAttribute('href', 'https://selfh.st/icons/')
    })

    it('searches as the admin types and sends the chosen result as a selfh.st choice', async () => {
      const user = userEvent.setup()
      const { onPendingChange } = renderPicker()

      const dialog = await openDialog(user)
      const search = within(dialog).getByRole('searchbox')
      await user.clear(search)
      await user.type(search, 'plex')

      await waitFor(() => expect(api.searchIconLibrary).toHaveBeenLastCalledWith('plex', 24))
      await user.click(await screen.findByRole('button', { name: 'Plex' }))

      expect(onPendingChange).toHaveBeenCalledWith({
        kind: 'set',
        request: { source: 'selfhst', reference: 'plex' },
        preview: { source: 'selfhst', url: LIBRARY_RESULT.icons[1].preview_url },
      })
    })

    it('shows the unavailable message on 503 and keeps the other tabs usable', async () => {
      const user = userEvent.setup()
      api.searchIconLibrary.mockRejectedValue(httpError(503))
      renderPicker()

      const dialog = await openDialog(user)

      expect(await within(dialog).findByRole('alert')).toHaveTextContent(/can't be reached right now/i)
      await user.click(within(dialog).getByRole('tab', { name: 'Upload' }))
      expect(within(dialog).getByLabelText(/upload an image/i)).toBeInTheDocument()
    })

    it('shows a searching state while the first request is in flight', async () => {
      const user = userEvent.setup()
      api.searchIconLibrary.mockReturnValue(new Promise(() => {}))
      renderPicker()

      await openDialog(user)

      expect(await screen.findByRole('status')).toHaveTextContent('Searching')
    })

    it('shows an empty state when nothing matches', async () => {
      const user = userEvent.setup()
      api.searchIconLibrary.mockResolvedValue({ ...LIBRARY_RESULT, icons: [] })
      renderPicker()

      await openDialog(user)

      expect(await screen.findByText('No icons match that search.')).toBeInTheDocument()
    })

    it('sends no search for a blank query', async () => {
      const user = userEvent.setup()
      renderPicker({ hostName: '' })

      const dialog = await openDialog(user)
      await user.clear(within(dialog).getByRole('searchbox'))

      expect(api.searchIconLibrary).not.toHaveBeenCalled()
    })

    it('reports other library failures as an error state without the unavailable message', async () => {
      const user = userEvent.setup()
      api.searchIconLibrary.mockRejectedValue(httpError(500))
      renderPicker()

      await openDialog(user)

      await waitFor(() => expect(screen.queryByText(/can't be reached right now/i)).not.toBeInTheDocument())
    })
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

  describe('symbol tab', () => {
    async function openSymbolTab(user: ReturnType<typeof userEvent.setup>) {
      const dialog = await openDialog(user)
      await user.click(within(dialog).getByRole('tab', { name: 'Symbol' }))
      return dialog
    }

    it('prompts for a search before showing any symbol', async () => {
      const user = userEvent.setup()
      renderPicker()

      await openSymbolTab(user)

      expect(await screen.findByText(/type a word to search/i)).toBeInTheDocument()
      expect(screen.getByRole('button', { name: 'Use this icon' })).toBeDisabled()
    })

    it('says so when no symbol matches', async () => {
      const user = userEvent.setup()
      renderPicker()
      const dialog = await openSymbolTab(user)

      await user.type(within(dialog).getByRole('searchbox'), 'zzqxv')

      expect(await screen.findByText(/no symbols match/i)).toBeInTheDocument()
    })

    it('chooses a symbol with two colours and sends one Lucide choice', async () => {
      const user = userEvent.setup()
      const { onPendingChange } = renderPicker()
      const dialog = await openSymbolTab(user)

      await user.type(within(dialog).getByRole('searchbox'), 'gift')
      await user.click(await within(dialog).findByRole('button', { name: 'gift' }))
      fireEvent.change(within(dialog).getByLabelText(/foreground/i), { target: { value: '#ffffff' } })
      fireEvent.change(within(dialog).getByLabelText(/background/i), { target: { value: '#7c3aed' } })
      await user.click(within(dialog).getByRole('button', { name: 'Use this icon' }))

      expect(onPendingChange).toHaveBeenCalledWith(
        expect.objectContaining({
          kind: 'set',
          request: { source: 'lucide', lucide_name: 'gift', fg_color: '#ffffff', bg_color: '#7c3aed' },
        })
      )
    })

    it('shows a non-blocking hint for colours that are too close, and still allows the choice', async () => {
      const user = userEvent.setup()
      renderPicker()
      const dialog = await openSymbolTab(user)

      await user.type(within(dialog).getByRole('searchbox'), 'gift')
      await user.click(await within(dialog).findByRole('button', { name: 'gift' }))
      fireEvent.change(within(dialog).getByLabelText(/foreground/i), { target: { value: '#ffffff' } })
      fireEvent.change(within(dialog).getByLabelText(/background/i), { target: { value: '#fefefe' } })

      expect(within(dialog).getByText(/hard to tell apart/i)).toBeInTheDocument()
      expect(within(dialog).getByRole('button', { name: 'Use this icon' })).toBeEnabled()
    })

    it('does not show the contrast hint for a readable pair', async () => {
      const user = userEvent.setup()
      renderPicker()
      const dialog = await openSymbolTab(user)

      await user.type(within(dialog).getByRole('searchbox'), 'gift')
      await user.click(await within(dialog).findByRole('button', { name: 'gift' }))

      expect(within(dialog).queryByText(/hard to tell apart/i)).not.toBeInTheDocument()
    })

    it('starts from the saved Lucide icon of the host', async () => {
      const user = userEvent.setup()
      api.getHostIcon.mockResolvedValue({
        host_uuid: 'h1',
        icon: { source: 'lucide', lucide_name: 'house', fg_color: '#000000', bg_color: '#16a34a' },
        updated_at: '',
      })
      renderPicker({ hostUuid: 'h1' })
      await screen.findByRole('button', { name: /change icon/i })
      await waitFor(() => expect(api.getHostIcon).toHaveBeenCalled())

      const dialog = await openSymbolTab(user)

      expect(within(dialog).getByRole('button', { name: 'Use this icon' })).toBeEnabled()
      expect(within(dialog).getByLabelText(/foreground/i)).toHaveValue('#000000')
      expect(within(dialog).getByLabelText(/background/i)).toHaveValue('#16a34a')
    })
  })

  describe('emoji tab', () => {
    async function openEmojiTab(user: ReturnType<typeof userEvent.setup>) {
      const dialog = await openDialog(user)
      await user.click(within(dialog).getByRole('tab', { name: 'Emoji' }))
      return dialog
    }

    it('keeps only the first emoji of several', async () => {
      const user = userEvent.setup()
      renderPicker()
      const dialog = await openEmojiTab(user)

      await user.type(within(dialog).getByRole('textbox', { name: 'Emoji' }), '🎁🎁')

      expect(within(dialog).getByRole('textbox', { name: 'Emoji' })).toHaveValue('🎁')
    })

    it('sends the chosen emoji as one emoji choice', async () => {
      const user = userEvent.setup()
      const { onPendingChange } = renderPicker()
      const dialog = await openEmojiTab(user)

      await user.type(within(dialog).getByRole('textbox', { name: 'Emoji' }), '🎁')
      await user.click(within(dialog).getByRole('button', { name: 'Use this icon' }))

      expect(onPendingChange).toHaveBeenCalledWith({
        kind: 'set',
        request: { source: 'emoji', emoji: '🎁' },
        preview: { source: 'emoji', emoji: '🎁' },
      })
    })

    it('keeps the Use button disabled for text that is not an emoji', async () => {
      const user = userEvent.setup()
      renderPicker()
      const dialog = await openEmojiTab(user)

      await user.type(within(dialog).getByRole('textbox', { name: 'Emoji' }), 'a')

      expect(within(dialog).getByRole('button', { name: 'Use this icon' })).toBeDisabled()
    })

    it('starts from the saved emoji of the host', async () => {
      const user = userEvent.setup()
      api.getHostIcon.mockResolvedValue({ host_uuid: 'h1', icon: { source: 'emoji', emoji: '🏠' }, updated_at: '' })
      renderPicker({ hostUuid: 'h1' })
      await screen.findByText('🏠')

      const dialog = await openEmojiTab(user)

      expect(within(dialog).getByRole('textbox', { name: 'Emoji' })).toHaveValue('🏠')
    })
  })
})

describe('HostIconPicker import by link', () => {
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
