import { req, request, tokenStore } from './client'

export interface Role {
  id: string
  name: string
  description: string
  builtin: boolean
  permissions: string[]
  clusterScope: 'all' | 'selected'
  clusterIds: string[]
  userCount: number
  createdAt: string
  updatedAt: string
}

export interface UserItem {
  id: string
  username: string
  roleId: string
  roleName: string
  disabled: boolean
  lastLoginAt?: string | null
  createdAt: string
  updatedAt: string
}

export interface PermissionDef {
  key: string
  label: string
  group: string
  groupLabel: string
  description: string
}

export interface PermissionGroup {
  group: string
  groupLabel: string
  items: PermissionDef[]
}

export interface RoleInput {
  name: string
  description: string
  permissions: string[]
  clusterScope: 'all' | 'selected'
  clusterIds: string[]
}

export interface AlertRetentionSettings {
  retentionDays: number
  defaultDays: number
  minDays: number
  maxDays: number
}

export interface AlertPruneResult {
  retentionDays: number
  deletedAlerts: number
  deletedForwardLogs: number
}

export const adminApi = {
  permissions: () => request<PermissionGroup[]>({ url: '/permissions' }),
  users: () => request<UserItem[]>({ url: '/users' }),
  createUser: (data: { username: string; password: string; roleId: string }) =>
    req<UserItem>({ url: '/users', method: 'POST', data }),
  updateUser: (id: string, data: { roleId?: string; disabled?: boolean; password?: string }) =>
    req<UserItem>({ url: `/users/${id}`, method: 'PATCH', data }),
  deleteUser: (id: string) => req({ url: `/users/${id}`, method: 'DELETE' }),
  roles: () => request<Role[]>({ url: '/roles' }),
  createRole: (data: RoleInput) => req<Role>({ url: '/roles', method: 'POST', data }),
  updateRole: (id: string, data: RoleInput) => req<Role>({ url: `/roles/${id}`, method: 'PUT', data }),
  deleteRole: (id: string) => req({ url: `/roles/${id}`, method: 'DELETE' }),
  alertRetention: () => request<AlertRetentionSettings>({ url: '/settings/alert-retention' }),
  updateAlertRetention: (retentionDays: number) =>
    req<AlertRetentionSettings>({ url: '/settings/alert-retention', method: 'PUT', data: { retentionDays } }),
  pruneAlerts: () => req<AlertPruneResult>({ url: '/settings/alert-retention/prune', method: 'POST' }),
}

// ---------- 审计日志 ----------

export interface AuditLog {
  id: number
  actorId: string
  actorName: string
  actorRole: string
  action: string
  module: string
  targetType: string
  targetId: string
  targetName: string
  method: string
  path: string
  statusCode: number
  result: 'success' | 'failed' | 'denied' | string
  detail: Record<string, any>
  ip: string
  userAgent: string
  durationMs: number
  createdAt: string
}

export interface AuditTrend {
  date: string
  label: string
  count: number
  failed: number
}

export interface AuditSummary {
  today: number
  todayFailed: number
  todayDenied: number
  total: number
  trend: AuditTrend[]
  modules: { name: string; count: number }[]
  actors: { name: string; count: number }[]
}

export interface AuditParams {
  page?: number
  pageSize?: number
  actor?: string
  module?: string
  result?: string
  action?: string
  keyword?: string
  from?: string
  to?: string
}

function cleanParams(params: Record<string, any>) {
  const out: Record<string, any> = {}
  for (const [k, v] of Object.entries(params)) {
    if (v !== '' && v !== undefined && v !== null) out[k] = v
  }
  return out
}

export const auditApi = {
  logs: (params: AuditParams) =>
    request<{ items: AuditLog[]; total: number; page: number; pageSize: number }>({
      url: '/audit/logs',
      params: cleanParams(params as Record<string, any>),
    }),
  summary: () => request<AuditSummary>({ url: '/audit/summary' }),
  exportCsv: async (params: AuditParams) => {
    const qs = new URLSearchParams()
    for (const [k, v] of Object.entries(cleanParams(params as Record<string, any>))) qs.set(k, String(v))
    const res = await fetch('/api/v1/audit/export' + (qs.toString() ? '?' + qs.toString() : ''), {
      headers: { Authorization: `Bearer ${tokenStore.get()}` },
    })
    if (!res.ok) {
      let msg = '导出失败'
      try {
        const body = await res.json()
        if (body?.message) msg = body.message
      } catch {
        /* ignore */
      }
      throw new Error(msg)
    }
    const blob = await res.blob()
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = `opshub-audit-${new Date().toISOString().slice(0, 19).replace(/[:T]/g, '-')}.csv`
    document.body.appendChild(a)
    a.click()
    a.remove()
    setTimeout(() => URL.revokeObjectURL(url), 1500)
  },
}
