import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Shield, ShieldAlert, ShieldCheck, Lock, Activity, ExternalLink, Bell } from 'lucide-react'
import { useState, useMemo } from 'react'
import { useTranslation } from 'react-i18next'
import { useNavigate, Outlet } from 'react-router'

import { startCrowdsec, stopCrowdsec, statusCrowdsec } from '../api/crowdsec'
import { crowdsecErrorMessage } from '../api/errorBody'
import { type SecurityStatus } from '../api/security'
import { updateSetting } from '../api/settings'
import { CrowdSecKeyWarning } from '../components/CrowdSecKeyWarning'
import { GeoIPDatabaseCard } from '../components/GeoIPDatabaseCard'
import { PageShell } from '../components/layout/PageShell'
import { LiveLogViewer } from '../components/LiveLogViewer'
import { ConfigReloadOverlay } from '../components/LoadingStates'
import { LoginProtectionCard } from '../components/LoginProtectionCard'
import { ForwardAuthCard } from '../components/security/ForwardAuthCard'
import { SecurityEnforcementNote } from '../components/SecurityEnforcementNote'
import { TrustedProxiesCard } from '../components/TrustedProxiesCard'
import {
  Card,
  CardHeader,
  CardTitle,
  CardDescription,
  CardContent,
  CardFooter,
  Button,
  Badge,
  Alert,
  Switch,
  Skeleton,
  Tooltip,
  TooltipTrigger,
  TooltipContent,
  TooltipProvider,
} from '../components/ui'
import { SECURITY_DOCS_URL } from '../constants/docs'
import { useAuth } from '../hooks/useAuth'
import { CROWDSEC_STATUS_QUERY_KEY, useCrowdsecStatus } from '../hooks/useCrowdsecStatus'
import {
  SECURITY_STATUS_QUERY_KEY,
  useSecurityConfig,
  useSecurityStatus,
  useUpdateSecurityConfig,
  useGenerateBreakGlassToken,
} from '../hooks/useSecurity'
import { toast } from '../utils/toast'

// Skeleton loader for security layer cards
function SecurityCardSkeleton() {
  return (
    <Card className="flex flex-col">
      <CardHeader>
        <div className="flex items-center justify-between">
          <div className="space-y-2">
            <Skeleton className="h-5 w-24" />
            <Skeleton className="h-4 w-32" />
          </div>
          <Skeleton className="h-6 w-16 rounded-full" />
        </div>
      </CardHeader>
      <CardContent className="flex-1">
        <div className="space-y-3">
          <Skeleton className="h-4 w-full" />
          <Skeleton className="h-4 w-3/4" />
        </div>
      </CardContent>
      <CardFooter className="justify-between pt-4">
        <Skeleton className="h-5 w-10" />
        <Skeleton className="h-8 w-20 rounded-md" />
      </CardFooter>
    </Card>
  )
}

// Loading skeleton for the entire security page
function SecurityPageSkeleton({ t }: { t: (key: string) => string }) {
  return (
    <PageShell
      title={t('security.title')}
      description={t('security.description')}
    >
      <Skeleton className="h-24 w-full rounded-lg" />
      <div className="grid grid-cols-1 md:grid-cols-2 lg:grid-cols-4 gap-6">
        <SecurityCardSkeleton />
        <SecurityCardSkeleton />
        <SecurityCardSkeleton />
        <SecurityCardSkeleton />
      </div>
    </PageShell>
  )
}

