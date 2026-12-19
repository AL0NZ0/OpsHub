import { useEffect, useMemo, useState } from 'react'
import { Empty, Spin, Tooltip } from 'antd'
import { ExpandOutlined, InfoCircleOutlined } from '@ant-design/icons'
import { promApi, type PromSeries } from '../../api'
import TimeSeriesChart from '../TimeSeriesChart'
import PieChartBody, { pieColor, type PieRow } from './PieChart'
import {
  buildBuiltins,
  buildTableModel,
  calcStep,
  computeRightAxisUnit,
  computeSeriesAxis,
  formatValue,
  mapValue,
  normalizeColor,
  panelBaseField,
  panelKind,
  reducePoints,
  resolveFieldProps,
  resolvePanelDatasource,
  seriesDisplayName,
  substituteVars,
  targetIsInstant,
  thresholdColor,
  type DsLite,
  type FieldProps,
  type GfDashboard,
  type GfPanel,
  type GfTarget,
  type LayoutItem,
  type TableColumnModel,
  type VarState,
} from '../../grafanaCompat'

export interface PanelCtx {
  dash: GfDashboard
  dsList: DsLite[]
  dashboardDsId?: string
  states: Record<string, VarState>
  /** 变量变化 / 时间范围 / 手动或自动刷新时递增，触发面板重新查询 */
  tick: number
  startSec: number
  endSec: number
  /** 大盘网格容器宽度（估算查询步长与内置变量 $__interval） */
  gridWidth: number
}

interface TargetResult {
  target: GfTarget
  dsId: string
  series: PromSeries[]
  error?: string
}

interface PanelData {
  loading: boolean
  results: TargetResult[]
}

/** 面板查询：每个未隐藏 target 独立查询并各自汇总错误（单 target 失败不影响其它 target） */
function usePanelData(panel: GfPanel, item: LayoutItem, ctx: PanelCtx, zoomed?: boolean): PanelData {
  const [data, setData] = useState<PanelData>({ loading: true, results: [] })
  const kind = panelKind(panel)
  const targets = useMemo(
    () => (Array.isArray(panel.targets) ? panel.targets.filter((t) => t && !t.hide && t.expr && String(t.expr).trim()) : []),
    [panel],
  )
  useEffect(() => {
    if (kind === 'text' || kind === 'row' || !targets.length) {
      setData({ loading: false, results: [] })
      return
    }
    if (!ctx.gridWidth) return
    const controller = new AbortController()
    setData((prev) => ({ loading: true, results: prev.results }))
    const widthPx = zoomed
      ? Math.max(480, Math.round(window.innerWidth * 0.85))
      : Math.max(120, Math.round((item.pos.w / 24) * Math.max(320, ctx.gridWidth)))
    const builtins = buildBuiltins(ctx.startSec, ctx.endSec, widthPx)
    const step = calcStep(ctx.startSec, ctx.endSec, widthPx)
    Promise.all(
      targets.map(async (target): Promise<TargetResult> => {
        const dsId = resolvePanelDatasource(ctx.dash, panel, target, ctx.dsList, ctx.dashboardDsId, ctx.states)
        const expr = substituteVars(String(target.expr || ''), ctx.states, builtins)
        if (!dsId) return { target, dsId, series: [], error: '没有可用的 Prometheus 数据源' }
        try {
          if (targetIsInstant(panel.type, target, panel.options?.graphMode)) {
            const r = await promApi.query(dsId, expr, ctx.endSec, controller.signal)
            return { target, dsId, series: r.series || [] }
          }
          const r = await promApi.queryRange(dsId, expr, ctx.startSec, ctx.endSec, step, controller.signal)
          return { target, dsId, series: r.series || [] }
        } catch (e: any) {
          return { target, dsId, series: [], error: e?.message || '查询失败' }
        }
      }),
    ).then((results) => {
      if (!controller.signal.aborted) setData({ loading: false, results })
    })
    return () => {
      controller.abort()
    }
  }, [kind, targets, item.pos.w, ctx, zoomed])
  return data
}

