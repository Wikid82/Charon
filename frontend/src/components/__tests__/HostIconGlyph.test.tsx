import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { describe, it, expect } from 'vitest'

import HostIconGlyph from '../HostIconGlyph'

/** Waits until the lazily loaded Lucide glyph has replaced the placeholder box. Only the glyph box sets a foreground colour. */
async function waitForGlyph(): Promise<void> {
  await waitFor(() => expect(screen.getByTestId('host-icon-box')).toHaveStyle({ color: '#ffffff' }))
}

const IMAGE_URL = '/api/v1/auth/host-icons/6f1c0000-0000-4000-8000-000000000000?v=abcdef012345'

describe('HostIconGlyph', () => {
  it('shows the first letter of the name when there is no icon', () => {
    render(<HostIconGlyph icon={null} size={64} name="jellyfin" />)

    expect(screen.getByText('J')).toBeInTheDocument()
  })

  it('shows the first grapheme uppercased for an emoji-led name', () => {
    render(<HostIconGlyph icon={undefined} size={40} name="🎁 gifts" />)

    expect(screen.getByText('🎁')).toBeInTheDocument()
  })

  it('renders the custom fallback instead of the letter', () => {
    render(<HostIconGlyph icon={null} size={24} name="x" fallback={<span>custom</span>} />)

    expect(screen.getByText('custom')).toBeInTheDocument()
    expect(screen.queryByText('X')).not.toBeInTheDocument()
  })

  it('renders nothing when the fallback is null', () => {
    render(<HostIconGlyph icon={null} size={24} name="x" fallback={null} />)

    expect(screen.queryByTestId('host-icon-box')).not.toBeInTheDocument()
    expect(screen.queryByText('X')).not.toBeInTheDocument()
  })

  it('draws an image icon from the same-origin host-icons path with empty alt text', () => {
    render(<HostIconGlyph icon={{ source: 'upload', url: IMAGE_URL }} size={64} name="x" />)

    const img = screen.getByTestId('host-icon-image')
    expect(img).toHaveAttribute('src', IMAGE_URL)
    expect(img).toHaveAttribute('alt', '')
    expect(img).toHaveAttribute('width', '64')
    expect(img).toHaveClass('max-w-none')
  })

  it('falls back to the letter when the image fails to load', () => {
    render(<HostIconGlyph icon={{ source: 'selfhst', url: IMAGE_URL, source_ref: 'jellyfin' }} size={64} name="Jelly" />)

    fireEvent.error(screen.getByTestId('host-icon-image'))

    expect(screen.queryByTestId('host-icon-image')).not.toBeInTheDocument()
    expect(screen.getByText('J')).toBeInTheDocument()
  })

  it('never renders an image whose URL is outside the host-icons path', () => {
    render(<HostIconGlyph icon={{ source: 'upload', url: 'https://cdn.example.test/evil.png' }} size={64} name="Safe" />)

    expect(screen.queryByTestId('host-icon-image')).not.toBeInTheDocument()
    expect(screen.getByText('S')).toBeInTheDocument()
  })

  it('draws a Lucide icon in the chosen colours once its module loads', async () => {
    render(
      <HostIconGlyph
        icon={{ source: 'lucide', lucide_name: 'gift', fg_color: '#ffffff', bg_color: '#7c3aed' }}
        size={64}
        name="Gifts"
      />
    )

    await waitForGlyph()
    expect(screen.getByTestId('host-icon-box')).toHaveStyle({ backgroundColor: '#7c3aed', color: '#ffffff' })
  })

  it('renders the fallback for a Lucide name that is not bundled', async () => {
    render(
      <HostIconGlyph
        icon={{ source: 'lucide', lucide_name: '../x', fg_color: '#ffffff', bg_color: '#7c3aed' }}
        size={64}
        name="Traversal"
      />
    )

    expect(await screen.findByText('T')).toBeInTheDocument()
    expect(screen.queryByTestId('host-icon-box')).toHaveTextContent('T')
  })

  it.each(['constructor', '__proto__', 'toString'])('treats the prototype-style name %s as unknown', async (name) => {
    render(
      <HostIconGlyph icon={{ source: 'lucide', lucide_name: name, fg_color: '#ffffff', bg_color: '#7c3aed' }} size={64} name="Proto" />
    )

    expect(await screen.findByText('P')).toBeInTheDocument()
  })

  it('replaces a malformed colour with the default instead of applying it as CSS', async () => {
    render(
      <HostIconGlyph
        icon={{ source: 'lucide', lucide_name: 'gift', fg_color: 'red;background:url(x)', bg_color: '#zzzzzz' }}
        size={64}
        name="Gifts"
      />
    )

    await waitForGlyph()
    expect(screen.getByTestId('host-icon-box')).toHaveStyle({ backgroundColor: '#4f46e5', color: '#ffffff' })
    expect(screen.getByTestId('host-icon-box').getAttribute('style')).not.toContain('url(')
  })

  it('shows the emoji as aria-hidden text', () => {
    render(<HostIconGlyph icon={{ source: 'emoji', emoji: '🎁' }} size={64} name="Gifts" />)

    expect(screen.getByText('🎁')).toHaveAttribute('aria-hidden', 'true')
    expect(screen.queryByTestId('host-icon-image')).not.toBeInTheDocument()
  })

  it('keeps hostile emoji text inert with no markup created', () => {
    const hostile = '<script>alert(1)</script><img src=x onerror=alert(1)>'
    render(<HostIconGlyph icon={{ source: 'emoji', emoji: hostile }} size={40} name="x" />)

    expect(screen.getByText(hostile)).toBeInTheDocument()
    expect(screen.queryByTestId('host-icon-image')).not.toBeInTheDocument()
  })

  it('renders an oversized emoji string inside its clipped box', () => {
    const oversized = '🎁'.repeat(500)
    render(<HostIconGlyph icon={{ source: 'emoji', emoji: oversized }} size={24} name="x" />)

    expect(screen.getByText(oversized)).toBeInTheDocument()
    expect(screen.getByTestId('host-icon-box')).toHaveClass('overflow-hidden')
  })

  it('shows the letter for an unknown source from an older or newer server', () => {
    render(<HostIconGlyph icon={{ source: 'future-kind' as 'emoji', emoji: '' }} size={24} name="Future" />)

    expect(screen.getByText('F')).toBeInTheDocument()
  })
})