export default function Security() {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const { user } = useAuth()
  const isAdmin = user?.role === 'admin'
  const { data: status, isLoading } = useSecurityStatus()
  const { data: securityConfig } = useSecurityConfig()
  // Draft is null until the user edits; the displayed value falls back to the server value.
  const [adminWhitelistDraft, setAdminWhitelistDraft] = useState<string | null>(null)
  const adminWhitelist = adminWhitelistDraft ?? securityConfig?.config?.admin_whitelist ?? ''
  // The server omits the list for standard users; a read-only field with Save disabled keeps them from overwriting it.
  const allowListHidden = !isAdmin && securityConfig?.config?.has_admin_whitelist === true
  const updateSecurityConfigMutation = useUpdateSecurityConfig()
  const generateBreakGlassMutation = useGenerateBreakGlassToken()
  const queryClient = useQueryClient()
  const { data: crowdsecStatus } = useCrowdsecStatus()
  // Stable reference to prevent WebSocket reconnection loops in LiveLogViewer
  const emptySecurityFilters = useMemo(() => ({}), [])
  // Generic toggle mutation for per-service settings
  const toggleServiceMutation = useMutation({
    mutationFn: async ({ key, enabled }: { key: string; enabled: boolean }) => {
      await updateSetting(key, enabled ? 'true' : 'false', 'security', 'bool')
    },
    onMutate: async ({ key, enabled }: { key: string; enabled: boolean }) => {
      // Cancel ongoing queries to avoid race conditions
      await queryClient.cancelQueries({ queryKey: SECURITY_STATUS_QUERY_KEY })

      // Snapshot current state for rollback
      const previous = queryClient.getQueryData(SECURITY_STATUS_QUERY_KEY)

      // Optimistic update: parse key like "security.acl.enabled" -> section "acl"
      queryClient.setQueryData(SECURITY_STATUS_QUERY_KEY, (old: unknown) => {
        if (!old || typeof old !== 'object') return old

        const oldStatus = old as SecurityStatus
        const copy = { ...oldStatus }

        // Extract section from key (e.g., "security.acl.enabled" -> "acl")
        const parts = key.split('.')
        const section = parts[1]

        // CRITICAL: Spread existing section data to preserve fields like 'mode'
        // Update ONLY the enabled field, keep everything else intact
        if (section === 'acl') {
          copy.acl = { ...copy.acl, enabled }
        } else if (section === 'waf') {
          // Preserve mode field (detection/prevention)
          copy.waf = { ...copy.waf, enabled }
        } else if (section === 'rate_limit') {
          // Preserve mode field (log/block)
          copy.rate_limit = { ...copy.rate_limit, enabled }
        }

        return copy
      })

      return { previous }
    },
    onError: (_err, _vars, context: unknown) => {
      // Rollback on error
      if (context && typeof context === 'object' && 'previous' in context) {
        queryClient.setQueryData(SECURITY_STATUS_QUERY_KEY, context.previous)
      }
      const msg = _err instanceof Error ? _err.message : String(_err)
      toast.error(t('security.settingUpdateFailed', { error: msg }))
    },
    onSuccess: () => {
      // Refresh data from server
      queryClient.invalidateQueries({ queryKey: ['settings'] })
      queryClient.invalidateQueries({ queryKey: SECURITY_STATUS_QUERY_KEY })
      toast.success(t('security.settingUpdated'))
    },
  })

  const refreshCrowdsecStatus = () => queryClient.invalidateQueries({ queryKey: CROWDSEC_STATUS_QUERY_KEY })

  // Every query a CrowdSec start or stop can change. Runs after both success and failure so the UI matches the server.
  const refreshCrowdsecQueries = () =>
    Promise.all([
      queryClient.invalidateQueries({ queryKey: SECURITY_STATUS_QUERY_KEY }),
      queryClient.invalidateQueries({ queryKey: ['settings'] }),
      refreshCrowdsecStatus(),
    ])

  const crowdsecPowerMutation = useMutation({
    mutationFn: async (enabled: boolean) => {
      // The backend persists security.crowdsec.enabled after its busy check, so a refused
      // start or stop leaves the setting untouched. This page only drives the process.
      if (enabled) {
        toast.info(t('security.crowdsec.startingToast'))
        const result = await startCrowdsec()

        // VERIFY: Check if it actually started
        const status = await statusCrowdsec()
        if (!status.running) {
          throw new Error(t('security.crowdsec.startVerifyFailed'))
        }

        return result
      } else {
        await stopCrowdsec()

        // VERIFY: Check if it actually stopped (with brief delay for cleanup)
        await new Promise(resolve => setTimeout(resolve, 500))
        const status = await statusCrowdsec()
        if (status.running) {
          throw new Error(t('security.crowdsec.stopVerifyFailed'))
        }

        return { enabled: false }
      }
    },
    // No optimistic backend/status invalidation — server state is not updated until
    // onSuccess. The UI does derive checked state from mutation variables while
    // isPending to reflect the user's intent immediately (see crowdsecChecked).
    onMutate: async (enabled: boolean) => {
      if (enabled) {
        queryClient.setQueryData(['crowdsec-starting'], { isStarting: true, startedAt: Date.now() })
      }
    },
    onError: (err: unknown, enabled: boolean) => {
      queryClient.setQueryData(['crowdsec-starting'], { isStarting: false })
      const msg = err instanceof Error ? err.message : String(err)
      const fallback = enabled
        ? t('security.crowdsec.startFailed', { error: msg })
        : t('security.crowdsec.stopFailed', { error: msg })
      toast.error(crowdsecErrorMessage(err, t, fallback))
      // Force refresh status from backend to ensure UI matches reality
      refreshCrowdsecQueries()
    },
    onSuccess: async (result: { lapi_ready?: boolean; enabled?: boolean } | boolean) => {
      queryClient.setQueryData(['crowdsec-starting'], { isStarting: false })
      // Refresh all related queries to ensure consistency
      await refreshCrowdsecQueries()

      if (typeof result === 'object' && result.lapi_ready === true) {
        toast.success(t('security.crowdsec.startedLapiReady'))
      } else if (typeof result === 'object' && result.lapi_ready === false) {
        toast.warning(t('security.crowdsec.startedLapiInitializing'))
      } else if (typeof result === 'object' && result.enabled === false) {
        toast.success(t('security.crowdsec.stopped'))
      } else {
        toast.success(t('security.crowdsec.started'))
      }
    },
  })

  // Determine if any security operation is in progress
  const isApplyingConfig =
    toggleServiceMutation.isPending ||
    updateSecurityConfigMutation.isPending ||
    generateBreakGlassMutation.isPending ||
    crowdsecPowerMutation.isPending

  // Determine contextual message
  const getMessage = () => {
    if (toggleServiceMutation.isPending) {
      return { message: t('security.threeHeadsTurn'), submessage: t('security.cerberusConfigUpdating') }
    }
    if (crowdsecPowerMutation.isPending) {
      return crowdsecPowerMutation.variables
        ? { message: t('security.summoningGuardian'), submessage: t('security.crowdsecStarting') }
        : { message: t('security.guardianRests'), submessage: t('security.crowdsecStopping') }
    }
    return { message: t('security.strengtheningGuard'), submessage: t('security.wardsActivating') }
  }

  const { message, submessage } = getMessage()

  if (isLoading) {
    return <SecurityPageSkeleton t={t} />
  }

  if (!status) {
    return (
      <PageShell
        title={t('security.title')}
        description={t('security.description')}
      >
        <Alert variant="error" title={t('common.error')}>
          {t('security.failedToLoadConfiguration')}
        </Alert>
      </PageShell>
    )
  }

  // During the crowdsecPowerMutation, use the mutation's argument as the authoritative
  // checked state. Neither crowdsecStatus (local, stale) nor status.crowdsec.enabled
  // (server, not yet invalidated) reflects the user's intent until onSuccess fires.
  const crowdsecChecked = crowdsecPowerMutation.isPending
    ? (crowdsecPowerMutation.variables ?? (crowdsecStatus?.running ?? status.crowdsec.enabled))
    : (crowdsecStatus?.running ?? status.crowdsec.enabled)

  const cerberusDisabled = !status.cerberus?.enabled
  const crowdsecToggleDisabled = cerberusDisabled || crowdsecPowerMutation.isPending
  const crowdsecControlsDisabled = cerberusDisabled || crowdsecPowerMutation.isPending

  // Header actions
  const headerActions = (
    <div className="flex items-center gap-2">
      <Button
        variant="secondary"
        onClick={() => navigate('/security/audit-logs')}
      >
        <Activity className="w-4 h-4 mr-2" />
        {t('security.auditLogs')}
      </Button>
      <Button
        variant="secondary"
        onClick={() => navigate('/settings/notifications')}
      >
        <Bell className="w-4 h-4 mr-2" />
        {t('security.notifications')}
      </Button>
      <Button
        variant="secondary"
        onClick={() => window.open(SECURITY_DOCS_URL, '_blank')}
      >
        <ExternalLink className="w-4 h-4 mr-2" />
        {t('common.docs')}
      </Button>
    </div>
  )



  return (
    <TooltipProvider>
      {isApplyingConfig && (
        <ConfigReloadOverlay
          message={message}
          submessage={submessage}
          type="cerberus"
        />
      )}
      <PageShell
        title={t('security.title')}
        description={t('security.description')}
        actions={headerActions}
      >
        {/* Cerberus Status Header */}
        <Card className="flex items-center gap-4 p-6">
          <div className={`p-3 rounded-lg ${status.cerberus?.enabled ? 'bg-success/10' : 'bg-surface-muted'}`}>
            <ShieldCheck className={`w-8 h-8 ${status.cerberus?.enabled ? 'text-success' : 'text-content-muted'}`} />
          </div>
          <div className="flex-1">
            <div className="flex items-center gap-3">
              <h2 className="text-xl font-semibold text-content-primary">{t('security.cerberusDashboard')}</h2>
              <Badge variant={status.cerberus?.enabled ? 'success' : 'default'}>
                {status.cerberus?.enabled ? t('security.cerberusActive') : t('security.cerberusDisabled')}
              </Badge>
            </div>
            <p className="text-sm text-content-secondary mt-1">
              {status.cerberus?.enabled
                ? t('security.cerberusReadyMessage')
                : t('security.cerberusDisabledMessage')}
            </p>
            {status.upstream_name_checks?.available === false && (
              <p className="text-sm text-content-muted mt-1" data-testid="upstream-name-checks-note">
                {t('security.upstreamNameChecks.unavailable')}
              </p>
            )}
          </div>
        </Card>

        {/* Cerberus Disabled Alert */}
        {!status.cerberus?.enabled && (
          <Alert variant="warning" title={t('security.featuresUnavailable')}>
            <div className="space-y-2">
              <p>
                {t('security.featuresUnavailableMessage')}
              </p>
              <Button
                size="sm"
                variant="secondary"
                onClick={() => window.open(SECURITY_DOCS_URL, '_blank')}
                className="mt-2"
              >
                <ExternalLink className="w-3 h-3 mr-1.5" />
                {t('security.learnMore')}
              </Button>
            </div>
          </Alert>
        )}

        {/* CrowdSec Key Rejection Warning — suppressed during startup to avoid flashing before bouncer registration completes */}
        {status.cerberus?.enabled && !crowdsecPowerMutation.isPending && (crowdsecStatus?.running ?? status.crowdsec.enabled) && (
          <CrowdSecKeyWarning />
        )}

        {/* Admin Whitelist Section */}
        {status.cerberus?.enabled && (
          <Card>
            <CardHeader>
              <CardTitle>{t('security.adminWhitelist')}</CardTitle>
              <CardDescription>{t('security.adminWhitelistDescription')}</CardDescription>
            </CardHeader>
            <CardContent>
              <label htmlFor="admin-whitelist" className="text-sm text-content-secondary">{t('security.commaSeparatedCIDR')}</label>
              <div className="flex gap-2 mt-2">
                <input
                  id="admin-whitelist"
                  className="flex-1 px-3 py-2 rounded-md border border-border bg-surface-elevated text-content-primary focus:outline-none focus:ring-2 focus:ring-brand-500 focus:border-transparent"
                  value={adminWhitelist}
                  onChange={(e) => setAdminWhitelistDraft(e.target.value)}
                  readOnly={allowListHidden}
                  placeholder={allowListHidden ? t('permissions.hiddenForRole') : '192.168.1.0/24, 10.0.0.1'}
                />
                <Button
                  size="sm"
                  variant="primary"
                  disabled={allowListHidden}
                  onClick={() =>
                    updateSecurityConfigMutation.mutate(
                      { name: 'default', admin_whitelist: adminWhitelist },
                      {
                        // Drop the draft only after the refetch lands so the stale server value never flashes.
                        onSuccess: async () => {
                          await queryClient.invalidateQueries({ queryKey: ['securityConfig'] })
                          setAdminWhitelistDraft(null)
                        },
                      },
                    )
                  }
                >
                  {t('common.save')}
                </Button>
                <Tooltip>
                  <TooltipTrigger asChild>
                    <Button
                      size="sm"
                      variant="secondary"
                      onClick={() => generateBreakGlassMutation.mutate()}
                    >
                      {t('security.generateToken')}
                    </Button>
                  </TooltipTrigger>
                  <TooltipContent>
                    <p>{t('security.generateTokenTooltip')}</p>
                  </TooltipContent>
                </Tooltip>
              </div>
            </CardContent>
          </Card>
        )}

        {/* Sign-in throttling is always on, so this sits outside the Cerberus-enabled sections */}
        {isAdmin && <LoginProtectionCard />}
        {isAdmin && <ForwardAuthCard />}
        <TrustedProxiesCard />
        {isAdmin && <GeoIPDatabaseCard />}

        <Outlet />

        {/* Security Layer Cards */}
        <div className="grid grid-cols-1 md:grid-cols-2 lg:grid-cols-4 gap-6">
          {/* CrowdSec - Layer 1: IP Reputation */}
          <Card variant="interactive" className="flex flex-col">
            <CardHeader>
              <div className="flex items-center justify-between">
                <div className="flex items-center gap-2">
                  <Badge variant="outline" size="sm">{t('security.layer1')}</Badge>
                  <Badge variant="primary" size="sm">{t('security.ids')}</Badge>
                </div>
                <Badge variant={crowdsecPowerMutation.isPending && crowdsecPowerMutation.variables ? 'warning' : crowdsecChecked ? 'success' : 'default'}>
                  {crowdsecPowerMutation.isPending && crowdsecPowerMutation.variables ? t('security.crowdsec.starting') : crowdsecChecked ? t('common.enabled') : t('common.disabled')}
                </Badge>
              </div>
              <div className="flex items-center gap-3 mt-3">
                <div className={`p-2 rounded-lg ${crowdsecChecked ? 'bg-success/10' : 'bg-surface-muted'}`}>
                  <ShieldAlert className={`w-5 h-5 ${crowdsecChecked ? 'text-success' : 'text-content-muted'}`} />
                </div>
                <div>
                  <CardTitle className="text-base">{t('security.crowdsec.title')}</CardTitle>
                  <CardDescription>{t('security.crowdsecDescription')}</CardDescription>
                </div>
              </div>
            </CardHeader>
            <CardContent className="flex-1">
              <p className="text-sm text-content-muted">
                {crowdsecChecked
                  ? t('security.crowdsecProtects')
                  : t('security.crowdsecDisabledDescription')}
              </p>
              {crowdsecStatus && (
                <p className="text-xs text-content-muted mt-2">
                  {crowdsecStatus.running ? t('security.runningPid', { pid: crowdsecStatus.pid }) : t('security.processStopped')}
                </p>
              )}
            </CardContent>
            <CardFooter className="justify-between pt-4">
              <Tooltip>
                <TooltipTrigger asChild>
                  <div>
                    <Switch
                      checked={crowdsecChecked}
                      disabled={crowdsecToggleDisabled}
                      onCheckedChange={(checked) => crowdsecPowerMutation.mutate(checked)}
                      data-testid="toggle-crowdsec"
                    />
                  </div>
                </TooltipTrigger>
                <TooltipContent>
                  <p>{cerberusDisabled ? t('security.enableCerberusFirst') : t('security.toggleCrowdsec')}</p>
                </TooltipContent>
              </Tooltip>
              <Button
                variant="secondary"
                size="sm"
                onClick={() => navigate('/security/crowdsec')}
                disabled={crowdsecControlsDisabled}
              >
                {t('common.configure')}
              </Button>
            </CardFooter>
          </Card>

          {/* ACL - Layer 2: Access Control */}
          <Card variant="interactive" className="flex flex-col">
            <CardHeader>
              <div className="flex items-center justify-between">
                <div className="flex items-center gap-2">
                  <Badge variant="outline" size="sm">{t('security.layer2')}</Badge>
                  <Badge variant="primary" size="sm">{t('security.acl.badge')}</Badge>
                </div>
                <Badge variant={status.acl.enabled ? 'success' : 'default'}>
                  {status.acl.enabled ? t('common.enabled') : t('common.disabled')}
                </Badge>
              </div>
              <div className="flex items-center gap-3 mt-3">
                <div className={`p-2 rounded-lg ${status.acl.enabled ? 'bg-success/10' : 'bg-surface-muted'}`}>
                  <Lock className={`w-5 h-5 ${status.acl.enabled ? 'text-success' : 'text-content-muted'}`} />
                </div>
                <div>
                  <CardTitle className="text-base">{t('security.accessControl')}</CardTitle>
                  <CardDescription>{t('security.aclDescription')}</CardDescription>
                </div>
              </div>
            </CardHeader>
            <CardContent className="flex-1">
              <p className="text-sm text-content-muted">
                {t('security.aclProtects')}
              </p>
              {/* The backend sends a reason only when the list is not applied, so the note is keyed on it. */}
              {status.acl.reason && (
                <SecurityEnforcementNote moduleName="acl" state={{ enforced: false, reason: status.acl.reason }} />
              )}
            </CardContent>
            <CardFooter className="justify-between pt-4">
              <Tooltip>
                <TooltipTrigger asChild>
                  <div>
                    <Switch
                      checked={status.acl.enabled}
                      disabled={!status.cerberus?.enabled}
                      onCheckedChange={(checked) => toggleServiceMutation.mutate({ key: 'security.acl.enabled', enabled: checked })}
                      data-testid="toggle-acl"
                    />
                  </div>
                </TooltipTrigger>
                <TooltipContent>
                  <p>{cerberusDisabled ? t('security.enableCerberusFirst') : t('security.toggleAcl')}</p>
                </TooltipContent>
              </Tooltip>
              <Button
                variant="secondary"
                size="sm"
                onClick={() => navigate('/security/access-lists')}
              >
                {status.acl.enabled ? t('security.manageLists') : t('common.configure')}
              </Button>
            </CardFooter>
          </Card>

          {/* Coraza - Layer 3: Request Inspection */}
          <Card variant="interactive" className="flex flex-col">
            <CardHeader>
              <div className="flex items-center justify-between">
                <div className="flex items-center gap-2">
                  <Badge variant="outline" size="sm">{t('security.layer3')}</Badge>
                  <Badge variant="primary" size="sm">{t('security.waf.badge')}</Badge>
                </div>
                <Badge variant={status.waf.enabled ? 'success' : 'default'}>
                  {status.waf.enabled ? t('common.enabled') : t('common.disabled')}
                </Badge>
              </div>
              <div className="flex items-center gap-3 mt-3">
                <div className={`p-2 rounded-lg ${status.waf.enabled ? 'bg-success/10' : 'bg-surface-muted'}`}>
                  <Shield className={`w-5 h-5 ${status.waf.enabled ? 'text-success' : 'text-content-muted'}`} />
                </div>
                <div>
                  <CardTitle className="text-base">{t('security.corazaWaf')}</CardTitle>
                  <CardDescription>{t('security.wafDescription')}</CardDescription>
                </div>
              </div>
            </CardHeader>
            <CardContent className="flex-1">
              <p className="text-sm text-content-muted">
                {status.waf.enabled
                  ? t('security.wafProtects')
                  : t('security.wafDisabledDescription')}
              </p>
              <SecurityEnforcementNote moduleName="waf" state={status.waf} />
            </CardContent>
            <CardFooter className="justify-between pt-4">
              <Tooltip>
                <TooltipTrigger asChild>
                  <div>
                    <Switch
                      checked={status.waf.enabled}
                      disabled={!status.cerberus?.enabled}
                      onCheckedChange={(checked) => toggleServiceMutation.mutate({ key: 'security.waf.enabled', enabled: checked })}
                      data-testid="toggle-waf"
                    />
                  </div>
                </TooltipTrigger>
                <TooltipContent>
                  <p>{cerberusDisabled ? t('security.enableCerberusFirst') : t('security.toggleWaf')}</p>
                </TooltipContent>
              </Tooltip>
              <Button
                variant="secondary"
                size="sm"
                onClick={() => navigate('/security/waf')}
              >
                {t('common.configure')}
              </Button>
            </CardFooter>
          </Card>

          {/* Rate Limiting - Layer 4: Volume Control */}
          <Card variant="interactive" className="flex flex-col">
            <CardHeader>
              <div className="flex items-center justify-between">
                <div className="flex items-center gap-2">
                  <Badge variant="outline" size="sm">{t('security.layer4')}</Badge>
                  <Badge variant="primary" size="sm">{t('security.rate')}</Badge>
                </div>
                <Badge variant={status.rate_limit.enabled ? 'success' : 'default'}>
                  {status.rate_limit.enabled ? t('common.enabled') : t('common.disabled')}
                </Badge>
              </div>
              <div className="flex items-center gap-3 mt-3">
                <div className={`p-2 rounded-lg ${status.rate_limit.enabled ? 'bg-success/10' : 'bg-surface-muted'}`}>
                  <Activity className={`w-5 h-5 ${status.rate_limit.enabled ? 'text-success' : 'text-content-muted'}`} />
                </div>
                <div>
                  <CardTitle className="text-base">{t('security.rateLimiting')}</CardTitle>
                  <CardDescription>{t('security.rateLimitDescription')}</CardDescription>
                </div>
              </div>
            </CardHeader>
            <CardContent className="flex-1">
              <p className="text-sm text-content-muted">
                {t('security.rateLimitProtects')}
              </p>
              <SecurityEnforcementNote moduleName="rate_limit" state={status.rate_limit} />
            </CardContent>
            <CardFooter className="justify-between pt-4">
              <Tooltip>
                <TooltipTrigger asChild>
                  <div>
                    <Switch
                      checked={status.rate_limit.enabled}
                      disabled={!status.cerberus?.enabled}
                      onCheckedChange={(checked) => toggleServiceMutation.mutate({ key: 'security.rate_limit.enabled', enabled: checked })}
                      data-testid="toggle-rate-limit"
                    />
                  </div>
                </TooltipTrigger>
                <TooltipContent>
                  <p>{cerberusDisabled ? t('security.enableCerberusFirst') : t('security.toggleRateLimit')}</p>
                </TooltipContent>
              </Tooltip>
              <Button
                variant="secondary"
                size="sm"
                onClick={() => navigate('/security/rate-limiting')}
              >
                {t('common.configure')}
              </Button>
            </CardFooter>
          </Card>
        </div>

        {/* Live Activity Section */}
        <p className="text-sm text-content-muted">{t('security.liveLogFilterNote')}</p>
        <LiveLogViewer mode="security" securityFilters={emptySecurityFilters} className="w-full" />

      </PageShell>
    </TooltipProvider>
  )
}
