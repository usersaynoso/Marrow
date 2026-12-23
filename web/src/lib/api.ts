// Thin fetch wrapper for the Marrow REST API. Every state-changing request
// carries X-Requested-With, which the server requires as its CSRF check.

export class ApiError extends Error {
  status: number
  constructor(status: number, message: string) {
    super(message)
    this.status = status
  }
}

async function request<T>(method: string, path: string, body?: unknown, signal?: AbortSignal): Promise<T> {
  const res = await fetch('/api/v1' + path, {
    method,
    credentials: 'same-origin',
    signal,
    headers: { 'X-Requested-With': 'marrow', ...(body !== undefined ? { 'Content-Type': 'application/json' } : {}) },
    body: body !== undefined ? JSON.stringify(body) : undefined,
  })
  if (res.status === 204) return undefined as T
  const text = await res.text()
  let data: unknown = null
  try {
    data = text ? JSON.parse(text) : null
  } catch {
    // Not JSON: fall through with the raw text as the message.
  }
  if (!res.ok) {
    const msg = (data as { error?: string } | null)?.error || text || res.statusText
    if (res.status === 401 && !path.startsWith('/auth/') && path !== '/status') {
      window.dispatchEvent(new CustomEvent('marrow:unauthorised'))
    }
    throw new ApiError(res.status, msg)
  }
  return data as T
}

export const api = {
  get: <T>(path: string, signal?: AbortSignal) => request<T>('GET', path, undefined, signal),
  post: <T>(path: string, body?: unknown) => request<T>('POST', path, body ?? {}),
  put: <T>(path: string, body?: unknown) => request<T>('PUT', path, body ?? {}),
  patch: <T>(path: string, body?: unknown) => request<T>('PATCH', path, body ?? {}),
  del: <T>(path: string) => request<T>('DELETE', path),
}

export type Role = 'viewer' | 'requester' | 'editor' | 'admin'

const level: Record<Role, number> = { viewer: 1, requester: 2, editor: 3, admin: 4 }
export const atLeast = (role: Role | undefined, min: Role) => !!role && level[role] >= level[min]

export type Account = {
  id: number
  username: string
  display_name: string
  role: Role
  has_password: boolean
  totp_enabled: boolean
  oidc_linked: boolean
  oidc_rebind_allowed: boolean
  theme_mode: 'light' | 'dark' | 'auto'
  reduced_glass: boolean
  request_quota: number | null
  quota_days: number
  auto_approve: boolean
  disabled: boolean
  created_at: number
}

export type Runtime = {
  in_container: boolean
  kind: 'docker' | 'podman' | 'kubernetes' | 'lxc' | 'bare'
  os: string
  arch: string
  service: string
  version: string
  /** Started as the desktop app: an icon and a start-at-sign-in switch. */
  desktop: boolean
}

export type Status = {
  version: string
  setup_required: boolean
  runtime: Runtime
  auth: { lan_trust: boolean; oidc_enabled: boolean; oidc_label: string; proxy_auth: boolean }
  user: { account: Account; role: Role; via: string } | null
}

export const errorMessage = (e: unknown) => (e instanceof Error ? e.message : String(e))
