import { useEffect, useState } from 'react'
import { request, tokenStore } from './api/client'

export interface Session {
  id: string
  username: string
  createdAt: string
  lastLoginAt?: string | null
  roleId: string
  roleName: string
  roleBuiltin: boolean
  permissions: string[]
  clusterScope: 'all' | 'selected'
  clusterIds: string[]
}

let current: Session | null = null
let loading: Promise<Session | null> | null = null
const listeners = new Set<() => void>()

function emit() {
  listeners.forEach((fn) => fn())
}

export function getSession() {
  return current
}

export function setSession(s: Session | null) {
  current = s
  if (s?.username) localStorage.setItem('opshub_user', s.username)
  emit()
}

/** 拉取当前登录用户的角色、权限与集群范围；同一时刻只会有一次请求。 */
export function loadSession(force = false): Promise<Session | null> {
  if (!tokenStore.get()) {
    setSession(null)
    return Promise.resolve(null)
  }
  if (!force && current) return Promise.resolve(current)
  if (loading) return loading
  loading = request<Session>({ url: '/auth/me' })
    .then((s) => {
      setSession(s)
      return s
    })
    .catch(() => {
      setSession(null)
      return null
    })
    .finally(() => {
      loading = null
    })
  return loading
}

export function clearSession() {
  current = null
  emit()
}

export function can(perm: string): boolean {
  return !!current && current.permissions.includes(perm)
}

export function canAny(...perms: string[]): boolean {
  return !!current && perms.some((p) => current!.permissions.includes(p))
}

export function canAccessCluster(id: string): boolean {
  if (!current) return false
  return current.clusterScope !== 'selected' || current.clusterIds.includes(id)
}

/** 订阅会话变化；首次挂载时若尚未加载会自动触发 /auth/me。 */
export function useSession(): Session | null {
  const [s, setS] = useState<Session | null>(current)
  useEffect(() => {
    const cb = () => setS(current)
    listeners.add(cb)
    if (tokenStore.get() && !current) void loadSession()
    cb()
    return () => {
      listeners.delete(cb)
    }
  }, [])
  return s
}

export interface NavPerm {
  path: string
  perm: string
}

const fallbackOrder: NavPerm[] = [
  { path: '/', perm: 'clusters:view' },
  { path: '/ansible', perm: 'ansible:view' },
  { path: '/alerts', perm: 'alerts:view' },
  { path: '/dashboards', perm: 'dashboards:view' },
  { path: '/datasources', perm: 'datasources:view' },
  { path: '/query', perm: 'query:view' },
  { path: '/audit', perm: 'audit:view' },
  { path: '/admin', perm: 'users:manage' },
]

/** 无首页权限时，登录后进入第一个可访问的入口。 */
export function firstAllowedPath(s: Session | null): string {
  if (!s) return '/login'
  const hit = fallbackOrder.find((n) => s.permissions.includes(n.perm))
  return hit ? hit.path : '/no-access'
}
