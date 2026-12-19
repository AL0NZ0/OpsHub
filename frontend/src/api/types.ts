export interface User {
  id: string
  username: string
  createdAt?: string
}

export interface Cluster {
  id: string
  name: string
  server: string
  version: string
  status: 'online' | 'offline' | 'unknown' | string
  nodeCount: number
  note: string
  currentContext: string
  kubeconfigFp: string
  lastSeenAt: string | null
  /** 跳板机主机 ID：apiserver 不可直连时经它转发。留空表示直连。 */
  jumpHostId?: string | null
  /** 连跳板机使用的凭据 ID */
  jumpCredentialId?: string | null
  createdAt: string
  updatedAt: string
}

export interface DiagIssue {
  severity: 'critical' | 'warning' | 'info'
  category: string
  kind: string
  name: string
  namespace?: string
  objectUID?: string
  resource: string
  message: string
  suggestion: string
  evidence: string
  container?: string
  node?: string
  events?: { reason: string; count: number; lastSeen: string; source?: string }[]
}

export interface Diagnosis {
  namespace: string
  generatedAt: string
  durationMs: number
  summary: Record<DiagIssue['severity'] | 'total', number>
  skipped: string[]
  recentWarnings: number
  checks: { kind: string; scanned: number; issues: number; error?: string }[]
  items: DiagIssue[]
}

export interface ClusterOverview {
  version: string
  server: string
  nodeTotal: number
  nodeReady: number
  podTotal: number
  podRunning: number
  podPending: number
  podFailed: number
  podSucceeded: number
  podUnknown?: number
  namespaceCount: number
  deploymentCount: number
  serviceCount: number
  cpuCapacityMilli: number
  memCapacityBytes: number
  cpuAllocatableMilli?: number
  memAllocatableBytes?: number
  cpuRequestMilli: number
  memRequestBytes: number
  hasMetrics: boolean
}

export interface ListResult<T = any> {
  items: T[]
  count: number
}

export type ResourceKind =
  | 'deployments'
  | 'statefulsets'
  | 'daemonsets'
  | 'pods'
  | 'jobs'
  | 'cronjobs'
  | 'services'
  | 'ingresses'
  | 'configmaps'
  | 'secrets'
  | 'pvcs'
  | 'pvs'
  | 'storageclasses'
  | 'replicasets'
  | 'hpas'
  | 'networkpolicies'
  | 'serviceaccounts'
  | 'namespaces'

export interface Alert {
  id: string
  source: string
  fingerprint: string
  status: string
  severity: string
  title: string
  summary: string
  labels: Record<string, any>
  annotations: Record<string, any>
  startsAt: string
  endsAt: string | null
  lastSeenAt: string
  receivedCount: number
  raw: Record<string, any> | null
  createdAt: string
  updatedAt: string
  /** 命中静默时为当前生效的静默，未命中则不存在。 */
  silence?: AlertSilenceHit
  /** 详情接口下发：一键静默时预填的匹配条件。 */
  silenceHints?: string[]
}

/** 告警身上命中的静默摘要，只用于展示「为什么没通知」。 */
export interface AlertSilenceHit {
  id: string
  comment: string
  endsAt: string
  /** 永久静默：endsAt 是远期哨兵，展示时不要算倒计时。 */
  permanent?: boolean
}

export interface AlertSilence {
  id: string
  matchers: string[]
  startsAt: string
  endsAt: string
  comment: string
  createdBy: string
  createdAt: string
  /** 永久静默：endsAt 是后端下发的远期哨兵值，不要按它算倒计时。 */
  permanent?: boolean
}

export interface AlertTarget {
  id: string
  name: string
  url: string
  secret: string
  headers: Record<string, string>
  enabled: boolean
  filterSource: string
  filterSeverity: string
  createdAt: string
  updatedAt: string
}

export interface ForwardLog {
  id: number
  targetId: string
  targetName: string
  alertId: string | null
  event: string
  status: string
  httpStatus: number
  error: string
  createdAt: string
}

export interface GrafanaInstance {
  id: string
  name: string
  baseUrl: string
  hasToken: boolean
  isDefault: boolean
  insecureTls: boolean
  note: string
  createdAt: string
  updatedAt: string
}

export interface GrafanaDashboard {
  uid: string
  title: string
  url: string
  folderTitle: string
  tags: string[]
  embedUrl: string
}