interface Row {
  name: string
  value: number | null
  text: string
  color: string
  props: FieldProps
  /** 原始序列点（stat 的 graphMode=area/line 迷你图用） */
  points?: { t: number; v: string }[]
}

function uniqueSeriesNames(flat: { series: PromSeries; target: GfTarget }[]): { name: string; series: PromSeries }[] {
  const used = new Map<string, number>()
  return flat.map(({ series, target }) => {
    const base = seriesDisplayName(series, target)
    const n = (used.get(base) || 0) + 1
    used.set(base, n)
    return { name: n > 1 ? `${base} (${n})` : base, series }
  })
}

function colorFor(props: FieldProps, value: number | null): string {
  if (props.colorMode === 'fixed') return normalizeColor(props.fixedColor, '#5794f2')
  return props.thresholds.length ? thresholdColor(value, props.thresholds, '#73bf69') : '#73bf69'
}

/* ------------------------------ 各面板类型渲染 ------------------------------ */

/** stat 的 graphMode=area/line 迷你图：绝对定位铺在面板底部，作为数字的背景（对齐 Grafana） */
function Sparkline({ points, color }: { points: { t: number; v: string }[]; color: string }) {
  if (!points || points.length < 2) return null
  const nums: number[] = []
  for (const p of points) {
    const v = Number(p.v)
    nums.push(Number.isFinite(v) ? v : NaN)
  }
  const valid = nums.filter((v) => !Number.isNaN(v))
  if (valid.length < 2) return null
  const mn = Math.min(...valid)
  const mx = Math.max(...valid)
  const span = mx - mn || 1
  const w = 100
  const h = 100
  let d = ''
  let pen = false
  nums.forEach((v, i) => {
    if (Number.isNaN(v)) {
      pen = false
      return
    }
    const x = (i / Math.max(1, nums.length - 1)) * w
    const y = h - ((v - mn) / span) * (h - 2) - 1
    d += `${pen ? 'L' : 'M'}${x.toFixed(2)} ${y.toFixed(2)}`
    pen = true
  })
  if (!d) return null
  return (
    <svg className="dash-stat-spark" viewBox={`0 0 ${w} ${h}`} preserveAspectRatio="none" aria-hidden="true">
      <path d={`${d}L${w} ${h}L0 ${h}Z`} fill={withAlpha(color, 0.14)} stroke="none" />
      <path d={d} fill="none" stroke={withAlpha(color, 0.55)} strokeWidth={1.2} vectorEffect="non-scaling-stroke" />
    </svg>
  )
}

function StatBody({ panel, rows, bodyH }: { panel: GfPanel; rows: Row[]; bodyH: number }) {
  const textMode = panel.options?.textMode || 'auto'
  const graphMode = String(panel.options?.graphMode || 'none')
  const many = rows.length > 1
  const showName = textMode === 'value_and_name' || textMode === 'name' || ((textMode === 'auto' || !textMode) && many)
  const showValue = textMode !== 'name'
  const perRow = bodyH / Math.max(1, rows.length)
  const fs = many ? Math.max(13, Math.min(24, perRow * 0.4)) : Math.max(20, Math.min(54, bodyH * 0.44))
  const spark = graphMode === 'area' || graphMode === 'line'
  return (
    <div className={`dash-stat ${many ? 'many' : 'single'}${spark ? ' with-spark' : ''}`} style={{ justifyContent: panel.options?.textMode === 'value' || many ? 'center' : 'center' }}>
      {spark && rows.length === 1 && <Sparkline points={rows[0].points || []} color={rows[0].color} />}
      {rows.map((r, i) => (
        <div className="dash-stat-row" key={i} data-name={r.name}>
          {showName && (
            <div className="dash-stat-name" style={{ fontSize: many ? 12 : 13 }} title={r.name}>
              {r.props.displayName || r.name}
            </div>
          )}
          {showValue && (
            <div className="dash-stat-value" style={{ color: r.color, fontSize: fs }} title={r.text}>
              {r.text}
            </div>
          )}
          {spark && many && <Sparkline points={r.points || []} color={r.color} />}
        </div>
      ))}
    </div>
  )
}

