import { fireEvent, render, screen } from '@testing-library/react'
import { describe, it, expect } from 'vitest'

import LauncherTile from '../LauncherTile'

import type { AccessibleHost } from '../../api/launcher'

const UPLOAD_URL = '/api/v1/auth/host-icons/6f1c0000-0000-4000-8000-000000000000?v=abcdef012345'

const host = (overrides: Partial<AccessibleHost> = {}): AccessibleHost => ({
  uuid: '6f1c0000-0000-4000-8000-000000000001',
  name: 'Audiobooks',
  url: 'https://audiobooks.example.com',
  icon: null,
  ...overrides,
})

describe('LauncherTile', () => {
  it('links the host name to its launch address', () => {
    render(<LauncherTile host={host()} />)

    const link = screen.getByRole('link', { name: 'Audiobooks' })
    expect(link).toHaveAttribute('href', 'https://audiobooks.example.com')
  })

  it('does not render a link when the launch address is not http or https', () => {
    render(<LauncherTile host={host({ url: 'javascript:alert(1)' })} />)

    expect(screen.queryByRole('link')).not.toBeInTheDocument()
    expect(screen.getByText('Audiobooks')).toBeInTheDocument()
  })

  it('shows the first letter of the name when the host has no icon', () => {
    render(<LauncherTile host={host({ name: 'recipes', icon: null })} />)

    expect(screen.getByText('R')).toBeInTheDocument()
  })

  it('keeps the name as the accessible link text, not the letter fallback', () => {
    render(<LauncherTile host={host({ name: 'Recipes', icon: null })} />)

    expect(screen.getByRole('link', { name: 'Recipes' })).toBeInTheDocument()
  })

  it('shows the letter fallback when the uploaded image fails to load', () => {
    render(
      <LauncherTile
        host={host({ name: 'Jellyfin', icon: { source: 'upload', url: UPLOAD_URL } })}
      />
    )

    const image = screen.getByTestId('host-icon-image')
    expect(image).toHaveAttribute('src', UPLOAD_URL)

    fireEvent.error(image)

    expect(screen.queryByTestId('host-icon-image')).not.toBeInTheDocument()
    expect(screen.getByText('J')).toBeInTheDocument()
  })

  it('shows the letter fallback for an unknown Lucide name', async () => {
    render(
      <LauncherTile
        host={host({
          name: 'Garden',
          icon: { source: 'lucide', lucide_name: 'not-a-real-icon', fg_color: '#ffffff', bg_color: '#000000' },
        })}
      />
    )

    expect(await screen.findByText('G')).toBeInTheDocument()
  })

  it('renders an emoji icon as text and hides it from assistive technology', () => {
    render(<LauncherTile host={host({ name: 'Recipes', icon: { source: 'emoji', emoji: '🍲' } })} />)

    expect(screen.getByText('🍲')).toBeInTheDocument()
    expect(screen.getByText('🍲')).toHaveAttribute('aria-hidden', 'true')
    expect(screen.queryByText('R')).not.toBeInTheDocument()
  })
})
