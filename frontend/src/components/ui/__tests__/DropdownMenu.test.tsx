import '@testing-library/jest-dom/vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, it, expect, vi } from 'vitest'

import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '../DropdownMenu'

const renderMenu = (onDuplicate: () => void, onDelete: () => void) =>
  render(
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <button type="button" aria-label="More actions">
          trigger
        </button>
      </DropdownMenuTrigger>
      <DropdownMenuContent>
        <DropdownMenuItem onSelect={onDuplicate}>Duplicate</DropdownMenuItem>
        <DropdownMenuSeparator />
        <DropdownMenuItem variant="danger" onSelect={onDelete}>
          Delete
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>,
  )

describe('DropdownMenu', () => {
  it('opens on trigger click and lists its items', async () => {
    const user = userEvent.setup()
    renderMenu(vi.fn(), vi.fn())

    expect(screen.queryByRole('menu')).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'More actions' }))

    expect(await screen.findByRole('menu')).toBeInTheDocument()
    expect(screen.getAllByRole('menuitem').map((item) => item.textContent)).toEqual(['Duplicate', 'Delete'])
  })

  it('calls the selected item handler and closes the menu', async () => {
    const user = userEvent.setup()
    const onDuplicate = vi.fn()
    renderMenu(onDuplicate, vi.fn())

    await user.click(screen.getByRole('button', { name: 'More actions' }))
    await user.click(await screen.findByRole('menuitem', { name: 'Duplicate' }))

    expect(onDuplicate).toHaveBeenCalledTimes(1)
    expect(screen.queryByRole('menu')).not.toBeInTheDocument()
  })

  it('is keyboard operable: arrow keys move focus and Enter selects', async () => {
    const user = userEvent.setup()
    const onDelete = vi.fn()
    renderMenu(vi.fn(), onDelete)

    screen.getByRole('button', { name: 'More actions' }).focus()
    await user.keyboard('{Enter}')
    await screen.findByRole('menu')
    await user.keyboard('{ArrowDown}{ArrowDown}{Enter}')

    expect(onDelete).toHaveBeenCalledTimes(1)
  })

  it('styles danger items with the error colour and leaves default items neutral', async () => {
    const user = userEvent.setup()
    renderMenu(vi.fn(), vi.fn())

    await user.click(screen.getByRole('button', { name: 'More actions' }))

    expect(await screen.findByRole('menuitem', { name: 'Delete' })).toHaveClass('text-error')
    expect(screen.getByRole('menuitem', { name: 'Duplicate' })).not.toHaveClass('text-error')
  })

  it('does not call a handler for a disabled item', async () => {
    const user = userEvent.setup()
    const onDuplicate = vi.fn()
    render(
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <button type="button">open</button>
        </DropdownMenuTrigger>
        <DropdownMenuContent>
          <DropdownMenuItem disabled onSelect={onDuplicate}>
            Duplicate
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>,
    )

    await user.click(screen.getByRole('button', { name: 'open' }))
    const item = await screen.findByRole('menuitem', { name: 'Duplicate' })
    await user.click(item)

    expect(item).toHaveAttribute('aria-disabled', 'true')
    expect(onDuplicate).not.toHaveBeenCalled()
  })
})
