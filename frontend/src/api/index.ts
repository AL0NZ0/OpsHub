import { req, request, tokenStore } from './client'
import type { Alert, AlertTarget, Cluster, ClusterOverview, Diagnosis, ForwardLog, GrafanaDashboard, GrafanaInstance, ListResult, ResourceKind, User } from './types'

// ---------- auth ----------
export const authApi = {
  login: (username: string, password: string) =>
    request<{ token: string; expiresAt: string; user: User }>({ url: '/auth/login', method: 'POST', data: { username, password } }),
  me: () => request<User>({ url: '/auth/me' }),
  logout: async () => {
    try {
      await request({ url: '/auth/logout', method: 'POST' })
    } finally {
      tokenStore.clear()
    }
  },
  changePassword: (oldPassword: string, newPassword: string) =>
    req({ url: '/auth/password', method: 'POST', data: { oldPassword, newPassword } }),
}

export const systemApi = {
  info: () => request<Record<string, any>>({ url: '/system/info' }),
  version: () => request<Record<string, any>>({ url: '/version' }),
}

// ---------- clusters ----------
export const clusterApi = {
  list: (signal?: AbortSignal) => request<Cluster[]>({ signal, url: '/clusters' }),
  get: (id: string, signal?: AbortSignal) => request<Cluster>({ signal, url: `/clusters/${id}` }),
  create: (data: { name: string; kubeconfig: string; context?: string; note?: string; jumpHostId?: string; jumpCredentialId?: string }) =>
    req<Cluster>({ url: '/clusters', method: 'POST', data }),
  update: (id: string, data: { name?: string; kubeconfig?: string; context?: string; note?: string; jumpHostId?: string; jumpCredentialId?: string }) =>
    req<Cluster>({ url: `/clusters/${id}`, method: 'PATCH', data }),
  remove: (id: string) => req({ url: `/clusters/${id}`, method: 'DELETE' }),
  check: (id: string) => req<Cluster>({ url: `/clusters/${id}/check`, method: 'POST' }),
}

// ---------- cluster scoped helpers ----------
const KB = (id: string) => `/clusters/${id}/k8s`
const nsQuery = (ns?: string) => (ns ? { namespace: ns } : {})

export interface ResourceDataEntry {
  key: string
  value: string
  base64?: string
  binary: boolean
  bytes: number
  source: string
}

export interface ResourceData {
  kind: string
  namespace: string
  name: string
  type?: string
  immutable: boolean
  entries: ResourceDataEntry[]
}

