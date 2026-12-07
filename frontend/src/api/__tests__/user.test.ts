import { beforeEach, describe, expect, it, vi } from 'vitest'

import client from '../client'
import { getProfile, regenerateApiKey, revokeApiKey, updateProfile } from '../users'

vi.mock('../client', () => ({
  default: {
    get: vi.fn(),
    post: vi.fn(),
    delete: vi.fn(),
  },
}))

describe('user api', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('fetches profile with API key metadata and never the key value', async () => {
    vi.mocked(client.get).mockResolvedValueOnce({
      data: {
        id: 1,
        email: 'admin@example.com',
        name: 'Admin',
        role: 'admin',
        has_api_key: true,
        api_key_prefix: 'charon_Ab3dE',
        api_key_created_at: '2026-02-25T00:00:00Z',
        api_key_last_used_at: null,
        auth_method: 'session',
      },
    })

    const profile = await getProfile()

    expect(client.get).toHaveBeenCalledWith('/user/profile')
    expect(profile.has_api_key).toBe(true)
    expect(profile.api_key_prefix).toBe('charon_Ab3dE')
    expect(profile.api_key_last_used_at).toBeNull()
    expect(profile.auth_method).toBe('session')
    expect(profile).not.toHaveProperty('api_key')
  })

  it('generates API key and returns the full key with its metadata', async () => {
    vi.mocked(client.post).mockResolvedValueOnce({
      data: {
        api_key: 'charon_abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQ',
        api_key_prefix: 'charon_abcde',
        api_key_created_at: '2026-02-25T00:00:00Z',
      },
    })

    const result = await regenerateApiKey()

    expect(client.post).toHaveBeenCalledWith('/user/api-key')
    expect(result.api_key).toBe('charon_abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQ')
    expect(result.api_key_prefix).toBe('charon_abcde')
    expect(result.api_key_created_at).toBe('2026-02-25T00:00:00Z')
  })

  it('revokes the API key with DELETE /user/api-key', async () => {
    vi.mocked(client.delete).mockResolvedValueOnce({ data: { has_api_key: false } })

    const result = await revokeApiKey()

    expect(client.delete).toHaveBeenCalledWith('/user/api-key')
    expect(result).toEqual({ has_api_key: false })
  })

  it('updates profile with optional current password', async () => {
    vi.mocked(client.post).mockResolvedValueOnce({ data: { message: 'ok' } })

    await updateProfile({
      name: 'Updated Name',
      email: 'updated@example.com',
      current_password: 'current-password',
    })

    expect(client.post).toHaveBeenCalledWith('/user/profile', {
      name: 'Updated Name',
      email: 'updated@example.com',
      current_password: 'current-password',
    })
  })
})