function GaugeSvg({ row, compact }: { row: Row; compact: boolean }) {
  const L = Math.PI * 80
  let mn = row.props.min
  let mx = row.props.max
  if (mn === null) mn = 0
  if (mx === null) {
    const tmax = row.props.thresholds.reduce((a, s) => (s.value !== null ? Math.max(a, s.value) : a), -Infinity)
    mx = Math.max(tmax > 0 ? tmax : 0, row.value ?? 0, 100)
  }
  const span = Math.max(1e-9, mx - mn)
  const ratio = row.value === null || !Number.isFinite(row.value) ? 0 : Math.max(0, Math.min(1, (row.value - mn) / span))
  const txt = row.text
  const tfs = txt.length > 10 ? 20 : txt.length > 7 ? 26 : 36
  return (
    <svg viewBox="0 0 200 132" className="dash-gauge-svg" preserveAspectRatio="xMidYMid meet" role="img" aria-label={row.text}>
      <path d="M 20 100 A 80 80 0 0 1 180 100" fill="none" stroke="#e8ebf0" strokeWidth={16} strokeLinecap="round" />
      {ratio > 0 && (
        <path
          d="M 20 100 A 80 80 0 0 1 180 100"
          fill="none"
          stroke={row.color}
          strokeWidth={16}
          strokeLinecap="round"
          strokeDasharray={`${(ratio * L).toFixed(2)} ${L.toFixed(2)}`}
        />
      )}
      <text x="100" y={compact ? 96 : 94} textAnchor="middle" fontSize={tfs} fontWeight={600} fill={row.color}>
        {txt}
      </text>
      {!compact && (row.props.displayName || row.name) && (row.props.displayName || row.name) !== '标量' && (
        <text x="100" y="126" textAnchor="middle" fontSize="11" fill="#86909c">
          {row.props.displayName || row.name}
        </text>
      )}
    </svg>
  )
}

