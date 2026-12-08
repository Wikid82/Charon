import { useMutation, useQuery, useQueryClient, type QueryClient } from '@tanstack/react-query'

import {
  deleteHostIcon,
  getHostIcon,
  previewIconLink,
  searchIconLibrary,
  setHostIcon,
  uploadHostIcon,
} from '../api/hostIcons'
import { useDebouncedValue } from './useDebouncedValue'
import { ACCESSIBLE_HOSTS_QUERY_KEY } from './useLauncher'

import type { SetIconRequest } from '../api/hostIconTypes'


/** Debounce applied to library search text before a request is sent. */
const LIBRARY_SEARCH_DELAY_MS = 300
/** Default number of library results requested per search. */
const LIBRARY_RESULT_LIMIT = 24

/** Query key of a host's icon. */
export const hostIconQueryKey = (uuid: string | undefined) => ['host-icon', uuid] as const

/**
 * Invalidates every cache that shows a host's icon: its own icon query, the launcher's accessible hosts and the
 * uptime summary. The server-side uptime summary cache may still serve the old icon for up to 30 seconds.
 */
async function invalidateIconCaches(queryClient: QueryClient, uuid: string): Promise<void> {
  await Promise.all([
    queryClient.invalidateQueries({ queryKey: hostIconQueryKey(uuid) }),
    queryClient.invalidateQueries({ queryKey: ACCESSIBLE_HOSTS_QUERY_KEY }),
    queryClient.invalidateQueries({ queryKey: ['uptimeSummary'] }),
  ])
}

/**
 * Reads the icon of a proxy host. Disabled until a UUID exists, so the create form does not query.
 * @param uuid - Proxy host UUID, or undefined for a host that has not been saved yet
 */
export function useHostIcon(uuid: string | undefined) {
  return useQuery({
    queryKey: hostIconQueryKey(uuid),
    queryFn: () => getHostIcon(uuid as string),
    enabled: !!uuid,
  })
}

/**
 * Fetches the crop preview of an icon link. One request per mount. Not retried, not cached after unmount, and
 * cancelled when the crop step unmounts.
 * @param url - https image link, already trimmed
 */
export function useIconLinkPreview(url: string) {
  return useQuery({
    queryKey: ['host-icon-link-preview', url],
    queryFn: ({ signal }) => previewIconLink(url, signal),
    retry: false,
    gcTime: 0,
    staleTime: Infinity,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    refetchOnMount: false,
  })
}

/**
 * Searches the selfh.st library. The search text is debounced, and no request is sent for blank text.
 * The library is not retried on failure, so a 503 "unavailable" answer is shown at once.
 * @param query - Search text as typed
 */
export function useIconLibrarySearch(query: string) {
  const debounced = useDebouncedValue(query.trim(), LIBRARY_SEARCH_DELAY_MS)
  return useQuery({
    queryKey: ['host-icon-library', debounced, LIBRARY_RESULT_LIMIT],
    queryFn: () => searchIconLibrary(debounced, LIBRARY_RESULT_LIMIT),
    enabled: debounced.length > 0,
    retry: false,
    staleTime: 5 * 60 * 1000,
  })
}

/**
 * Mutations that set, upload or remove a proxy host's icon. Each one invalidates the icon caches on success.
 */
export function useHostIconMutations() {
  const queryClient = useQueryClient()

  const setMutation = useMutation({
    mutationFn: ({ uuid, request }: { uuid: string; request: SetIconRequest }) => setHostIcon(uuid, request),
    onSuccess: (_data, { uuid }) => invalidateIconCaches(queryClient, uuid),
  })

  const uploadMutation = useMutation({
    mutationFn: ({ uuid, file }: { uuid: string; file: File }) => uploadHostIcon(uuid, file),
    onSuccess: (_data, { uuid }) => invalidateIconCaches(queryClient, uuid),
  })

  const removeMutation = useMutation({
    mutationFn: (uuid: string) => deleteHostIcon(uuid),
    onSuccess: (_data, uuid) => invalidateIconCaches(queryClient, uuid),
  })

  return {
    setIcon: setMutation.mutateAsync,
    uploadIcon: uploadMutation.mutateAsync,
    removeIcon: removeMutation.mutateAsync,
    isSaving: setMutation.isPending || uploadMutation.isPending || removeMutation.isPending,
  }
}
