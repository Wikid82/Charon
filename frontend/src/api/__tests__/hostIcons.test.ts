import { AxiosError, type AxiosResponse } from 'axios'
import { describe, it, expect, vi, beforeEach } from 'vitest'

import client from '../client'
import {
  deleteHostIcon,
  getHostIcon,
  previewIconLink,
  searchIconLibrary,
  setHostIcon,
  uploadHostIcon,
} from '../hostIcons'

vi.mock('../client', () => ({
  default: {
    get: vi.fn(),
    post: vi.fn(),
    put: vi.fn(),
    delete: vi.fn(),
  },
}))

const mockedClient = client as unknown as {
  get: ReturnType<typeof vi.fn>
  post: ReturnType<typeof vi.fn>
  put: ReturnType<typeof vi.fn>
  delete: ReturnType<typeof vi.fn>
}

const httpError = (status: number): AxiosError => {
  const response = { status, data: {} } as AxiosResponse
  return new AxiosError('request failed', 'ERR_BAD_RESPONSE', undefined, undefined, response)
}

describe('hostIcons api', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('searches the library with q and limit query parameters', async () => {
    const result = { icons: [], attribution: { text: 'Icons from selfh.st', license: 'CC BY 4.0', url: 'https://selfh.st/icons/' } }
    mockedClient.get.mockResolvedValueOnce({ data: result })

    await expect(searchIconLibrary('jelly', 5)).resolves.toEqual(result)
    expect(mockedClient.get).toHaveBeenCalledWith('/host-icons/library', { params: { q: 'jelly', limit: 5 } })
  })

  it('returns the current icon of a host', async () => {
    const body = { host_uuid: 'h1', icon: { source: 'emoji', emoji: '🎁' }, updated_at: '2026-12-07T00:00:00Z' }
    mockedClient.get.mockResolvedValueOnce({ data: body })

    await expect(getHostIcon('h1')).resolves.toEqual(body)
    expect(mockedClient.get).toHaveBeenCalledWith('/proxy-hosts/h1/icon')
  })

  it('maps a 404 on the icon route to null', async () => {
    mockedClient.get.mockRejectedValueOnce(httpError(404))

    await expect(getHostIcon('h1')).resolves.toBeNull()
  })

  it('rethrows other icon read failures', async () => {
    const failure = httpError(500)
    mockedClient.get.mockRejectedValueOnce(failure)

    await expect(getHostIcon('h1')).rejects.toBe(failure)
  })

  it('rethrows non-HTTP failures from the icon read', async () => {
    const failure = new Error('network down')
    mockedClient.get.mockRejectedValueOnce(failure)

    await expect(getHostIcon('h1')).rejects.toBe(failure)
  })

  it('sends one PUT body for a Lucide icon', async () => {
    const request = { source: 'lucide', lucide_name: 'gift', fg_color: '#ffffff', bg_color: '#7c3aed' } as const
    mockedClient.put.mockResolvedValueOnce({ data: { host_uuid: 'h1', icon: request, updated_at: '' } })

    await setHostIcon('h1', request)
    expect(mockedClient.put).toHaveBeenCalledWith('/proxy-hosts/h1/icon', request)
  })

  it('sends a selfh.st reference through the same PUT route', async () => {
    const request = { source: 'selfhst', reference: 'jellyfin' } as const
    mockedClient.put.mockResolvedValueOnce({ data: {} })

    await setHostIcon('h1', request)
    expect(mockedClient.put).toHaveBeenCalledWith('/proxy-hosts/h1/icon', request)
  })

  it('uploads the file in the multipart field icon', async () => {
    const file = new File([new Uint8Array([1, 2, 3])], 'icon.png', { type: 'image/png' })
    mockedClient.post.mockResolvedValueOnce({ data: {} })

    await uploadHostIcon('h1', file)

    const [url, body] = mockedClient.post.mock.calls[0] as [string, FormData]
    expect(url).toBe('/proxy-hosts/h1/icon')
    expect(body).toBeInstanceOf(FormData)
    expect(body.get('icon')).toBeInstanceOf(File)
  })

  it('posts the link to the preview endpoint with the abort signal and returns the data URL', async () => {
    const controller = new AbortController()
    mockedClient.post.mockResolvedValueOnce({ data: { data_url: 'data:image/png;base64,AAAA' } })

    await expect(previewIconLink('https://example.com/logo.png', controller.signal)).resolves.toEqual({
      data_url: 'data:image/png;base64,AAAA',
    })
    expect(mockedClient.post).toHaveBeenCalledWith(
      '/host-icons/link-preview',
      { url: 'https://example.com/logo.png' },
      { signal: controller.signal }
    )
  })

  it('propagates a preview failure to the caller', async () => {
    mockedClient.post.mockRejectedValueOnce(httpError(502))

    await expect(previewIconLink('https://example.com/logo.png')).rejects.toBeInstanceOf(AxiosError)
  })

  it('deletes the icon of a host', async () => {
    mockedClient.delete.mockResolvedValueOnce({ data: {} })

    await deleteHostIcon('h1')
    expect(mockedClient.delete).toHaveBeenCalledWith('/proxy-hosts/h1/icon')
  })
})