export const k8sApi = {
  overview: (id: string, signal?: AbortSignal) => request<ClusterOverview>({ signal, url: `${KB(id)}/overview` }),
  namespaces: (id: string, signal?: AbortSignal) => request<ListResult>({ signal, url: `${KB(id)}/namespaces` }),
  nodes: (id: string, signal?: AbortSignal) => request<ListResult>({ signal, url: `${KB(id)}/nodes` }),
  node: (id: string, name: string, signal?: AbortSignal) => request<Record<string, any>>({ signal, url: `${KB(id)}/nodes/${name}` }),
  changeNodeLabel: (id: string, name: string, data: { uid: string; action: 'add' | 'remove'; key: string; value: string }) =>
    req({ url: `${KB(id)}/nodes/${encodeURIComponent(name)}/labels`, method: 'PATCH', data }),
  cordon: (id: string, name: string, on: boolean) => req({ url: `${KB(id)}/nodes/${name}/${on ? 'cordon' : 'uncordon'}`, method: 'POST' }),
  deleteNode: (id: string, name: string) => req({ url: `${KB(id)}/nodes/${name}`, method: 'DELETE' }),

  list: (id: string, kind: ResourceKind, ns?: string, signal?: AbortSignal) => request<ListResult>({ signal, url: `${KB(id)}/${kind}`, params: nsQuery(ns) }),
  deploymentDetail: (id: string, ns: string, name: string, signal?: AbortSignal) => request<Record<string, any>>({ signal, url: `${KB(id)}/deployments/${ns}/${name}` }),
  podDetail: (id: string, ns: string, name: string, signal?: AbortSignal) => request<Record<string, any>>({ signal, url: `${KB(id)}/pods/${ns}/${name}` }),
  events: (id: string, ns?: string, type?: string, signal?: AbortSignal, objectUID?: string) =>
    request<ListResult>({ signal, url: `${KB(id)}/events`, params: { ...nsQuery(ns), ...(type ? { type } : {}), objectUID: objectUID || undefined } }),
  metrics: (id: string, scope: 'pods' | 'nodes', ns?: string, signal?: AbortSignal) => request<Record<string, any>>({ signal, url: `${KB(id)}/metrics`, params: { ...nsQuery(ns), scope } }),
  diagnose: (id: string, signal?: AbortSignal, ns?: string) => request<Diagnosis>({ signal, url: `${KB(id)}/diagnose`, params: nsQuery(ns) }),
  crds: (id: string, signal?: AbortSignal) => request<ListResult>({ signal, url: `${KB(id)}/crds` }),
  customList: (id: string, group: string, version: string, plural: string, ns?: string, signal?: AbortSignal) =>
    request<{ items: any[]; count: number; kind: string; group: string; version: string; plural: string; scope: string; namespaced: boolean }>({
      signal, url: `${KB(id)}/custom/${group}/${version}/${plural}`,
      params: nsQuery(ns),
    }),
  customGetYaml: (id: string, group: string, version: string, plural: string, ns: string | undefined, name: string) =>
    request<{ yaml: string }>({ url: `${KB(id)}/custom/${group}/${version}/${plural}/${name}/yaml`, params: nsQuery(ns) }),
  customPutYaml: (id: string, group: string, version: string, plural: string, ns: string | undefined, name: string, yaml: string) =>
    req<{ yaml: string }>({ url: `${KB(id)}/custom/${group}/${version}/${plural}/${name}/yaml`, method: 'PUT', data: { yaml }, params: nsQuery(ns) }),
  customDelete: (id: string, group: string, version: string, plural: string, ns: string | undefined, name: string) =>
    req({ url: `${KB(id)}/custom/${group}/${version}/${plural}/${name}`, method: 'DELETE', params: nsQuery(ns) }),
  createResource: (id: string, yaml: string) =>
    req<{ apiVersion: string; kind: string; namespace: string; name: string }>({ url: `${KB(id)}/resources`, method: 'POST', data: { yaml } }),

  getYaml: (id: string, kind: string, ns: string | undefined, name: string) =>
    request<{ yaml: string }>({ url: `${KB(id)}/${kind}/${ns ? `${ns}/${name}` : name}/yaml` }),
  putYaml: (id: string, kind: string, ns: string | undefined, name: string, yaml: string) =>
    req<{ yaml: string }>({ url: `${KB(id)}/${kind}/${ns ? `${ns}/${name}` : name}/yaml`, method: 'PUT', data: { yaml } }),
  /** ConfigMap / Secret 解码后的数据（Secret 的 base64 值返回明文；二进制条目返回 base64 原文） */
  resourceData: (id: string, kind: 'configmaps' | 'secrets', ns: string, name: string) =>
    request<ResourceData>({ url: `${KB(id)}/${kind}/${ns}/${name}/data` }),

  remove: (id: string, kind: string, ns: string, name: string) => req({ url: `${KB(id)}/${kind}/${ns}/${name}`, method: 'DELETE' }),
  scale: (id: string, kind: string, ns: string, name: string, replicas: number) =>
    req({ url: `${KB(id)}/${kind}/${ns}/${name}/scale`, method: 'POST', data: { replicas } }),
  restart: (id: string, kind: string, ns: string, name: string) => req({ url: `${KB(id)}/${kind}/${ns}/${name}/restart`, method: 'POST' }),
  updateImage: (id: string, kind: string, ns: string, name: string, container: string, image: string) =>
    req({ url: `${KB(id)}/${kind}/${ns}/${name}/image`, method: 'POST', data: { container, image } }),

  /** Pod 日志流：fetch 读 ReadableStream，返回中止函数 */
  streamPodLogs: async (
    id: string,
    ns: string,
    name: string,
    opts: { container?: string; tail?: number; follow?: boolean; previous?: boolean; timestamps?: boolean },
    onChunk: (text: string) => void,
    signal: AbortSignal,
  ) => {
    const q = new URLSearchParams()
    if (opts.container) q.set('container', opts.container)
    q.set('tail', String(opts.tail ?? 500))
    if (opts.follow) q.set('follow', '1')
    if (opts.previous) q.set('previous', '1')
    if (opts.timestamps) q.set('timestamps', '1')
    // 注意：这里是原生 fetch（不走 axios baseURL），必须显式带 /api/v1 前缀
    const resp = await fetch(`/api/v1${KB(id)}/pods/${ns}/${name}/logs?${q.toString()}`, {
      headers: { Authorization: `Bearer ${tokenStore.get()}` },
      signal,
    })
    if (!resp.ok) {
      let msg = `请求失败 (${resp.status})`
      try {
        const j = await resp.json()
        msg = j.message || msg
      } catch {
        /* ignore */
      }
      throw new Error(msg)
    }
    if ((resp.headers.get('content-type') || '').includes('text/html')) {
      throw new Error('日志接口返回了 HTML 页面（路由前缀错误或接口不可用）')
    }
    const reader = resp.body?.getReader()
    if (!reader) return
    const decoder = new TextDecoder()
    for (;;) {
      const { value, done } = await reader.read()
      if (done) break
      if (value) onChunk(decoder.decode(value, { stream: true }))
    }
    const rest = decoder.decode()
    if (rest) onChunk(rest)
  },

  execUrl: (id: string, ns: string, name: string, container?: string, command?: string) => {
    // 原生 WebSocket 不走 axios baseURL，必须显式带 /api/v1 前缀
    const proto = window.location.protocol === 'https:' ? 'wss' : 'ws'
    const q = new URLSearchParams()
    if (container) q.set('container', container)
    if (command) q.set('command', command)
    return `${proto}://${window.location.host}/api/v1${KB(id)}/pods/${ns}/${name}/exec?${q.toString()}`
  },
}