function parseRgb(color: string): [number, number, number] {
  const c = normalizeColor(color, '#5794f2')
  const hex = /^#([0-9a-f]{3}|[0-9a-f]{6})$/i.exec(c)
  if (hex) {
    const h = hex[1].length === 3 ? hex[1].split('').map((x) => x + x).join('') : hex[1]
    return [parseInt(h.slice(0, 2), 16), parseInt(h.slice(2, 4), 16), parseInt(h.slice(4, 6), 16)]
  }
  const m = /rgba?\(\s*([\d.]+)[,\s]+([\d.]+)[,\s]+([\d.]+)/i.exec(c)
  if (m) return [Number(m[1]), Number(m[2]), Number(m[3])]
  return [87, 148, 242]
}

function withAlpha(color: string, a: number): string {
  const [r, g, b] = parseRgb(color)
  return `rgba(${r}, ${g}, ${b}, ${a})`
}

function gradientBg(color: string): string {
  const [r, g, b] = parseRgb(color)
  const f = (k: number) => Math.round(Math.max(0, Math.min(255, k)))
  return `linear-gradient(120deg, rgb(${f(r * 0.68)}, ${f(g * 0.9)}, ${f(b * 0.68)}), rgb(${r}, ${g}, ${b}))`
}

/** 柱状/条形仪表的最大值：显式 max 优先，否则按单位挑合理基准（percentunit 以 1 为满格，percent 以 100 为满格） */
function barGaugeMax(r: Row, all: Row[]): number {
  if (r.props.max !== null && r.props.max !== undefined) return r.props.max
  const tmax = r.props.thresholds.reduce((a, s) => (s.value !== null ? Math.max(a, s.value) : a), -Infinity)
  const allMax = all.reduce((a, x) => (x.value !== null && Number.isFinite(x.value) ? Math.max(a, x.value) : a), -Infinity)
  const u = r.props.unit || ''
  const t = tmax > 0 ? tmax : 0
  if (u === 'percentunit' || /\(0(?:\.0+)?\s*[-–]\s*1(?:\.0+)?\)/.test(u)) return Math.max(1, t, allMax)
  if (u === 'percent' || u.startsWith('percent(')) return Math.max(100, t, allMax)
  return Math.max(t, allMax, 1e-9)
}

/** 估算文本宽度（以 em 为单位）：用于让竖向仪表的值/名称在窄面板里自动缩小字号而不是被截断 */
function textEm(text: string): number {
  let w = 0
  for (const ch of text) {
    const c = ch.charCodeAt(0)
    if (ch === ' ') w += 0.32
    else if (ch >= '0' && ch <= '9') w += 0.6
    else if (ch === '.' || ch === ',') w += 0.3
    else if (ch === '%') w += 0.95
    else if (c > 0x2e80) w += 1.02
    else w += 0.62
  }
  return w
}

function fitFont(text: string, colW: number, base: number, min = 8.5): number {
  if (!colW || colW <= 0 || !text) return base
  const need = Math.max(0.5, textEm(text))
  // gridWidth 推算的列宽比真实内容区略宽（面板内边距/边框），乘 0.85 安全系数避免贴边截断
  const fs = ((Math.max(colW, 14) - 2) / need) * 0.85
  return Math.max(min, Math.min(base, Math.floor(fs * 2) / 2))
}

function BarGaugeBody({ rows, bodyH, vertical, compact, colW }: { rows: Row[]; bodyH: number; vertical?: boolean; compact?: boolean; colW?: number }) {
  if (vertical) {
    return (
      <div className={`dash-bargauge vertical${compact ? ' compact' : ''}`}>
        {rows.map((r, i) => {
          const mn = r.props.min === null || r.props.min === undefined ? 0 : r.props.min
          const mx = barGaugeMax(r, rows)
          const ratio = r.value === null || !Number.isFinite(r.value) ? 0 : Math.max(0, Math.min(1, (r.value - mn) / Math.max(1e-9, mx - mn)))
          const label = r.props.displayName || r.name
          const vFs = fitFont(r.text, colW || 0, compact ? 12 : 14)
          const nFs = fitFont(label, colW || 0, 11, 9.5)
          return (
            <div className="dash-bargauge-row" key={i} data-name={r.name}>
              <div className="dash-bargauge-val" style={{ color: r.color, fontSize: `${vFs}px` }} title={r.text}>
                {r.text}
              </div>
              <div className="dash-bargauge-track">
                <div
                  className="dash-bargauge-fill"
                  style={{ height: `${(ratio * 100).toFixed(1)}%`, background: withAlpha(r.color, 0.55), borderTop: `2px solid ${r.color}` }}
                />
              </div>
              <div className="dash-bargauge-name" style={{ fontSize: `${nFs}px` }} title={label}>
                {label}
              </div>
            </div>
          )
        })}
      </div>
    )
  }
  return (
    <div className="dash-bargauge">
      {rows.map((r, i) => {
        let mn = r.props.min
        let mx = r.props.max
        if (mn === null) mn = 0
        if (mx === null) {
          const tmax = r.props.thresholds.reduce((a, s) => (s.value !== null ? Math.max(a, s.value) : a), -Infinity)
          mx = Math.max(tmax > 0 ? tmax : 0, r.value ?? 0, 100)
        }
        const ratio = r.value === null || !Number.isFinite(r.value) ? 0 : Math.max(0, Math.min(1, (r.value - mn) / Math.max(1e-9, mx - mn)))
        const barH = Math.max(8, Math.min(22, (bodyH / Math.max(1, rows.length)) * 0.28))
        return (
          <div className="dash-bargauge-row" key={i} data-name={r.name}>
            <div className="dash-bargauge-name" title={r.name}>
              {r.props.displayName || r.name}
            </div>
            <div className="dash-bargauge-track" style={{ height: barH }}>
              <div className="dash-bargauge-fill" style={{ width: `${(ratio * 100).toFixed(1)}%`, background: r.color }} />
            </div>
            <div className="dash-bargauge-val" style={{ color: r.color }}>
              {r.text}
            </div>
          </div>
        )
      })}
    </div>
  )
}

interface CellView {
  text: string
  cls: string
  style?: React.CSSProperties
  title?: string
}

/** 命中值映射的单元格：文本取映射结果，颜色按映射的 color 上背景（Grafana 的 color-background 语义） */
function mappedCell(mapped: { text?: string; color?: string }, cls: string): CellView {
  const text = mapped.text ?? ''
  const style: React.CSSProperties = {}
  if (mapped.color) {
    style.background = gradientBg(normalizeColor(mapped.color, '#5794f2'))
    style.color = '#f7f8fa'
  }
  return { text, cls, style: Object.keys(style).length ? style : undefined, title: text.length > 12 ? text : undefined }
}

function tableCell(col: TableColumnModel, raw: string | number | null): CellView {
  const props = col.props
  const align = String(props.custom?.align || 'auto')
  let cls = 'dash-td'
  if (align === 'center' || align === 'right' || align === 'left') cls += ' ' + align
  else cls += col.isValue ? ' right' : ' left'
  // 值映射优先于空值/数值格式化：如 0/1 → Down/Up、null → N/A
  const mapped = mapValue(raw, props.mappings)
  if (raw === null || raw === undefined || raw === '') {
    if (mapped?.text) return mappedCell(mapped, cls)
    return { text: col.noValue ?? '', cls: cls + ' dash-td-empty' }
  }
  if (mapped?.text) return mappedCell(mapped, cls)
  if (col.isTime) {
    const d = new Date(Number(raw) * 1000)
    const p2 = (n: number) => String(n).padStart(2, '0')
    return { text: `${p2(d.getHours())}:${p2(d.getMinutes())}:${p2(d.getSeconds())}`, cls }
  }
  let text: string
  let num: number | null = null
  if (typeof raw === 'number') {
    num = raw
  } else if (/^-?\d+(\.\d+)?$/.test(String(raw))) {
    num = Number(raw)
  }
  if (num !== null && !Number.isNaN(num)) text = formatValue(num, props.unit, props.decimals)
  else text = String(raw)

  const style: React.CSSProperties = {}
  const dm = String(props.custom?.displayMode || '')
  if (num !== null && Number.isFinite(num)) {
    const color = props.colorMode === 'fixed' ? normalizeColor(props.fixedColor, '#5794f2') : thresholdColor(num, props.thresholds, '#5794f2')
    if (dm === 'color-background') {
      style.background = gradientBg(color)
      style.color = '#f7f8fa'
    } else if (dm === 'color-text') {
      style.color = color
    } else if (dm === 'gradient-gauge') {
      const mn = props.min === null || props.min === undefined ? 0 : props.min
      const mx = barGaugeMax(
        { name: col.name, value: num, text, color, props },
        [],
      )
      const ratio = Math.max(0, Math.min(1, (num - mn) / Math.max(1e-9, mx - mn)))
      const pct = (ratio * 100).toFixed(1)
      style.background = `linear-gradient(90deg, ${withAlpha(color, 0.55)} ${pct}%, rgba(0,0,0,0) ${pct}%)`
    }
  }
  const title = text.length > 12 ? text : undefined
  return { text, cls, style, title }
}

function TableBody({ panel, results }: { panel: GfPanel; results: TargetResult[] }) {
  const model = useMemo(
    () =>
      buildTableModel(
        panel,
        results.filter((r) => r.series && r.series.length).map((r) => ({ target: r.target, series: r.series as any })),
      ),
    [panel, results],
  )
  if (!model.columns.length) return <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="无数据" />
  const sortRule = Array.isArray((panel.options as any)?.sortBy) ? (panel.options as any).sortBy[0] : null
  return (
    <div className="dash-table-wrap">
      <table className="dash-table">
        <thead>
          <tr>
            {model.columns.map((c) => {
              const w = Number(c.props.custom?.width)
              const hasW = Number.isFinite(w) && w > 0
              const label = c.props.displayName || c.name
              const sorted = sortRule && (sortRule.displayName === c.name || sortRule.displayName === label)
              return (
                <th key={c.key} style={hasW ? { width: w, minWidth: w, maxWidth: w } : undefined} title={label}>
                  {label}
                  {sorted && <span className="dash-th-sort">{sortRule.desc ? ' ↓' : ' ↑'}</span>}
                </th>
              )
            })}
          </tr>
        </thead>
        <tbody>
          {model.rows.map((row, ri) => (
            <tr key={ri}>
              {model.columns.map((c, ci) => {
                const cell = tableCell(c, row[ci])
                return (
                  <td key={c.key} className={cell.cls} style={cell.style} title={cell.title}>
                    {cell.text}
                  </td>
                )
              })}
            </tr>
          ))}
        </tbody>
      </table>
      {model.totalRows > model.rows.length && (
        <div className="dash-table-more">
          共 {model.totalRows} 行，仅显示前 {model.rows.length} 行
        </div>
      )}
    </div>
  )
}

/* ------------------------------ 简易 Markdown ------------------------------ */

function escapeHtml(s: string): string {
  return s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;')
}

function inlineMd(s: string): string {
  let out = escapeHtml(s)
  out = out.replace(/`([^`]+)`/g, '<code>$1</code>')
  out = out.replace(/\*\*([^*]+)\*\*/g, '<strong>$1</strong>')
  out = out.replace(/\[([^\]]+)\]\((https?:\/\/[^)\s]+)\)/g, '<a href="$2" target="_blank" rel="noopener noreferrer">$1</a>')
  return out
}

/** 极简安全 Markdown → HTML：标题、列表、粗体、行内代码、链接、代码块、水平线、段落 */
export function markdownToHtml(md: string): string {
  const lines = String(md || '').replace(/\r\n?/g, '\n').split('\n')
  const html: string[] = []
  let inCode = false
  let code: string[] = []
  let listType: 'ul' | 'ol' | '' = ''
  const closeList = () => {
    if (listType) {
      html.push(`</${listType}>`)
      listType = ''
    }
  }
  for (const line of lines) {
    if (/^\s*```/.test(line)) {
      if (inCode) {
        html.push(`<pre><code>${escapeHtml(code.join('\n'))}</code></pre>`)
        code = []
        inCode = false
      } else {
        closeList()
        inCode = true
      }
      continue
    }
    if (inCode) {
      code.push(line)
      continue
    }
    if (!line.trim()) {
      closeList()
      continue
    }
    const h = line.match(/^(#{1,4})\s+(.*)$/)
    if (h) {
      closeList()
      const lv = h[1].length
      html.push(`<h${lv}>${inlineMd(h[2])}</h${lv}>`)
      continue
    }
    if (/^\s*([-*_])\1{2,}\s*$/.test(line)) {
      closeList()
      html.push('<hr/>')
      continue
    }
    const ul = line.match(/^\s*[-*]\s+(.*)$/)
    if (ul) {
      if (listType !== 'ul') {
        closeList()
        html.push('<ul>')
        listType = 'ul'
      }
      html.push(`<li>${inlineMd(ul[1])}</li>`)
      continue
    }
    const ol = line.match(/^\s*\d+\.\s+(.*)$/)
    if (ol) {
      if (listType !== 'ol') {
        closeList()
        html.push('<ol>')
        listType = 'ol'
      }
      html.push(`<li>${inlineMd(ol[1])}</li>`)
      continue
    }
    closeList()
    html.push(`<p>${inlineMd(line)}</p>`)
  }
  if (inCode) html.push(`<pre><code>${escapeHtml(code.join('\n'))}</code></pre>`)
  closeList()
  return html.join('')
}

