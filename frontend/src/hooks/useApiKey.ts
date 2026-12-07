import { useMutation, useQueryClient } from '@tanstack/react-query'

import { type ApiKeyMetadata, regenerateApiKey, revokeApiKey } from '../api/users'

/**
 * Generates or replaces the signed-in user's API key.
 *
 * The full key is handed to `onIssued` and removed from the mutation result, so it never
 * enters the React Query cache. The caller owns the plaintext and must drop it on close.
 */
export function useRegenerateApiKey(onIssued: (apiKey: string) => void) {
  const queryClient = useQueryClient()
  return useMutation<ApiKeyMetadata, Error, void>({
    mutationFn: async () => {
      const { api_key, api_key_prefix, api_key_created_at } = await regenerateApiKey()
      onIssued(api_key)
      return { api_key_prefix, api_key_created_at }
    },
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ['profile'] }),
  })
}

/** Revokes the signed-in user's API key. */
export function useRevokeApiKey() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: revokeApiKey,
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ['profile'] }),
  })
}
