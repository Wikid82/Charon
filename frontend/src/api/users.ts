import client from './client'

/** Role of a user account: admin, user, or passthrough (forward-auth only). */
export type UserRole = 'admin' | 'user' | 'passthrough'

/** User permission mode type. */
export type PermissionMode = 'allow_all' | 'deny_all'

/**
 * Permission mode a new account starts with for the given role, matching the server default used when
 * none is requested. Pass-through accounts start with nothing granted; other roles keep allow_all.
 */
export const defaultPermissionMode = (role: UserRole): PermissionMode =>
  role === 'passthrough' ? 'deny_all' : 'allow_all'

/** User account information. */
export interface User {
  id: number
  uuid: string
  email: string
  name: string
  role: UserRole
  enabled: boolean
  last_login?: string
  invite_status?: 'pending' | 'accepted' | 'expired'
  invited_at?: string
  permission_mode: PermissionMode
  permitted_host_uuids: string[]
  created_at: string
  updated_at: string
}

/** Request payload for creating a user. */
export interface CreateUserRequest {
  email: string
  name: string
  password: string
  role?: string
  permission_mode?: PermissionMode
  permitted_host_uuids?: string[]
}

/** Request payload for inviting a user. */
export interface InviteUserRequest {
  email: string
  role?: string
  permission_mode?: PermissionMode
  permitted_host_uuids?: string[]
}

/** Response from user invitation. */
export interface InviteUserResponse {
  id: number
  uuid: string
  email: string
  role: string
  invite_token_masked: string
  invite_url?: string
  email_sent: boolean
  expires_at: string
}

/** Request payload for updating a user. */
export interface UpdateUserRequest {
  name?: string
  email?: string
  role?: string
  enabled?: boolean
}

/** Request payload for updating user permissions. */
export interface UpdateUserPermissionsRequest {
  permission_mode: PermissionMode
  permitted_host_uuids: string[]
}

/** Response from invite validation. */
export interface ValidateInviteResponse {
  valid: boolean
  email: string
}

/** Request payload for accepting an invitation. */
export interface AcceptInviteRequest {
  token: string
  name: string
  password: string
}

/**
 * Lists all users.
 * @returns Promise resolving to array of User objects
 * @throws {AxiosError} If the request fails
 */
export const listUsers = async (): Promise<User[]> => {
  const response = await client.get<User[]>('/users')
  return response.data
}

/**
 * Fetches a single user by ID.
 * @param id - The user ID
 * @returns Promise resolving to the User object
 * @throws {AxiosError} If the request fails or user not found
 */
export const getUser = async (id: number): Promise<User> => {
  const response = await client.get<User>(`/users/${id}`)
  return response.data
}

/**
 * Creates a new user.
 * @param data - CreateUserRequest with user details
 * @returns Promise resolving to the created User
 * @throws {AxiosError} If creation fails or email already exists
 */
export const createUser = async (data: CreateUserRequest): Promise<User> => {
  const response = await client.post<User>('/users', data)
  return response.data
}

/**
 * Invites a new user via email.
 * @param data - InviteUserRequest with invitation details
 * @returns Promise resolving to InviteUserResponse with token
 * @throws {AxiosError} If invitation fails
 */
export const inviteUser = async (data: InviteUserRequest): Promise<InviteUserResponse> => {
  const response = await client.post<InviteUserResponse>('/users/invite', data)
  return response.data
}

/**
 * Updates an existing user.
 * @param id - The user ID to update
 * @param data - UpdateUserRequest with fields to update
 * @returns Promise resolving to success message
 * @throws {AxiosError} If update fails or user not found
 */
export const updateUser = async (id: number, data: UpdateUserRequest): Promise<{ message: string }> => {
  const response = await client.put<{ message: string }>(`/users/${id}`, data)
  return response.data
}

/**
 * Deletes a user.
 * @param id - The user ID to delete
 * @returns Promise resolving to success message
 * @throws {AxiosError} If deletion fails or user not found
 */
export const deleteUser = async (id: number): Promise<{ message: string }> => {
  const response = await client.delete<{ message: string }>(`/users/${id}`)
  return response.data
}

