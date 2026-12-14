import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query';

import {
  getProxyHosts,
  createProxyHost,
  updateProxyHost,
  deleteProxyHost,
  bulkUpdateACL,
  bulkUpdateSecurityHeaders,
  bulkUpdateGroup,
  duplicateProxyHost,
  getProxyHostDuplicateFailure,
  type ProxyHost
} from '../api/proxyHosts';

export const QUERY_KEY = ['proxy-hosts'];

export function useProxyHosts() {
  const queryClient = useQueryClient();

  const query = useQuery({
    queryKey: QUERY_KEY,
    queryFn: getProxyHosts,
  });

  const createMutation = useMutation({
    mutationFn: (host: Partial<ProxyHost>) => createProxyHost(host),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: QUERY_KEY });
    },
  });

  const updateMutation = useMutation({
    mutationFn: ({ uuid, data }: { uuid: string; data: Partial<ProxyHost> }) =>
      updateProxyHost(uuid, data),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: QUERY_KEY });
    },
  });

  const deleteMutation = useMutation({
    mutationFn: (opts: { uuid: string; deleteUptime?: boolean } | string) =>
      typeof opts === 'string' ? deleteProxyHost(opts) : (opts.deleteUptime !== undefined ? deleteProxyHost(opts.uuid, opts.deleteUptime) : deleteProxyHost(opts.uuid)),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: QUERY_KEY });
    },
  });

  const bulkUpdateACLMutation = useMutation({
    mutationFn: ({ hostUUIDs, accessListID }: { hostUUIDs: string[]; accessListID: number | null }) =>
      bulkUpdateACL(hostUUIDs, accessListID),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: QUERY_KEY });
    },
  });

  const bulkUpdateSecurityHeadersMutation = useMutation({
    mutationFn: ({ hostUUIDs, securityHeaderProfileUuid }: { hostUUIDs: string[]; securityHeaderProfileUuid: string | null }) =>
      bulkUpdateSecurityHeaders(hostUUIDs, securityHeaderProfileUuid),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: QUERY_KEY });
    },
  });

  const bulkGroupMutation = useMutation({
    mutationFn: ({
      hostUUIDs,
      proxyGroupId,
    }: {
      hostUUIDs: string[]
      proxyGroupId: string | null
    }) => bulkUpdateGroup(hostUUIDs, proxyGroupId),
  });

  const duplicateMutation = useMutation({
    mutationFn: ({ uuid, name }: { uuid: string; name?: string }) => duplicateProxyHost(uuid, name),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: QUERY_KEY });
    },
    onError: (err) => {
      // The source is gone or changed under the copy, so the list on screen is stale and needs a refresh.
      const failure = getProxyHostDuplicateFailure(err);
      if (failure === 'not_found' || failure === 'duplicate_source_changed') {
        queryClient.invalidateQueries({ queryKey: QUERY_KEY });
      }
    },
  });

  return {
    hosts: query.data || [],
    loading: query.isLoading,
    isFetching: query.isFetching,
    error: query.error ? (query.error as Error).message : null,
    createHost: createMutation.mutateAsync,
    updateHost: (uuid: string, data: Partial<ProxyHost>) => updateMutation.mutateAsync({ uuid, data }),
    deleteHost: (uuid: string, deleteUptime?: boolean) => deleteMutation.mutateAsync(deleteUptime !== undefined ? { uuid, deleteUptime } : uuid),
    bulkUpdateACL: (hostUUIDs: string[], accessListID: number | null) =>
      bulkUpdateACLMutation.mutateAsync({ hostUUIDs, accessListID }),
    bulkUpdateSecurityHeaders: (hostUUIDs: string[], securityHeaderProfileUuid: string | null) =>
      bulkUpdateSecurityHeadersMutation.mutateAsync({ hostUUIDs, securityHeaderProfileUuid }),
    bulkUpdateGroup: (hostUUIDs: string[], proxyGroupId: string | null) =>
      bulkGroupMutation.mutateAsync({ hostUUIDs, proxyGroupId }),
    duplicateHost: (uuid: string, name?: string) => duplicateMutation.mutateAsync({ uuid, name }),
    isCreating: createMutation.isPending,
    isUpdating: updateMutation.isPending,
    isDeleting: deleteMutation.isPending,
    isBulkUpdating: bulkUpdateACLMutation.isPending || bulkUpdateSecurityHeadersMutation.isPending,
    isBulkUpdatingGroup: bulkGroupMutation.isPending,
    isDuplicating: duplicateMutation.isPending,
  };
}

export type { ProxyHost };