/* ------------------------------ 面板主体 ------------------------------ */

interface Props {
  item: LayoutItem
  ctx: PanelCtx
  onZoom?: (item: LayoutItem) => void
  zoomed?: boolean
}

export default function PanelRenderer({ item, ctx, onZoom, zoomed }: Props) {
  const panel = item.panel
  const kind = panelKind(panel)
  const data = usePanelData(panel, item, ctx, zoomed)
  const bodyH = Math.max(48, item.pos.h * 30 + (item.pos.h - 1) * 8 - (zoomed ? 40 : 34))
  const title = useMemo(() => substituteVars(panel.title || '', ctx.states, undefined, { allAsText: true }), [panel.title, ctx.states])

  const flat = useMemo(() => data.results.flatMap((r) => r.series.map((s) => ({ series: s, target: r.target }))), [data.results])
  const errors = data.results.filter((r) => r.error).map((r) => r.error as string)

  const buildRows = (): Row[] => {
    const calc = panel.options?.reduceOptions?.calcs?.[0] || 'lastNotNull'
    return uniqueSeriesNames(flat).map(({ name, series }) => {
      const refId = data.results.find((r) => r.series.includes(series))?.target.refId || 'A'
      const props = resolveFieldProps(panel, name, refId)
      const value = reducePoints(series.points, calc)
      const mapped = mapValue(value === null || Number.isNaN(value) ? null : value, props.mappings)
      return {
        name,
        value,
        props,
        text: mapped?.text ?? (value === null || Number.isNaN(value) ? props.noValue : formatValue(value, props.unit, props.decimals)),
        color: mapped?.color ? normalizeColor(mapped.color, colorFor(props, value)) : colorFor(props, value),
        points: series.points,
      }
    })
  }

  let body: React.ReactNode = null
  if (kind === 'text') {
    const md = substituteVars(String(panel.options?.content ?? (panel as any).content ?? ''), ctx.states, undefined, { allAsText: true })
    body = <div className="dash-text" dangerouslySetInnerHTML={{ __html: markdownToHtml(md) }} />
  } else if (kind === 'timeseries') {
    if (!data.results.length && !data.loading) {
      body = <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="无查询语句" />
    } else {
      const named = uniqueSeriesNames(flat)
      const series: PromSeries[] = named.map(({ name, series: s }) => ({ metric: { __name__: name }, points: s.points }))
      const props = panelBaseField(panel)
      const vf = props.unit ? (n: number) => formatValue(n, props.unit, props.decimals) : undefined
      // 双轴：Grafana 把不同单位的第二组放到右轴（如「总磁盘量」左、「平均使用率」右）
      const names = named.map((n) => n.name)
      const refIdOf = (name: string) => {
        const hit = named.find((n) => n.name === name)
        return hit ? data.results.find((r) => r.series.includes(hit.series))?.target.refId || 'A' : 'A'
      }
      const axis = computeSeriesAxis(panel, names, refIdOf)
      const rightUnit = computeRightAxisUnit(panel, names, axis)
      const rvf = rightUnit ? (n: number) => formatValue(n, rightUnit, props.decimals) : undefined
      body = (
        <div className="dash-ts">
          <TimeSeriesChart
            series={series}
            start={ctx.startSec}
            end={ctx.endSec}
            height={Math.max(90, bodyH - 32)}
            valueFormat={vf}
            rightValueFormat={rvf}
            seriesAxis={axis}
            rightAxisLabel={rightUnit === 'percent' ? '平均使用率' : undefined}
            hideLegend={panel.type === 'graph' && (panel as any).legend?.show === false}
          />
        </div>
      )
    }
    if (data.loading && !flat.length) body = <div className="dash-center"><Spin /></div>
  } else if (kind === 'stat') {
    const rows = buildRows()
    body = rows.length ? <StatBody panel={panel} rows={rows} bodyH={bodyH} /> : data.loading ? <div className="dash-center"><Spin /></div> : <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="无数据" />
  } else if (kind === 'gauge' || kind === 'bargauge') {
    const rows = buildRows()
    if (!rows.length) body = data.loading ? <div className="dash-center"><Spin /></div> : <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="无数据" />
    else if (kind === 'bargauge') {
      const panelW = Math.max(120, (item.pos.w / 24) * Math.max(320, ctx.gridWidth))
      const colW = (panelW - 8 - Math.max(0, rows.length - 1) * 6) / Math.max(1, rows.length)
      body = <BarGaugeBody rows={rows} bodyH={bodyH} vertical={panel.options?.orientation === 'vertical'} compact={item.pos.w <= 3} colW={colW} />
    }
    else
      body = (
        <div className="dash-gauge-list">
          {rows.map((r, i) => (
            <div className="dash-gauge-row" key={i}>
              <GaugeSvg row={r} compact={rows.length > 1 && bodyH / rows.length < 110} />
            </div>
          ))}
        </div>
      )
  } else if (kind === 'piechart') {
    const rows = buildRows()
    if (!rows.length) body = data.loading ? <div className="dash-center"><Spin /></div> : <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="无数据" />
    else {
      const pieRows: PieRow[] = rows.map((r, i) => ({ ...r, color: pieColor(r.props, r.value, i) }))
      const panelW = Math.max(120, (item.pos.w / 24) * Math.max(320, ctx.gridWidth))
      body = <PieChartBody key={panel.id || `${item.pos.x}-${item.pos.y}`} panel={panel} rows={pieRows}
        width={Math.max(80, panelW - 16)} height={Math.max(60, bodyH - 8)} />
    }
  } else if (kind === 'table') {
    body = data.loading && !flat.length ? <div className="dash-center"><Spin /></div> : <TableBody panel={panel} results={data.results} />
  } else {
    body = (
      <div className="dash-unsupported">
        <div>暂不支持的面板类型：<code>{panel.type || 'unknown'}</code></div>
        <div className="dash-unsupported-sub">已兼容 timeseries / stat / gauge / bargauge / piechart / table / text / row</div>
      </div>
    )
  }

  const style: React.CSSProperties = zoomed
    ? { position: 'relative', width: '100%', height: 'calc(100vh - 170px)', minHeight: 360 }
    : {
        gridColumn: `${item.pos.x + 1} / span ${item.pos.w}`,
        gridRow: `${item.pos.y + 1} / span ${item.pos.h}`,
      }

  return (
    <div className={`dash-panel${zoomed ? ' is-zoomed' : ''}`} data-panel-type={kind} data-panel-title={title} style={style}>
      <div className="dash-panel-head">
        <div className="dash-panel-title" title={title}>
          {title}
        </div>
        <div className="dash-panel-tools">
          {panel.description && (
            <Tooltip title={<span style={{ whiteSpace: 'pre-wrap' }}>{panel.description}</span>}>
              <InfoCircleOutlined className="dash-panel-info" />
            </Tooltip>
          )}
          {data.loading && data.results.length > 0 && <Spin size="small" />}
          {onZoom && !zoomed && (
            <Tooltip title="放大查看">
              <ExpandOutlined className="dash-panel-zoom" onClick={() => onZoom(item)} />
            </Tooltip>
          )}
        </div>
      </div>
      <div className="dash-panel-body">{body}</div>
      {errors.length > 0 && (
        <div className="dash-panel-err" title={errors.join('\n')}>
          {errors[0]}
        </div>
      )}
    </div>
  )
}
