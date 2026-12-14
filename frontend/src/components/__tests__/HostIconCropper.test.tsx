import { render, screen, waitFor, fireEvent } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, it, expect, vi, beforeEach } from 'vitest'

import { cropToSquarePng } from '../../utils/iconCrop'
import HostIconCropper, { type HostIconCropperProps } from '../HostIconCropper'

import type { CropperProps } from 'react-easy-crop'

/** Props the stub received on its latest render, read by the tests. */
let lastCropperProps: Partial<CropperProps> | null = null

vi.mock('react-easy-crop', () => ({
  default: (props: Partial<CropperProps>) => {
    lastCropperProps = props
    return (
      <button type="button" onClick={() => props.onCropComplete?.({ x: 0, y: 0, width: 0, height: 0 }, { x: 0, y: 0, width: 100, height: 100 })}>
        Frame the image
      </button>
    )
  },
}))

vi.mock('../../utils/iconCrop', () => ({
  cropToSquarePng: vi.fn(),
}))

const cropMock = vi.mocked(cropToSquarePng)
const CROPPED = { file: new File(['png'], 'icon.png', { type: 'image/png' }), previewUrl: 'data:image/png;base64,AAA' }

function mountCropper(overrides: Partial<HostIconCropperProps> = {}) {
  const props: HostIconCropperProps = {
    imageSrc: 'data:image/png;base64,eA==',
    onConfirm: vi.fn(),
    onBack: vi.fn(),
    ...overrides,
  }
  render(<HostIconCropper {...props} />)
  return props
}

describe('HostIconCropper', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    lastCropperProps = null
    cropMock.mockResolvedValue(CROPPED)
  })

  it('keeps the confirm button disabled until the framing area is known', async () => {
    mountCropper()

    expect(screen.getByRole('button', { name: 'Use this icon' })).toBeDisabled()
    await userEvent.click(screen.getByRole('button', { name: 'Frame the image' }))
    expect(screen.getByRole('button', { name: 'Use this icon' })).toBeEnabled()
  })

  it('passes a 1:1 aspect, the zoom limits and the image to the cropper', () => {
    mountCropper({ imageSrc: 'data:image/png;base64,eA==' })

    expect(lastCropperProps).toMatchObject({
      image: 'data:image/png;base64,eA==',
      aspect: 1,
      minZoom: 1,
      maxZoom: 4,
      cropShape: 'rect',
      keyboardStep: 10,
    })
  })

  it('labels the crop area and links it to the instructions', () => {
    mountCropper()

    const instructions = screen.getByText(/arrow keys/i)
    const cropperProps = lastCropperProps?.cropperProps as Record<string, string>
    expect(cropperProps['aria-label']).toBe('Icon framing area')
    expect(cropperProps['aria-describedby']).toBe(instructions.id)
    expect(instructions.id).not.toBe('')
  })

  it('labels the zoom slider Zoom and reports its value as a percentage', async () => {
    mountCropper()

    const zoom = screen.getByRole('slider', { name: 'Zoom' })
    expect(zoom).toHaveAttribute('min', '1')
    expect(zoom).toHaveAttribute('max', '4')
    expect(zoom).toHaveAttribute('aria-valuetext', '100%')

    fireEvent.change(zoom, { target: { value: '2.5' } })

    expect(zoom).toHaveAttribute('aria-valuetext', '250%')
    expect(zoom).toHaveValue('2.5')
  })

  it('crops the framed square and hands the result to onConfirm', async () => {
    const user = userEvent.setup()
    const props = mountCropper({ imageSrc: 'data:image/png;base64,eA==' })

    await user.click(screen.getByRole('button', { name: 'Frame the image' }))
    await user.click(screen.getByRole('button', { name: 'Use this icon' }))

    await waitFor(() => expect(props.onConfirm).toHaveBeenCalledWith(CROPPED))
    expect(cropMock).toHaveBeenCalledWith('data:image/png;base64,eA==', { x: 0, y: 0, width: 100, height: 100 })
  })

  it('disables confirm while the crop is running', async () => {
    const user = userEvent.setup()
    cropMock.mockReturnValue(new Promise(() => {}))
    mountCropper()

    await user.click(screen.getByRole('button', { name: 'Frame the image' }))
    await user.click(screen.getByRole('button', { name: 'Use this icon' }))

    await waitFor(() => expect(screen.getByRole('button', { name: 'Use this icon' })).toBeDisabled())
  })

  it('shows the crop failure and stays on the step when the crop is rejected', async () => {
    const user = userEvent.setup()
    const props = mountCropper()
    cropMock.mockRejectedValue(new Error('canvas could not be encoded as PNG'))

    await user.click(screen.getByRole('button', { name: 'Frame the image' }))
    await user.click(screen.getByRole('button', { name: 'Use this icon' }))

    expect(await screen.findByRole('alert')).toHaveTextContent('The image could not be cropped.')
    expect(props.onConfirm).not.toHaveBeenCalled()
    expect(screen.getByRole('button', { name: 'Use this icon' })).toBeEnabled()
  })

  it('calls onBack from the Back button', async () => {
    const user = userEvent.setup()
    const props = mountCropper()

    await user.click(screen.getByRole('button', { name: 'Back' }))

    expect(props.onBack).toHaveBeenCalledTimes(1)
    expect(props.onConfirm).not.toHaveBeenCalled()
  })
})