// ---------- alerts ----------
type TargetInput = Pick<AlertTarget, 'name' | 'enabled' | 'filterSource' | 'filterSeverity'> & {
  url?: string
  secret?: string
  headers?: Record<string, string>
  updatedAt?: string
}

export const alertApi = {
  list: (params: Record<string, any>, signal?: AbortSignal) => request<{ items: Alert[]; total: number; limit: number; offset: number; hiddenSilenced?: number }>({ signal, url: '/alerts', params: { ...params, compact: 1 } }),
  stats: (signal?: AbortSignal) => request<Record<string, number>>({ signal, url: '/alerts/stats' }),
  get: (id: string, signal?: AbortSignal) => request<Alert>({ signal, url: `/alerts/${id}` }),
  ingestInfo: (signal?: AbortSignal) => request<{ basePath: string; tokenRequired: boolean; tokenHeader: string; tokenQuery: string; tokenBearer: boolean; sources: string[] }>({ signal, url: '/alerts/ingest-info' }),
  targets: (signal?: AbortSignal) => request<AlertTarget[]>({ signal, url: '/alert-targets' }),
  createTarget: (data: TargetInput) => req<AlertTarget>({ url: '/alert-targets', method: 'POST', data }),
  updateTarget: (id: string, data: TargetInput) => req<AlertTarget>({ url: `/alert-targets/${id}`, method: 'PUT', data }),
  deleteTarget: (id: string) => req({ url: `/alert-targets/${id}`, method: 'DELETE' }),
  testTarget: (id: string) => req<{ ok: boolean; httpStatus: number }>({ url: `/alert-targets/${id}/test`, method: 'POST' }),
  logs: (limit = 50, signal?: AbortSignal) => request<ForwardLog[]>({ signal, url: '/alert-forward-logs', params: { limit } }),
}

// ---------- grafana ----------
export const grafanaApi = {
  list: () => request<GrafanaInstance[]>({ url: '/grafana' }),
  create: (data: Record<string, any>) => req<GrafanaInstance>({ url: '/grafana', method: 'POST', data }),
  update: (id: string, data: Record<string, any>) => req<GrafanaInstance>({ url: `/grafana/${id}`, method: 'PATCH', data }),
  remove: (id: string) => req({ url: `/grafana/${id}`, method: 'DELETE' }),
  test: (id: string) => req<{ ok: boolean; health: Record<string, any> }>({ url: `/grafana/${id}/test`, method: 'POST' }),
  dashboards: (id: string) => request<{ items: GrafanaDashboard[]; count: number }>({ url: `/grafana/${id}/dashboards` }),
  proxyBase: (id: string) => `/api/v1/grafana/${id}/proxy`,
}

/** Grafana 实例增删改事件（可视化大盘的 Grafana 实例抽屉 / 导入页同步刷新） */
export const GRAFANA_INSTANCES_EVENT = 'opshub:grafana-instances'

// ---------- 统一数据源 ----------
export interface DataSource {
  id: string
  name: string
  type: string
  url: string
  authType: 'none' | 'basic' | 'bearer' | 'apikey' | string
  username: string
  hasSecret: boolean
  insecureTls: boolean
  isDefault: boolean
  note: string
  extra: Record<string, any> & { indexPattern?: string; timeField?: string; messageField?: string }
  createdAt: string
  updatedAt: string
}

