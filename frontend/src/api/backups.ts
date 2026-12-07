import client from './client'

/** A single remote copy of a backup, reported inline on `BackupFile` (spec §3.3.1). */
export interface BackupRemoteCopyEntry {
  target_uuid: string
  target_name: string
  status: string
  uploaded_at?: string
}

/** Represents a backup file stored on the server. */
export interface BackupFile {
  filename: string
  size: number
  time: string
  /** Additive v2 fields (spec §3.3.1) — optional so v1-only consumers/tests keep working. */
  uuid?: string
  type?: 'manual' | 'scheduled' | 'pre_restore' | 'pre_delete' | 'uploaded'
  encrypted?: boolean
  format_version?: number
  sha256?: string
  status?: string
  app_version?: string
  remote_copies?: BackupRemoteCopyEntry[]
}

/**
 * Fetches all available backup files.
 * @returns Promise resolving to array of BackupFile objects
 * @throws {AxiosError} If the request fails
 */
export const getBackups = async (): Promise<BackupFile[]> => {
  const response = await client.get<BackupFile[]>('/backups')
  return response.data
}

/** Optional body for POST /backups (spec §3.3.1) — all fields optional. */
export interface CreateBackupOptions {
  encrypt?: boolean
  passphrase?: string
  upload_to_remote?: boolean
}

/**
 * Result shape of a completed create-backup job (`BackupJob.result` when
 * `type === "create"` and `status === "completed"`, plan §3.2.3). Was
 * previously the direct `POST /backups` response body before the async-job
 * conversion (plan §3.4.1) — now describes the polled job's result instead.
 */
export interface CreateBackupResponse {
  filename: string
  uuid?: string
  message?: string
}

/** create → the archive being built; restore → the archive being applied (plan §3.4.1). */
export type BackupJobType = 'create' | 'restore'
/** Async job lifecycle state (plan §3.2.3). */
export type BackupJobStatus = 'pending' | 'running' | 'completed' | 'failed'

/** `BackupJob.error` shape when `status === "failed"` (plan §3.2.3). */
export interface BackupJobError {
  message: string
  error_code?: string
}

/** Immediate `202 Accepted` body returned by `POST /backups` / `POST /backups/:filename/restore` (plan §3.4.1). */
export interface BackupJobStartResponse {
  job_id: string
  type: BackupJobType
  status: BackupJobStatus
}

/** Polled job resource returned by `GET /backups/jobs/:job_id` (plan §3.2.3/§3.4.1). */
export interface BackupJob<TResult = unknown> {
  job_id: string
  type: BackupJobType
  status: BackupJobStatus
  stage?: string
  created_at: string
  started_at?: string
  finished_at?: string
  result?: TResult
  error?: BackupJobError
}

/**
 * Starts an async create-backup job; the archive is built in a background
 * goroutine (plan §2/§3.2.1) — poll `getBackupJob(job_id)` for progress and
 * the final `CreateBackupResponse` result.
 * @param options - Optional encryption request (`encrypt`/`passphrase`)
 * @returns Promise resolving to the started job's id/type/status
 * @throws {AxiosError} If the job cannot be started (e.g. another backup/restore in progress)
 */
export const createBackup = async (options?: CreateBackupOptions): Promise<BackupJobStartResponse> => {
  const response = await (options
    ? client.post<BackupJobStartResponse>('/backups', options)
    : client.post<BackupJobStartResponse>('/backups'))
  return response.data
}

/**
 * Result shape of a completed restore job (`BackupJob.result` when
 * `type === "restore"` and `status === "completed"`, plan §3.2.3). Was
 * previously the direct `POST /backups/:filename/restore` response body
 * before the async-job conversion (plan §3.4.1).
 */
export interface RestoreResult {
  message: string
  restart_required: boolean
  database_swap_pending: boolean
  live_rehydrate_applied: boolean
  caddy_reloaded: boolean
  pre_restore_backup?: string
  legacy_format: boolean
  /** Non-fatal notes from the restore pipeline, omitted when there are none */
  warnings?: string[]
}

/**
 * Starts an async restore job; the V→S→A→R→F pipeline runs in a background
 * goroutine (plan §2.3/§3.2.2) — poll `getBackupJob(job_id)` for progress and
 * the final `RestoreResult`.
 * @param filename - The name of the backup file to restore
 * @param passphrase - Required only when `filename` ends in `.age`
 * @returns Promise resolving to the started job's id/type/status
 * @throws {AxiosError} If the job cannot be started (not found, or another backup/restore in progress)
 */
