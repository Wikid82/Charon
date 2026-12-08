import { isAxiosError } from 'axios'

import client from './client'

import type { HostIconResponse, IconLibraryResult, IconLinkPreviewResponse, SetIconRequest } from './hostIconTypes'

/**
 * Searches the selfh.st icon library. Rejects with a 503 Axios error when the library cannot be reached.
 * @param q - Search text (1 to 64 characters after trimming)
 * @param limit - Maximum number of results; the server clamps it to 1..50
 */
export const searchIconLibrary = async (q: string, limit: number): Promise<IconLibraryResult> => {
  const { data } = await client.get<IconLibraryResult>('/host-icons/library', { params: { q, limit } })
  return data
}

/**
 * Fetches the icon of a proxy host.
 * @param uuid - Proxy host UUID
 * @returns The icon response, or null when the host has no icon
 */
export const getHostIcon = async (uuid: string): Promise<HostIconResponse | null> => {
  try {
    const { data } = await client.get<HostIconResponse>(`/proxy-hosts/${uuid}/icon`)
    return data
  } catch (err) {
    if (isAxiosError(err) && err.response?.status === 404) {
      return null
    }
    throw err
  }
}

/**
 * Sets a selfh.st, Lucide or emoji icon. One PUT covers all three sources.
 * @param uuid - Proxy host UUID
 * @param request - Source and its fields
 */
export const setHostIcon = async (uuid: string, request: SetIconRequest): Promise<HostIconResponse> => {
  const { data } = await client.put<HostIconResponse>(`/proxy-hosts/${uuid}/icon`, request)
  return data
}

/**
 * Uploads an image icon. The server re-validates and re-encodes the file; the client check is only a fast path.
 * @param uuid - Proxy host UUID
 * @param file - Image file, submitted in the multipart field `icon`
 */
export const uploadHostIcon = async (uuid: string, file: File): Promise<HostIconResponse> => {
  const form = new FormData()
  form.append('icon', file)
  const { data } = await client.post<HostIconResponse>(`/proxy-hosts/${uuid}/icon`, form)
  return data
}

/**
 * Asks the server to download an https image link and return its normalized PNG. Nothing is stored.
 * @param url - https image link, already trimmed
 * @param signal - aborts the request (Back, dialog closed)
 */
export const previewIconLink = async (url: string, signal?: AbortSignal): Promise<IconLinkPreviewResponse> => {
  const { data } = await client.post<IconLinkPreviewResponse>('/host-icons/link-preview', { url }, { signal })
  return data
}

/**
 * Removes a host's icon. Idempotent on the server.
 * @param uuid - Proxy host UUID
 */
export const deleteHostIcon = async (uuid: string): Promise<void> => {
  await client.delete(`/proxy-hosts/${uuid}/icon`)
}
