import { AxiosError, type AxiosResponse } from 'axios'
import { describe, it, expect, vi, beforeEach } from 'vitest'

import client from '../client'
import { duplicateProxyHost, getProxyHostDuplicateFailure } from '../proxyHosts'

vi.mock('../client', () => ({
  default: {
    get: vi.fn(),
    post: vi.fn(),
    put: vi.fn(),
    delete: vi.fn(),
  },
}))

/** Builds the AxiosError a failed request throws, with the given status and JSON body. */
const axiosFailure = (status: number, data: unknown): AxiosError =>
  new AxiosError('failed', 'ERR_BAD_REQUEST', undefined, undefined, {
    status,
    data,
    statusText: '',
    headers: {},
    config: { headers: {} },
  } as AxiosResponse)

describe('duplicateProxyHost', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('posts an empty body when no name is given and returns the copy', async () => {
    const copy = { uuid: 'copy-1', enabled: false, domain_names: 'copy.example.com' }
    vi.mocked(client.post).mockResolvedValueOnce({ data: copy })

    const result = await duplicateProxyHost('src-1')

    expect(client.post).toHaveBeenCalledWith('/proxy-hosts/src-1/duplicate', {})
    expect(result).toEqual(copy)
  })

  it('sends the given name in the body', async () => {
    vi.mocked(client.post).mockResolvedValueOnce({ data: { uuid: 'copy-2' } })

    await duplicateProxyHost('src-1', 'Plex (copy)')

    expect(client.post).toHaveBeenCalledWith('/proxy-hosts/src-1/duplicate', { name: 'Plex (copy)' })
  })

  it('sends an empty name as given rather than dropping it', async () => {
    vi.mocked(client.post).mockResolvedValueOnce({ data: { uuid: 'copy-3' } })

    await duplicateProxyHost('src-1', '')

    expect(client.post).toHaveBeenCalledWith('/proxy-hosts/src-1/duplicate', { name: '' })
  })

  it('propagates request failures', async () => {
    const failure = axiosFailure(404, { error: 'proxy host not found' })
    vi.mocked(client.post).mockRejectedValueOnce(failure)

    await expect(duplicateProxyHost('missing')).rejects.toBe(failure)
  })
})

describe('getProxyHostDuplicateFailure', () => {
  it.each([
    'duplicate_name_unavailable',
    'duplicate_source_domain_invalid',
    'duplicate_source_changed',
  ] as const)('returns the 409 error code %s', (code) => {
    expect(getProxyHostDuplicateFailure(axiosFailure(409, { error: 'x', error_code: code }))).toBe(code)
  })

  it('returns not_found for a 404 with no error code', () => {
    expect(getProxyHostDuplicateFailure(axiosFailure(404, { error: 'proxy host not found' }))).toBe('not_found')
  })

  it('ignores a 409 code it does not know', () => {
    expect(getProxyHostDuplicateFailure(axiosFailure(409, { error_code: 'something_else' }))).toBeUndefined()
  })

  it('returns undefined for other statuses', () => {
    expect(getProxyHostDuplicateFailure(axiosFailure(500, { error: 'boom' }))).toBeUndefined()
  })

  it('returns undefined for values that are not request errors', () => {
    expect(getProxyHostDuplicateFailure(new Error('network down'))).toBeUndefined()
    expect(getProxyHostDuplicateFailure('nope')).toBeUndefined()
  })
})