export const restoreBackup = async (filename: string, passphrase?: string): Promise<BackupJobStartResponse> => {
  const response = await (passphrase
    ? client.post<BackupJobStartResponse>(`/backups/${filename}/restore`, { passphrase })
    : client.post<BackupJobStartResponse>(`/backups/${filename}/restore`))
  return response.data
}

/**
 * Fetches the current status/progress/result of an async backup or restore
 * job (plan §3.2.3). Admin-gated on the backend.
 * @param jobId - The `job_id` returned by `createBackup`/`restoreBackup`
 * @throws {AxiosError} 404 if the job id is unknown
 */
export const getBackupJob = async (jobId: string): Promise<BackupJob<CreateBackupResponse | RestoreResult>> => {
  const response = await client.get<BackupJob<CreateBackupResponse | RestoreResult>>(`/backups/jobs/${jobId}`)
  return response.data
}

/**
 * Deletes a backup file.
 * @param filename - The name of the backup file to delete
 * @throws {AxiosError} If deletion fails or file not found
 */
export const deleteBackup = async (filename: string): Promise<void> => {
  await client.delete(`/backups/${filename}`)
}

/** Response of POST /backups/upload and POST /backups/:filename/validate (spec §3.3.2). */
export interface UploadBackupResponse {
  filename: string
  uuid?: string
  legacy_format: boolean
  encryption_key_required?: boolean
  message: string
}

/**
 * Uploads a backup archive (.zip, .zip.age, or raw .db) for validation and
 * storage. The server discards the client-supplied filename and generates
 * its own (spec §3.3.2, §3.9).
 * @param file - The backup file to upload
 * @param passphrase - Optional passphrase to validate an encrypted upload immediately
 * @throws {AxiosError} If the upload or validation fails
 */
export const uploadBackup = async (file: File, passphrase?: string): Promise<UploadBackupResponse> => {
  const formData = new FormData()
  formData.append('file', file)
  if (passphrase) {
    formData.append('passphrase', passphrase)
  }
  const response = await client.post<UploadBackupResponse>('/backups/upload', formData, {
    headers: { 'Content-Type': 'multipart/form-data' },
  })
  return response.data
}

/** Response of POST /backups/:filename/validate (spec §3.3.2). */
export interface ValidateBackupResponse {
  valid: boolean
  format_version: number
  legacy_format: boolean
  app_version?: string
  created_at?: string
  database_integrity: string
  encryption_key_required: boolean
  warnings?: string[]
}

/**
 * Dry-run validates a backup archive without restoring it.
 * @param filename - The name of the backup file to validate
 * @param passphrase - Required only when `filename` ends in `.age`
 * @throws {AxiosError} If validation fails
 */
export const validateBackup = async (filename: string, passphrase?: string): Promise<ValidateBackupResponse> => {
  const response = await (passphrase
    ? client.post<ValidateBackupResponse>(`/backups/${filename}/validate`, { passphrase })
    : client.post<ValidateBackupResponse>(`/backups/${filename}/validate`))
  return response.data
}

/** GET/PUT response shape for /backups/settings (spec §3.3.2). */
export interface BackupSettings {
  schedule_enabled: boolean
  schedule_cron: string
  retention_count: number
  remote_retention_count: number
  encryption_enabled: boolean
  encryption_passphrase_set: boolean
}

/** Partial-update request body for PUT /backups/settings (spec §3.3.2). */
export interface UpdateBackupSettingsPayload {
  schedule_enabled?: boolean
  schedule_cron?: string
  retention_count?: number
  remote_retention_count?: number
  encryption_enabled?: boolean
  /** Write-only; never echoed back. Empty string clears the stored passphrase. */
  encryption_passphrase?: string
}

/**
 * Fetches the current backup schedule/retention/encryption settings.
 * @throws {AxiosError} If the request fails
 */
export const getBackupSettings = async (): Promise<BackupSettings> => {
  const response = await client.get<BackupSettings>('/backups/settings')
  return response.data
}

/**
 * Updates the backup schedule/retention/encryption settings (partial update).
 * @param payload - Fields to update; omitted fields are left unchanged
 * @throws {AxiosError} If validation fails (invalid cron, retention count, etc.)
 */