export interface PromPoint {
  t: number
  v: string
}

export interface PromSeries {
  metric: Record<string, string>
  points: PromPoint[]
}

export interface PromQueryResult {
  resultType: string
  series: PromSeries[]
  stats: { durationMs: number; seriesCount: number; pointCount: number }
  warnings?: string[]
  infos?: string[]
}

export interface MetricMeta {
  type?: string
  help?: string
  unit?: string
}

export const datasourceApi = {
  list: (signal?: AbortSignal) => request<DataSource[]>({ signal, url: '/datasources' }),
  get: (id: string) => request<DataSource>({ url: `/datasources/${id}` }),
  create: (data: Record<string, any>) => req<DataSource>({ url: '/datasources', method: 'POST', data }),
  update: (id: string, data: Record<string, any>) => req<DataSource>({ url: `/datasources/${id}`, method: 'PATCH', data }),
  remove: (id: string) => req({ url: `/datasources/${id}`, method: 'DELETE' }),
  test: (id: string) => req<{ ok: boolean; version?: string; revision?: string; goVersion?: string; type?: string; url?: string; indexPattern?: string; message?: string }>({ url: `/datasources/${id}/test`, method: 'POST', timeout: 305000 }),
}

/** Prometheus 查询接口 */
export const promApi = {
  query: (dsId: string, expr: string, time?: number, signal?: AbortSignal) =>
    request<PromQueryResult>({ signal, url: `/datasources/${dsId}/prometheus/query`, method: 'POST', data: { expr, ...(time ? { time } : {}) }, timeout: 60000 }),
  queryRange: (dsId: string, expr: string, start: number, end: number, step: number, signal?: AbortSignal) =>
    request<PromQueryResult>({ signal, url: `/datasources/${dsId}/prometheus/query_range`, method: 'POST', data: { expr, start, end, step }, timeout: 60000 }),
  labels: (dsId: string) => request<string[]>({ url: `/datasources/${dsId}/prometheus/labels`, timeout: 60000 }),
  labelValues: (dsId: string, name: string, match?: string[]) => {
    const qs = match && match.length ? '?' + match.map((m) => 'match%5B%5D=' + encodeURIComponent(m)).join('&') : ''
    return request<string[]>({ url: `/datasources/${dsId}/prometheus/labels/${encodeURIComponent(name)}/values${qs}`, timeout: 60000 })
  },
  metrics: (dsId: string) => request<string[]>({ url: `/datasources/${dsId}/prometheus/metrics`, timeout: 60000 }),
  metadata: (dsId: string) => request<Record<string, MetricMeta[]>>({ url: `/datasources/${dsId}/prometheus/metadata`, timeout: 60000 }),
}

/** 数据源变更事件（查询页等同步刷新） */
export const DATASOURCES_EVENT = 'opshub:datasources'



// ---------- 自研可视化大盘（兼容 Grafana dashboard JSON：导入 / 导出 / 渲染） ----------
export interface DashboardMeta {
  id: string
  uid: string
  title: string
  folder: string
  tags: string[]
  description: string
  datasourceId: string | null
  source: string
  createdAt: string
  updatedAt: string
}

export interface DashboardDetail extends DashboardMeta {
  data: any
}

export const dashboardApi = {
  list: (signal?: AbortSignal) => request<DashboardMeta[]>({ signal, url: '/dashboards' }),
  get: (id: string) => request<DashboardDetail>({ url: `/dashboards/${id}` }),
  importDash: (data: { dashboard: any; folder?: string; source?: string; datasourceId?: string; overwrite?: boolean }) =>
    request<DashboardDetail>({ url: '/dashboards/import', method: 'POST', data }),
  update: (id: string, data: Partial<{ title: string; folder: string; tags: string[]; description: string; datasourceId: string; data: any }>) =>
    request<DashboardDetail>({ url: `/dashboards/${id}`, method: 'PATCH', data }),
  remove: (id: string) => req({ url: `/dashboards/${id}`, method: 'DELETE' }),
  exportRaw: (id: string) => request<Blob>({ url: `/dashboards/${id}/export`, responseType: 'blob' }),
}

/** 可视化大盘（Grafana 兼容）数据变化事件 */
export const DASHBOARDS_EVENT = 'opshub:dashboards'
