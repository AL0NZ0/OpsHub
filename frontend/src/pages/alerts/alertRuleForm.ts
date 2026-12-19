import type { AlertRule, AlertRuleGroup } from '../../api/alertRules'

// 编辑中保留空键和重复键，在提交前给出定位提示，避免 Object.fromEntries 静默覆盖。
export type Field = [string, string]
export interface FormRule extends Omit<AlertRule, 'labels' | 'annotations'> {
  labels: Field[]
  annotations: Field[]
}
export interface FormGroup extends Omit<AlertRuleGroup, 'labels' | 'rules'> {
  labels: Field[]
  rules: FormRule[]
}

export function fromGroups(groups: AlertRuleGroup[]): FormGroup[] {
  return groups.map(group => ({
    ...group, labels: Object.entries(group.labels || {}),
    rules: group.rules.map(rule => ({
      ...rule, labels: Object.entries(rule.labels || {}), annotations: Object.entries(rule.annotations || {}),
    })),
  }))
}

function fields(rows: Field[], context: string) {
  const seen = new Set<string>()
  const pairs = rows.map(([raw, value]) => {
    const key = raw.trim()
    if (!key) throw new Error(context + '有空白键名，请填写或删除该行')
    if (seen.has(key)) throw new Error(context + '键名重复，' + key + ' 只能设置一次')
    seen.add(key)
    return [key, value]
  })
  return Object.fromEntries(pairs)
}

export function toGroups(form: FormGroup[]): AlertRuleGroup[] {
  return form.map((g, gi) => {
    const name = g.name.trim()
    if (!name) throw new Error(`请填写第 ${gi + 1} 组的名称`)
    return {
      name, interval: g.interval?.trim(), labels: fields(g.labels, name + ' 组标签'),
      rules: g.rules.map((rule, ri) => {
        const alert = rule.alert.trim()
        const expr = rule.expr.trim()
        if (!alert) throw new Error(`请填写 ${name} 第 ${ri + 1} 条规则的告警名称`)
        if (!expr) throw new Error(`请填写 ${name} / ${alert} 的查询表达式`)
        const ref = name + ' / ' + alert
        return {
          alert, expr, for: rule.for?.trim(), keep_firing_for: rule.keep_firing_for?.trim(),
          labels: fields(rule.labels, ref + ' 标签'), annotations: fields(rule.annotations, ref + ' 注释'),
        }
      }),
    }
  })
}

export function blankRule(): FormRule {
  return { alert: '', expr: '', for: '5m', labels: [['severity', 'warning']], annotations: [['summary', '']] }
}

export function newGroup(): FormGroup {
  return { name: '', interval: '1m', labels: [], rules: [blankRule()] }
}

export const examples: AlertRule[] = [
  {
    alert: 'InstanceDown', expr: 'up == 0', for: '5m',
    labels: { severity: 'critical' },
    annotations: { summary: '{{ $labels.instance }} 连续 5 分钟抓取失败', description: '采集任务 {{ $labels.job }}，当前值 {{ $value }}' },
  },
  {
    alert: 'HostHighCPU', expr: '100 * (1 - avg by (instance) (rate(node_cpu_seconds_total{mode="idle"}[5m]))) > 90', for: '10m',
    labels: { severity: 'warning' },
    annotations: { summary: '{{ $labels.instance }} CPU 使用率过高', description: '当前使用率 {{ $value | printf "%.1f" }}%' },
  },
  {
    alert: 'PodRestarting', expr: 'increase(kube_pod_container_status_restarts_total[10m]) >= 3', for: '1m',
    labels: { severity: 'warning' },
    annotations: { summary: '{{ $labels.namespace }}/{{ $labels.pod }} 频繁重启' },
  },
]

export const exampleFile: AlertRuleGroup[] = [{ name: 'infrastructure', interval: '1m', rules: [examples[0]] }]