export const updateBackupSettings = async (payload: UpdateBackupSettingsPayload): Promise<BackupSettings> => {
  const response = await client.put<BackupSettings>('/backups/settings', payload)
  return response.data
}

/** Every remote storage target type the API accepts (spec §3.3, Issue #32 Phase 2). */
export type RemoteTargetType = 's3' | 'sftp' | 'webdav' | 'dropbox' | 'google_drive'

/** Non-secret WebDAV configuration, mirrors backend `services.WebDAVConfig` exactly. */
export interface WebDAVConfig {
  url: string
  username?: string
  base_path?: string
  insecure_skip_verify?: boolean
  /** Permits an http:// address. Stored with the target; https:// needs no flag. */
  allow_insecure_http?: boolean
}

/** Non-secret Dropbox configuration, mirrors backend `services.DropboxConfig` exactly. */
export interface DropboxConfig {
  app_key: string
  folder_path?: string
}

/** Non-secret Google Drive configuration, mirrors backend `services.GoogleDriveConfig` exactly. */
export interface GoogleDriveConfig {
  client_id: string
  folder_path?: string
}

/** Non-secret remote-target configuration (spec §3.3.2) — fields not relevant to `type` are omitted. */
export interface RemoteTargetConfig {
  // s3
  endpoint?: string
  region?: string
  bucket?: string
  path_prefix?: string
  use_ssl?: boolean
  /** S3 only: lets the target be saved with use_ssl off (backend `allow_unencrypted`). */
  allow_unencrypted?: boolean
  force_path_style?: boolean
  // sftp
  host?: string
  port?: number
  path?: string
  username?: string
  host_key_fingerprint?: string
  // webdav / dropbox / google_drive (spec §3.2, Issue #32 Phase 2) — one nested
  // sub-config per provider, mirroring the backend's nested pointer fields.
  webdav?: WebDAVConfig
  dropbox?: DropboxConfig
  google_drive?: GoogleDriveConfig
}

/** Secret blob accepted by the remote-targets API — never returned by the server. */
export interface RemoteTargetSecrets {
  access_key_id?: string
  secret_access_key?: string
  password?: string
  private_key_pem?: string
  passphrase?: string
  // WebDAV bearer-auth alternative to password.
  bearer_token?: string
  // Dropbox "App secret" / Google Client Secret (spec §3.2, Issue #32 Phase 2).
  oauth_client_secret?: string
}

/** OAuth connection lifecycle status (spec §3.3/§3.4) — `""` for non-OAuth types (s3/sftp/webdav). */
export type RemoteTargetOAuthStatus = 'not_connected' | 'connected' | 'revoked' | ''

/** Remote storage target as returned by the API — `secrets` are never included (spec §3.3.2). */
export interface RemoteTarget {
  uuid: string
  name: string
  type: RemoteTargetType
  enabled: boolean
  config: RemoteTargetConfig
  secrets_set: boolean
  last_test_at: string | null
  last_test_status: 'ok' | 'failed' | 'never'
  last_error: string
  oauth_status: RemoteTargetOAuthStatus
  oauth_connected_at: string | null
  created_at: string
  updated_at: string
}

/** Create/update request body for remote targets (spec §3.3.2). */
export interface RemoteTargetPayload {
  name: string
  type: RemoteTargetType
  enabled?: boolean
  config: RemoteTargetConfig
  secrets?: RemoteTargetSecrets
}

/**
 * Fetches all configured remote storage targets. Secrets are never included.
 * @throws {AxiosError} If the request fails
 */
export const getRemoteTargets = async (): Promise<RemoteTarget[]> => {
  const response = await client.get<RemoteTarget[]>('/backups/remote-targets')
  return response.data
}

/**
 * Creates a new remote storage target.
 * @param payload - Target name/type/config/secrets
 * @throws {AxiosError} If creation fails (validation, SSRF rejection, etc.)
 */
export const createRemoteTarget = async (payload: RemoteTargetPayload): Promise<RemoteTarget> => {
  const response = await client.post<RemoteTarget>('/backups/remote-targets', payload)
  return response.data
}

/**
 * Updates an existing remote storage target. Omitted secret fields keep the
 * existing stored value (spec §3.3.2).
 * @param uuid - Target UUID
 * @param payload - Partial update
 * @throws {AxiosError} If the update fails
 */
