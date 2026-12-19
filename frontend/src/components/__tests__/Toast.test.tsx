import { render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'

import { ToastContainer } from '../Toast'

describe('ToastContainer z-index layering', () => {
  it('uses the z-[35] tier so toasts stay below modal dialogs (z-40 and up)', () => {
    render(<ToastContainer />)

    const container = screen.getByTestId('toast-container')

    expect(container).toHaveClass('z-[35]')
    expect(container).not.toHaveClass('z-50')
  })
})
