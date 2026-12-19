import type { PromQueryResult, PromSeries } from './api'

/** 图表 / 图例配色（与常见监控面板风格接近，10 色循环） */
export const SERIES_COLORS = ['#0064c8', '#00b42a', '#ff7d00', '#f53f3f', '#722ed1', '#13c2c2', '#eb2f96', '#faad14', '#2f54eb', '#a0d911']

export function seriesColor(i: number) {
  return SERIES_COLORS[i % SERIES_COLORS.length]
}

/** 把 Prometheus 的 metric 标签格式化为 `name{k="v", ...}`（按 key 排序，标量/无标签返回 `标量`） */
export function formatMetric(metric: Record<string, string> | undefined | null): string {
  const m = metric || {}
  const name = m.__name__ || ''
  const rest = Object.keys(m)
    .filter((k) => k !== '__name__')
    .sort()
    .map((k) => `${k}="${m[k]}"`)
  if (!name && !rest.length) return '标量'
  return name + (rest.length ? `{${rest.join(', ')}}` : '')
}

/** 数值展示：保留原始特殊值（NaN/Inf），普通数值限制到 6 位有效数字，极大/极小转科学计数法 */
export function fmtVal(raw: string | undefined | null): string {
  if (raw === undefined || raw === null || raw === '') return '-'
  const s = String(raw)
  if (s === 'NaN' || s === '+Inf' || s === '-Inf' || s === 'Inf') return s
  const n = Number(s)
  if (!Number.isFinite(n)) return s
  if (n === 0) return '0'
  const abs = Math.abs(n)
  if (abs >= 1e9 || abs < 1e-4) {
    return n.toExponential(4).replace(/\.?0+e/, 'e')
  }
  if (Number.isInteger(n)) return String(n)
  return String(Number(n.toPrecision(6)))
}

/** 把 "15s" / "1m" / "30"（默认秒）解析为秒；非法或空返回 0（0 表示自动） */
export function parseDurationSeconds(input: string): number {
  const s = (input || '').trim()
  if (!s) return 0
  const m = s.match(/^(\d+(?:\.\d+)?)(ms|s|m|h|d)?$/i)
  if (!m) return NaN
  const v = Number(m[1])
  const unit = (m[2] || 's').toLowerCase()
  const mul = unit === 'ms' ? 0.001 : unit === 's' ? 1 : unit === 'm' ? 60 : unit === 'h' ? 3600 : 86400
  return v * mul
}

export function fmtClock(tsSec: number, withDate = false): string {
  const d = new Date(tsSec * 1000)
  const p = (n: number) => String(n).padStart(2, '0')
  const hms = `${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`
  if (!withDate) return hms
  return `${p(d.getMonth() + 1)}-${p(d.getDate())} ${hms.slice(0, 5)}`
}

export function fmtDateTime(tsSec: number): string {
  const d = new Date(tsSec * 1000)
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`
}

/** 坐标轴时间格式：跨度大时带日期，跨度小时只显示时分秒 */
export function fmtAxisTime(tsSec: number, spanSec: number): string {
  const d = new Date(tsSec * 1000)
  const p = (n: number) => String(n).padStart(2, '0')
  if (spanSec >= 2 * 86400) return `${p(d.getMonth() + 1)}-${p(d.getDate())}`
  if (spanSec >= 12 * 3600) return `${p(d.getHours())}:${p(d.getMinutes())}`
  return `${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`
}

/** 按名称排序并分配稳定颜色 */
export function prepareChartSeries(series: PromSeries[]): { name: string; color: string; series: PromSeries }[] {
  return [...series]
    .map((s) => ({ name: formatMetric(s.metric), series: s }))
    .sort((a, b) => a.name.localeCompare(b.name))
    .map((it, i) => ({ ...it, color: seriesColor(i) }))
}

/** 导出查询结果为 CSV（长表：series,timestamp,value） */
export function resultToCsv(result: PromQueryResult): string {
  const esc = (v: string) => `"${String(v).replace(/"/g, '""')}"`
  const lines = ['series,timestamp,value']
  for (const s of result.series) {
    const name = formatMetric(s.metric)
    for (const p of s.points) {
      lines.push(`${esc(name)},${new Date(p.t * 1000).toISOString()},${p.v}`)
    }
  }
  return lines.join('\n') + '\n'
}