export const updateRemoteTarget = async (
  uuid: string,
  payload: Partial<RemoteTargetPayload>
): Promise<RemoteTarget> => {
  const response = await client.put<RemoteTarget>(`/backups/remote-targets/${uuid}`, payload)
  return response.data
}

/**
 * Deletes a remote storage target.
 * @param uuid - Target UUID
 * @throws {AxiosError} If deletion fails
 */
export const deleteRemoteTarget = async (uuid: string): Promise<void> => {
  await client.delete(`/backups/remote-targets/${uuid}`)
}

/** Response of POST /backups/remote-targets/:uuid/test (spec §3.3.2, §3.7). */
export interface TestRemoteTargetResponse {
  success: boolean
  message: string
  latency_ms?: number
  /** Present only during SFTP host-key discovery (no fingerprint pinned yet). */
  discovered_fingerprint?: string
}

/**
 * Tests connectivity/auth for a remote storage target. For SFTP targets with
 * no pinned host key yet, this runs the discovery flow and returns a
 * `discovered_fingerprint` without ever authenticating (spec §3.7).
 * @param uuid - Target UUID
 * @throws {AxiosError} If the request itself fails (a failed connection test
 *   is still reported as a 200 with `success: false` by some paths, or as a
 *   4xx/5xx `error` body by others — callers should handle both)
 */
export const testRemoteTarget = async (uuid: string): Promise<TestRemoteTargetResponse> => {
  const response = await client.post<TestRemoteTargetResponse>(`/backups/remote-targets/${uuid}/test`)
  return response.data
}

/**
 * Payload for POST /backups/remote-targets/test-draft (spec §3.7) — stateless
 * SFTP host-key discovery for a target that hasn't been saved yet (no UUID).
 * Only `type: 'sftp'` is supported; S3 has no host-key-pinning discovery step.
 */
export interface TestDraftRemoteTargetPayload {
  type: 'sftp'
  config: Pick<RemoteTargetConfig, 'host' | 'port' | 'path' | 'username'>
}

/**
 * Runs SFTP host-key discovery against a draft (unsaved) remote target
 * config, without ever authenticating (spec §3.7). Stateless counterpart to
 * `testRemoteTarget`, used when creating a brand-new SFTP target that has no
 * UUID/persisted record to test against yet.
 * @param payload - The draft SFTP type + host/port/path/username
 * @throws {AxiosError} If the request itself fails
 */
export const testDraftRemoteTarget = async (
  payload: TestDraftRemoteTargetPayload
): Promise<TestRemoteTargetResponse> => {
  const response = await client.post<TestRemoteTargetResponse>('/backups/remote-targets/test-draft', payload)
  return response.data
}

/** Response of POST /backups/remote-targets/:uuid/oauth/start (spec §3.3, R3). */
export interface StartRemoteTargetOAuthResponse {
  authorize_url: string
}

/**
 * Starts the OAuth2 authorization flow for a Dropbox/Google Drive remote
 * target: the backend issues a single-use CSRF `state` token and returns the
 * provider's authorize URL. Callers full-page-redirect to it (spec §3.6) —
 * this never opens a popup.
 * @param uuid - Target UUID (must already be persisted, spec §3.3 two-step lifecycle)
 * @throws {AxiosError} If the target's `type` doesn't support OAuth, or if
 *   `app.public_url` is not configured (`error_code: "public_url_not_configured"`)
 */
export const startRemoteTargetOAuth = async (uuid: string): Promise<StartRemoteTargetOAuthResponse> => {
  const response = await client.post<StartRemoteTargetOAuthResponse>(`/backups/remote-targets/${uuid}/oauth/start`)
  return response.data
}

/**
 * Disconnects a Dropbox/Google Drive remote target's OAuth authorization —
 * clears the stored tokens and resets `oauth_status` to `"not_connected"`.
 * Does not delete the target itself (spec §3.3).
 * @param uuid - Target UUID
 * @throws {AxiosError} If the request fails
 */
export const disconnectRemoteTargetOAuth = async (uuid: string): Promise<RemoteTarget> => {
  const response = await client.post<RemoteTarget>(`/backups/remote-targets/${uuid}/oauth/disconnect`)
  return response.data
}
