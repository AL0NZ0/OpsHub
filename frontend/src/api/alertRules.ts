import { request } from './client'

export interface AlertRule {
  alert: string
  expr: string
  for?: string
  keep_firing_for?: string
  labels?: Record<string, string>
  annotations?: Record<string, string>
}

export interface AlertRuleGroup {
  name: string
  interval?: string
  labels?: Record<string, string>
  rules: AlertRule[]
}

export interface AlertRuleDraft {
  name: string
  datasourceId: string
  enabled: boolean
  groups: AlertRuleGroup[]
  updatedAt?: string
}

export interface RuleState {
  group: string
  alert: string
  pending: number
  firing: number
  lastEvaluatedAt?: string
  error?: string
}

export interface RuleSwitch {
  group: string
  alert: string
  enabled: boolean
  updatedAt: string
}

export interface RuleFile extends AlertRuleDraft {
  id: string
  createdAt: string
  updatedAt: string
  datasourceName: string
  states: RuleState[]
  /** 只有被显式关闭过的规则才有记录，没出现即视为启用。 */
  switches?: RuleSwitch[]
}

export interface RuleResult {
  group: string
  alert: string
  error?: string
  total: number
  samples: Array<{ labels: Record<string, string>; annotations: Record<string, string>; value: string }>
}

const base = '/alert-rules'
export const alertRulesApi = {
  list: (signal?: AbortSignal) => request<RuleFile[]>({ url: base, signal }),
  save: (data: AlertRuleDraft, id?: string) =>
    request<RuleFile>({ url: id ? base + '/' + id : base, method: id ? 'PUT' : 'POST', data }),
  remove: (id: string) => request({ url: base + '/' + id, method: 'DELETE' }),
  // 单条规则的启停走独立子资源：它不属于规则 YAML，所以不传 updatedAt，
  // 也就不会和正在编辑的规则抢版本号。组名与告警名要编码，规则名允许空格。
  setSwitch: (id: string, group: string, alert: string, enabled: boolean) =>
    request<RuleFile>({
      url: `${base}/${id}/rules/${encodeURIComponent(group)}/${encodeURIComponent(alert)}`,
      method: 'PUT', data: { enabled },
    }),
  convert: (data: { yaml: string } | { groups: AlertRuleGroup[] }, signal?: AbortSignal) =>
    request<{ yaml: string; groups: AlertRuleGroup[] }>({ url: base + '/convert', method: 'POST', data, signal }),
  preview: (data: Pick<AlertRuleDraft, 'datasourceId' | 'groups'>, signal?: AbortSignal) =>
    request<{ results: RuleResult[] }>({ url: base + '/preview', method: 'POST', data, signal, timeout: 120000 }),
}