/**
 * Updates a user's permissions.
 * @param id - The user ID to update
 * @param data - UpdateUserPermissionsRequest with new permissions
 * @returns Promise resolving to success message
 * @throws {AxiosError} If update fails or user not found
 */
export const updateUserPermissions = async (
  id: number,
  data: UpdateUserPermissionsRequest
): Promise<{ message: string }> => {
  const response = await client.put<{ message: string }>(`/users/${id}/permissions`, data)
  return response.data
}

// Public endpoints (no auth required)
/**
 * Validates an invitation token.
 * @param token - The invitation token to validate
 * @returns Promise resolving to ValidateInviteResponse
 * @throws {AxiosError} If validation fails
 */
export const validateInvite = async (token: string): Promise<ValidateInviteResponse> => {
  const response = await client.get<ValidateInviteResponse>('/invite/validate', {
    params: { token }
  })
  return response.data
}

/**
 * Accepts an invitation and creates the user account.
 * @param data - AcceptInviteRequest with token and user details
 * @returns Promise resolving to success message and email
 * @throws {AxiosError} If acceptance fails or token invalid/expired
 */
export const acceptInvite = async (data: AcceptInviteRequest): Promise<{ message: string; email: string }> => {
  const response = await client.post<{ message: string; email: string }>('/invite/accept', data)
  return response.data
}

/** Response from invite URL preview. */
export interface PreviewInviteURLResponse {
  preview_url: string
  base_url: string
  is_configured: boolean
  email: string
  warning: boolean
  warning_message: string
}

/**
 * Previews what the invite URL will look like for a given email.
 * @param email - The email to preview
 * @returns Promise resolving to PreviewInviteURLResponse
 */
export const previewInviteURL = async (email: string): Promise<PreviewInviteURLResponse> => {
  const response = await client.post<PreviewInviteURLResponse>('/users/preview-invite-url', { email })
  return response.data
}

/**
 * Resends an invitation email to a pending user.
 * @param id - The user ID to resend invite to
 * @returns Promise resolving to InviteUserResponse with new token
 */
export const resendInvite = async (id: number): Promise<InviteUserResponse> => {
  const response = await client.post<InviteUserResponse>(`/users/${id}/resend-invite`)
  return response.data
}

// --- Self-service profile endpoints (merged from api/user.ts) ---

/** Current user profile information. The API key itself is never part of the profile. */
export interface UserProfile {
  id: number
  email: string
  name: string
  role: UserRole
  has_api_key: boolean
  api_key_prefix: string
  api_key_created_at: string | null
  api_key_last_used_at: string | null
  auth_method: 'session' | 'api_key'
}

/** Metadata of an API key, as shown on the profile. */
export type ApiKeyMetadata = Pick<ApiKeyIssued, 'api_key_prefix' | 'api_key_created_at'>

/** A newly issued API key. `api_key` is the full secret and is returned exactly once. */
export interface ApiKeyIssued {
  api_key: string
  api_key_prefix: string
  api_key_created_at: string
}

/** Response from API key revocation. */
export interface RevokeApiKeyResponse {
  has_api_key: false
}

/**
 * Fetches the current user's profile.
 * @returns Promise resolving to UserProfile
 */
export const getProfile = async (): Promise<UserProfile> => {
  const response = await client.get<UserProfile>('/user/profile')
  return response.data
}

/**
 * Updates the current user's profile.
 * @param data - Object with name, email, and optional current_password for verification
 * @returns Promise resolving to success message
 */
export const updateProfile = async (data: { name: string; email: string; current_password?: string }): Promise<{ message: string }> => {
  const response = await client.post<{ message: string }>('/user/profile', data)
  return response.data
}

/**
 * Generates or replaces the current user's API key. The previous key stops working immediately.
 * @returns Promise resolving to the new key, returned once
 */
export const regenerateApiKey = async (): Promise<ApiKeyIssued> => {
  const response = await client.post<ApiKeyIssued>('/user/api-key')
  return response.data
}

/**
 * Revokes the current user's API key so that no key works for the user.
 * @returns Promise resolving to RevokeApiKeyResponse
 */
export const revokeApiKey = async (): Promise<RevokeApiKeyResponse> => {
  const response = await client.delete<RevokeApiKeyResponse>('/user/api-key')
  return response.data
}
