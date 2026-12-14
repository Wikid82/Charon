import { describe, it, expect, vi, beforeEach } from 'vitest'

import client from '../client'
import { getAccessibleHosts, type AccessibleHostsResponse } from '../launcher'

vi.mock('../client', () => ({
  default: {
    get: vi.fn(),
  },
}))

const mockedGet = vi.mocked(client.get)

describe('getAccessibleHosts', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('requests the accessible-hosts endpoint and returns the hosts in server order', async () => {
    const response: AccessibleHostsResponse = {
      hosts: [
        { uuid: 'a-uuid', name: 'Audiobooks', url: 'https://audio.example.com', icon: null },
        {
          uuid: 'b-uuid',
          name: 'Recipes',
          url: 'http://recipes.example.com',
          icon: { source: 'emoji', emoji: '🍲' },
        },
      ],
      permission_mode: 'deny_all',
    }
    mockedGet.mockResolvedValueOnce({ data: response })

    const hosts = await getAccessibleHosts()

    expect(mockedGet).toHaveBeenCalledWith('/auth/accessible-hosts')
    expect(hosts).toEqual(response.hosts)
  })

  it('returns an empty list when the user has no granted apps', async () => {
    mockedGet.mockResolvedValueOnce({ data: { hosts: [], permission_mode: 'deny_all' } })

    await expect(getAccessibleHosts()).resolves.toEqual([])
  })

  it('propagates request failures', async () => {
    const failure = new Error('network down')
    mockedGet.mockRejectedValueOnce(failure)

    await expect(getAccessibleHosts()).rejects.toBe(failure)
  })
})
