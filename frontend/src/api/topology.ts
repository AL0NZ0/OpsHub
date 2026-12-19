import { req, request } from './client'

export type TopoStatus = 'ok' | 'degraded' | 'bad' | 'unknown'

export interface TopoMetric {
  label: string
  value: string
}

export interface TopoPod {
  name: string
  phase: string
  ready: boolean
  restarts: number
  reason?: string
  detail?: string
  containers?: string[]
  since?: string
}

export interface TopoAlert {
  id: string
  title: string
  severity: string
  startsAt: string
}

export interface TopoChange {
  at: string
  from: TopoStatus | string
  to: TopoStatus | string
}

export interface TopoNode {
  id: string
  name: string
  /** k8s：自动发现的集群资源；manual：手工维护的业务节点 */
  kind: 'k8s' | 'manual'
  category: string
  role: string
  namespace?: string
  status: TopoStatus
  statusText: string
  reasons?: string[]
  metrics?: TopoMetric[]
  note?: string
  /** 当前异常/降级状态的开始时间（K8s condition 或翻转记录） */
  since?: string
  pods?: TopoPod[]
  alerts?: TopoAlert[]
  alertCount?: number
  flips24h?: number
  history?: TopoChange[]
  x: number
  y: number
}

export interface TopoEdge {
  id: string
  source: string
  target: string
  relation: string
  kind: 'k8s' | 'manual'
}

export interface TopoSnapshot {
  clusterId: string
  nodes: TopoNode[]
  edges: TopoEdge[]
  generatedAt: string
  warnings?: string[]
  truncated?: boolean
}

export interface TopoMetricBinding {
  datasourceId: string
  selector?: string
  requestExpr?: string
  errorExpr?: string
  latencyExpr?: string
  healthExpr?: string
}

export interface TopoDefNode {
  id: string
  name: string
  role: string
  note?: string
  metric?: TopoMetricBinding
}

export interface TopoDefEdge {
  source: string
  target: string
  relation: string
}

export interface TopoPos {
  x: number
  y: number
}

export interface TopologyDoc {
  discovery: { namespaces: string[] }
  nodes: TopoDefNode[]
  edges: TopoDefEdge[]
  positions: Record<string, TopoPos>
  version: number
  updatedBy?: string
  updatedAt?: string
}

export interface TopologyDataSourceOption {
  id: string
  name: string
  isDefault: boolean
}

export interface TopologyMeta {
  definition: TopologyDoc
  namespaces: string[]
  dataSources: TopologyDataSourceOption[]
  canEdit: boolean
}

export const topologyApi = {
  get: (clusterId: string, signal?: AbortSignal) => request<TopologyMeta>({ signal, url: `/clusters/${clusterId}/topology` }),
  snapshot: (clusterId: string, signal?: AbortSignal) => request<TopoSnapshot>({ signal, url: `/clusters/${clusterId}/topology/snapshot` }),
  save: (clusterId: string, doc: TopologyDoc) => req<TopologyDoc>({ url: `/clusters/${clusterId}/topology`, method: 'PUT', data: doc }),
}
