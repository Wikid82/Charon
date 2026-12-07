import { describe, expect, it, vi, afterEach } from 'vitest'

import client from '../client'
import { getForwardAuthStatus, setForwardAuthCookieDomain, startForwardAuthSession } from '../forwardAuth'

describe('forwardAuth API client', () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('reads the settings from the admin status route', async () => {
    const status = { cookie_domain: '', public_url: '', ready: false, problems: [], protected_hosts: 0 }
    const getSpy = vi.spyOn(client, 'get').mockResolvedValueOnce({ data: status })

    await expect(getForwardAuthStatus()).resolves.toEqual(status)
    expect(getSpy).toHaveBeenCalledWith('/security/forward-auth')
  })

  it('sends the cookie domain as snake_case JSON', async () => {
    const status = { cookie_domain: 'example.com', public_url: '', ready: false, problems: [], protected_hosts: 0 }
    const putSpy = vi.spyOn(client, 'put').mockResolvedValueOnce({ data: status })

    await expect(setForwardAuthCookieDomain('example.com')).resolves.toEqual(status)
    expect(putSpy).toHaveBeenCalledWith('/security/forward-auth', { cookie_domain: 'example.com' })
  })

  it('posts rd when the user asked for a page', async () => {
    const postSpy = vi.spyOn(client, 'post').mockResolvedValueOnce({ data: { redirect: 'https://app.example.com/' } })

    await expect(startForwardAuthSession('https://app.example.com/')).resolves.toEqual({
      redirect: 'https://app.example.com/',
    })
    expect(postSpy).toHaveBeenCalledWith('/auth/forward-auth/session', { rd: 'https://app.example.com/' })
  })

  it('posts an empty body when there is no rd', async () => {
    const postSpy = vi.spyOn(client, 'post').mockResolvedValueOnce({ data: { redirect: null } })

    await expect(startForwardAuthSession()).resolves.toEqual({ redirect: null })
    expect(postSpy).toHaveBeenCalledWith('/auth/forward-auth/session', {})
  })
})
