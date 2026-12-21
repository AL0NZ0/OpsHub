import { useEffect, useSyncExternalStore } from 'react'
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
let sessionError = ''
let loading: { token: string; promise: Promise<Session | null> } | null = null
const listeners = new Set<() => void>()

function subscribe(listener: () => void) {
  listeners.add(listener)
  return () => { listeners.delete(listener) }
}

function emit() {
  listeners.forEach((fn) => fn())
}

export function getSession() {
  return current
}

function setSession(s: Session | null, error = '') {
  current = s
  sessionError = error
  if (s?.username) localStorage.setItem('opshub_user', s.username)
  emit()
}

/** 拉取当前登录用户的角色、权限与集群范围；同一时刻只会有一次请求。 */
export function loadSession(force = false): Promise<Session | null> {
  const token = tokenStore.get()
  if (!token) {
    setSession(null)
    return Promise.resolve(null)
  }
  if (!force && current) return Promise.resolve(current)
  if (loading?.token === token) return loading.promise
  if (sessionError) setSession(null)
  const promise = request<Session>({ url: '/auth/me' })
    .then((s) => {
      if (tokenStore.get() !== token) return null
      setSession(s)
      return s
    })
    .catch((err: unknown) => {
      if (tokenStore.get() === token) setSession(null, err instanceof Error ? err.message : '登录服务暂不可用')
      return null
    })
    .finally(() => {
      if (loading?.token === token) loading = null
    })
  loading = { token, promise }
  return promise
}

export function clearSession() {
  setSession(null)
}

export function useSessionError() {
  return useSyncExternalStore(subscribe, () => sessionError)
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
  const s = useSyncExternalStore(subscribe, getSession)
  useEffect(() => {
    if (tokenStore.get() && !current && !sessionError) void loadSession()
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
  if (!s) return tokenStore.get() ? '/' : '/login'
  const hit = fallbackOrder.find((n) => s.permissions.includes(n.perm))
  return hit ? hit.path : '/no-access'
}
