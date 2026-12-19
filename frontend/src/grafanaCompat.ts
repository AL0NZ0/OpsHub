// Grafana dashboard JSON 兼容层（纯函数，无 React 依赖）：
// 导入解析、面板布局规范化、数据源映射、模板变量（选项拉取/级联/替换）、单位格式化、阈值颜色、reduce。
// 目标是让从 Grafana（或夜莺）导出的看板 JSON 在 OpsHub 里直接渲染。

import type { PromSeries } from './api'
import { formatMetric } from './prom'

export interface GfGridPos {
  x: number
  y: number
  w: number
  h: number
}

export interface GfTarget {
  refId?: string
  expr?: string
  legendFormat?: string
  instant?: boolean
  range?: boolean
  hide?: boolean
  interval?: string
  datasource?: any
  [k: string]: any
}

export interface GfPanel {
  id?: string | number
  type?: string
  title?: string
  description?: string
  gridPos?: Partial<GfGridPos>
  targets?: GfTarget[]
  options?: any
  fieldConfig?: any
  datasource?: any
  panels?: GfPanel[]
  collapsed?: boolean
  // 旧版 graph / singlestat 字段
  thresholds?: string | any
  colors?: string[]
  lines?: boolean
  fill?: number
  linewidth?: number
  yaxes?: any[]
  format?: string
  valueName?: string
  [k: string]: any
}

export interface GfVar {
  name: string
  type?: string
  label?: string
  description?: string
  query?: any
  options?: any[]
  multi?: boolean
  includeAll?: boolean
  allValue?: string | null
  current?: any
  hide?: number
  regex?: string
  datasource?: any
  refresh?: number
  values?: any
  [k: string]: any
}

export interface GfInput {
  name?: string
  label?: string
  type?: string
  pluginId?: string
  pluginName?: string
}

export interface GfDashboard {
  uid?: string
  title?: string
  description?: string
  tags?: string[]
  panels?: GfPanel[]
  rows?: any[]
  templating?: { list?: GfVar[] }
  time?: { from?: string; to?: string }
  __opshubInputs?: GfInput[]
  [k: string]: any
}

/* ------------------------------ 导入解包 ------------------------------ */

/** 解析导入文本：支持裸 dashboard JSON、Grafana 导出文件 {meta,dashboard,__inputs}、带 __inputs 的本体。 */
export function parseDashboardImport(text: string): { dashboard: GfDashboard; folderTitle: string } {
  const s = (text || '').trim()
  if (!s) throw new Error('看板内容为空')
  let obj: any
  try {
    obj = JSON.parse(s)
  } catch (e: any) {
    throw new Error('JSON 解析失败：' + (e?.message || '格式不正确'))
  }
  if (!obj || typeof obj !== 'object' || Array.isArray(obj)) throw new Error('不是有效的 JSON 对象')
  let dash: any = obj
  let folderTitle = ''
  if (obj.dashboard && typeof obj.dashboard === 'object' && !Array.isArray(obj.panels)) {
    dash = { ...obj.dashboard }
    folderTitle = String(obj.meta?.folderTitle || obj.folderTitle || '')
    if (Array.isArray(obj.__inputs) && !dash.__opshubInputs) dash.__opshubInputs = obj.__inputs
  }
  if (!Array.isArray(dash.panels) && !Array.isArray(dash.rows)) {
    if (typeof dash.title !== 'string' && !dash.title) throw new Error('不是有效的 Grafana 看板 JSON（缺少 panels 字段）')
  }
  return { dashboard: dash as GfDashboard, folderTitle }
}

/* ------------------------------ 面板收集与布局 ------------------------------ */

export interface LayoutItem {
  key: string
  panel: GfPanel
  rowId?: string
  pos: GfGridPos
}

export interface RowMeta {
  id: string
  title: string
  collapsed: boolean
}

export interface LayoutResult {
  items: LayoutItem[]
  rows: RowMeta[]
}

function clampNum(v: any, min: number, max: number, dflt: number): number {
  const n = Number(v)
  if (!Number.isFinite(n)) return dflt
  return Math.min(max, Math.max(min, Math.round(n)))
}

function defaultPos(p: GfPanel): GfGridPos {
  const t = (p.type || 'timeseries').toLowerCase()
  const w = t === 'row' ? 24 : 12
  const h = t === 'row' ? 1 : t === 'stat' || t === 'singlestat' || t === 'gauge' || t === 'bargauge' || t === 'text' ? 6 : 8
  return { x: 0, y: 0, w, h }
}

function clampPos(p: GfPanel): GfGridPos {
  const d = defaultPos(p)
  const g = p.gridPos || {}
  let w = clampNum(g.w, 1, 24, d.w)
  const x = clampNum(g.x, 0, 23, 0)
  if (x + w > 24) w = Math.max(1, 24 - x)
  const h = clampNum(g.h, 1, 80, d.h)
  const y = clampNum(g.y, 0, 400, 0)
  if (p.type === 'row') return { x: 0, y, w: 24, h: 1 }
  return { x, y, w, h }
}

function overlaps(a: GfGridPos, b: GfGridPos): boolean {
  return a.x < b.x + b.w && b.x < a.x + a.w && a.y < b.y + b.h && b.y < a.y + a.h
}

/** 收集顶层与 row 内嵌面板（含 Grafana 5 之前的 rows[]），规范化 gridPos 并消解重叠。 */
export function buildLayout(dash: GfDashboard): LayoutResult {
  const raw: { panel: GfPanel; rowId?: string }[] = []
  const rows: RowMeta[] = []
  const seen = new Set<string>()

  const top = Array.isArray(dash.panels) ? dash.panels : []
  top.forEach((p, i) => {
    if (!p || typeof p !== 'object') return
    if ((p.type || '').toLowerCase() === 'row') {
      const rid = String(p.id ?? 'row' + i)
      rows.push({ id: rid, title: p.title || '', collapsed: !!p.collapsed })
      raw.push({ panel: p, rowId: rid })
      for (const c of Array.isArray(p.panels) ? p.panels : []) {
        if (c && typeof c === 'object') raw.push({ panel: c, rowId: rid })
      }
    } else {
      raw.push({ panel: p })
      if (Array.isArray(p.panels)) {
        for (const c of p.panels) if (c && typeof c === 'object') raw.push({ panel: c })
      }
    }
  })
  // 更旧版本：顶层 rows: [{ title, panels: [...] }]
  if (!top.length && Array.isArray(dash.rows)) {
    ;(dash.rows as any[]).forEach((r, i) => {
      if (!r || typeof r !== 'object') return
      const rid = 'lrow' + i
      rows.push({ id: rid, title: r.title || '', collapsed: false })
      raw.push({ panel: { id: rid, type: 'row', title: r.title || '', gridPos: { x: 0, y: Number(r.y) || i * 8, w: 24, h: 1 } }, rowId: rid })
      for (const c of r.panels || []) if (c && typeof c === 'object') raw.push({ panel: c, rowId: rid })
    })
  }

  const placed: LayoutItem[] = []
  for (const { panel, rowId } of raw) {
    const base = clampPos(panel)
    const pos = { ...base }
    let guard = 0
    while (guard++ < 100) {
      const hit = placed.find((it) => overlaps(it.pos, pos))
      if (!hit) break
      pos.y = hit.pos.y + hit.pos.h
      pos.x = base.x
    }
    let key = String(panel.id ?? '') + ':' + (panel.type || '') + ':' + placed.length
    while (seen.has(key)) key += '_'
    seen.add(key)
    placed.push({ key, panel, rowId, pos })
  }
  return { items: placed, rows }
}

/** 折叠 row 后对剩余面板做垂直紧凑（向上落位），避免被折叠内容留下空白 */
export function compactLayout(items: LayoutItem[], hiddenRows: Set<string>): LayoutItem[] {
  const vis = items.filter((it) => !(it.rowId && hiddenRows.has(it.rowId) && panelKind(it.panel) !== 'row'))
  if (!hiddenRows.size) return vis
  const sorted = [...vis].sort((a, b) => a.pos.y - b.pos.y || a.pos.x - b.pos.x)
  const placed: LayoutItem[] = []
  for (const it of sorted) {
    let y = it.pos.y
    while (y > 0) {
      const cand: GfGridPos = { ...it.pos, y: y - 1 }
      if (placed.some((p) => overlaps(p.pos, cand))) break
      y--
    }
    placed.push({ ...it, pos: { ...it.pos, y } })
  }
  return placed
}

/** 面板数量（不含 row 分隔条），用于列表页展示 */
export function countPanels(dash: GfDashboard): number {
  const { items } = buildLayout(dash)
  return items.filter((it) => (it.panel.type || '').toLowerCase() !== 'row').length
}

/* ------------------------------ 数据源映射 ------------------------------ */

export interface DsLite {
  id: string
  name: string
  type?: string
  isDefault?: boolean
}

const DS_PLACEHOLDER = /^(--.*--|\$__.*|grafana|default|mixed|dashboard)$/i

function inputLabel(dash: GfDashboard, ref: string): string {
  const m = ref.match(/^\$\{?([A-Za-z0-9_]+)\}?$/)
  if (!m) return ''
  const inputs: GfInput[] = [...((dash.__opshubInputs as GfInput[]) || []), ...(((dash as any).__inputs as GfInput[]) || [])]
  const hit = inputs.find((i) => i && i.name === m[1])
  return hit ? String(hit.label || hit.name || '') : ''
}

function matchDsByName(dsList: DsLite[], name: string): string {
  const n = (name || '').trim().toLowerCase()
  if (!n) return ''
  const eq = dsList.find((d) => (d.name || '').trim().toLowerCase() === n)
  if (eq) return eq.id
  const inc = dsList.find((d) => n.includes((d.name || '').trim().toLowerCase()) || (d.name || '').trim().toLowerCase().includes(n))
  return inc ? inc.id : ''
}

/** 从任意 Grafana datasource 字段解析出 OpsHub 数据源 id；解析不出返回 '' */
export function resolveDatasourceRef(dash: GfDashboard, ds: any, dsList: DsLite[], vars?: Record<string, VarState>): string {
  if (!ds) return ''
  const refs: string[] = []
  if (typeof ds === 'string') refs.push(ds)
  else if (typeof ds === 'object') {
    if (typeof ds.uid === 'string') refs.push(ds.uid)
    if (typeof ds.name === 'string') refs.push(ds.name)
  }
  for (const raw of refs) {
    const r = String(raw || '').trim()
    if (!r || DS_PLACEHOLDER.test(r)) continue
    const byName = matchDsByName(dsList, r)
    if (byName) return byName
    if (r.startsWith('$')) {
      // 1) datasource 类型模板变量：$ds / ${ds} → 用其当前值（数据源 id 或名称）匹配
      const vm = r.match(/^\$\{?([A-Za-z_][A-Za-z0-9_]*)\}?$/)
      if (vm && vars && vars[vm[1]]) {
        for (const v of vars[vm[1]].values) {
          const byVal = dsList.find((d) => d.id === v)?.id || matchDsByName(dsList, v)
          if (byVal) return byVal
        }
      }
      // 2) Grafana 导出占位 ${DS_XXX} → 用 __inputs 里的 label 匹配
      const label = inputLabel(dash, r)
      const byInput = label ? matchDsByName(dsList, label) : ''
      if (byInput) return byInput
    }
  }
  return ''
}

/** 面板/目标的实际数据源：target → panel → 看板级默认 → 全局默认 → 第一个数据源 */
export function resolvePanelDatasource(
  dash: GfDashboard,
  panel: GfPanel,
  target: GfTarget | undefined,
  dsList: DsLite[],
  dashboardDsId?: string,
  vars?: Record<string, VarState>,
): string {
  const fromRef =
    resolveDatasourceRef(dash, target?.datasource, dsList, vars) ||
    resolveDatasourceRef(dash, panel?.datasource, dsList, vars) ||
    resolveDatasourceRef(dash, (dash as any).datasource, dsList, vars)
  if (fromRef) return fromRef
  if (dashboardDsId && dsList.some((d) => d.id === dashboardDsId)) return dashboardDsId
  const def = dsList.find((d) => d.isDefault) || dsList[0]
  return def ? def.id : ''
}

/** 模板变量的数据源 */
export function resolveVarDatasource(dash: GfDashboard, v: GfVar, dsList: DsLite[], dashboardDsId?: string, vars?: Record<string, VarState>): string {
  const r = resolveDatasourceRef(dash, v?.datasource, dsList, vars)
  if (r) return r
  if (dashboardDsId && dsList.some((d) => d.id === dashboardDsId)) return dashboardDsId
  const def = dsList.find((d) => d.isDefault) || dsList[0]
  return def ? def.id : ''
}

/* ------------------------------ 变量 ------------------------------ */

export const ALL_VALUE = '__all__'

export interface VarOption {
  text: string
  value: string
}

export interface VarState {
  values: string[]
  all: boolean
  allValue?: string
  multi?: boolean
  options: VarOption[]
}

export function varLabel(v: GfVar): string {
  return String(v.label || v.name || '')
}

/** hide: 0 显示；1 隐藏标签（仅显示下拉）；2 隐藏变量本身（仍参与替换） */
export function isVarVisible(v: GfVar): boolean {
  return v.hide !== 2
}

export function varQueryText(v: GfVar): string {
  const q: any = v.query
  if (typeof q === 'string') return q
  if (q && typeof q === 'object') {
    if (typeof q.query === 'string') return q.query
    if (typeof q.expr === 'string') return q.expr
  }
  return ''
}

export type ParsedVarQuery =
  | { kind: 'label_values'; label: string; metric?: string }
  | { kind: 'metrics'; regex?: string }
  // query_result(<promql>)：执行原始 PromQL，把结果拼成文本（对齐 Grafana 的 queryResultQuery）
  | { kind: 'query_result'; expr: string }
  | { kind: 'promql'; expr: string }
  | { kind: 'empty' }

/** 解析 Prometheus 模板变量 query：label_values(...) / metrics(regex) / query_result(promql) / 其它按 PromQL 处理 */
export function parseVarQuery(raw: string): ParsedVarQuery {
  const q = (raw || '').trim()
  if (!q) return { kind: 'empty' }
  const lv = q.match(/^label_values\(\s*(?:(.+?)\s*,\s*)?([A-Za-z_][A-Za-z0-9_]*)\s*\)$/s)
  if (lv) {
    const metric = (lv[1] || '').trim()
    return { kind: 'label_values', label: lv[2], ...(metric ? { metric } : {}) }
  }
  const mm = q.match(/^metrics\(\s*(.*?)\s*\)$/s)
  if (mm) {
    const rg = (mm[1] || '').replace(/^\/|\/$/g, '')
    return { kind: 'metrics', ...(rg ? { regex: rg } : {}) }
  }
  const qr = q.match(/^query_result\(\s*([\s\S]*?)\s*\)$/s)
  if (qr) return { kind: 'query_result', expr: (qr[1] || '').trim() }
  return { kind: 'promql', expr: q }
}

/** 单条 PromQL 结果的展示文本，对齐 Grafana：scalar/string 取值本身，vector 拼成 `name{k="v"} value ts` */
export function queryResultText(resultType: string, series: PromSeries[]): string[] {
  if (resultType === 'scalar' || resultType === 'string') {
    const v = series[0]?.points?.[0]?.v
    return v === undefined || v === null ? [] : [String(v)]
  }
  return series.map((s) => {
    const m = (s.metric || {}) as Record<string, string>
    const name = m.__name__ || ''
    const labels = Object.keys(m)
      .filter((k) => k !== '__name__')
      .sort()
      .map((k) => `${k}="${m[k]}"`)
      .join(',')
    const pt = s.points?.[s.points.length - 1]
    const val = pt ? pt.v : ''
    const ts = pt ? String(Math.round(pt.t * 1000)) : ''
    return `${name}{${labels}} ${val} ${ts}`
  })
}

export function parseVarRegex(regex?: string): RegExp | null {
  const r = (regex || '').trim()
  if (!r) return null
  const m = r.match(/^\/(.+)\/([a-z]*)$/i)
  try {
    return m ? new RegExp(m[1], m[2].includes('i') ? 'i' : '') : new RegExp(r)
  } catch {
    return null
  }
}

/**
 * 应用变量自带的 regex 过滤（Grafana 的 variable regex 字段）。
 * 对齐 Grafana：正则不匹配的值被丢弃；正则带捕获组时取第 1 个捕获组作为值
 * （例如用 `/{} (.*) .*` + `/` 从 `{} 154 1700000` 里提出 `154`）。
 */
export function applyVarRegex(values: string[], regex?: string): string[] {
  const re = parseVarRegex(regex)
  if (!re) return values
  const out: string[] = []
  for (const v of values) {
    re.lastIndex = 0
    const m = re.exec(v)
    if (!m) continue
    out.push(m.length > 1 && m[1] !== undefined ? m[1] : v)
  }
  return out
}

function parseCustomToken(tok: string): VarOption {
  const s = String(tok ?? '').trim()
  const i = s.indexOf(' : ')
  if (i > 0) return { text: s.slice(0, i).trim(), value: s.slice(i + 3).trim() }
  return { text: s, value: s }
}

/** custom 变量选项：支持 options 数组、query "a,b,c" 或 "label : value" 写法、以及旧版 values 字段 */
export function customVarOptions(v: GfVar): VarOption[] {
  const fromPairs = (arr: any[]): VarOption[] =>
    arr
      .map((o) => {
        if (typeof o === 'string') return parseCustomToken(o)
        if (o && typeof o === 'object') return { text: String(o.text ?? o.value ?? ''), value: String(o.value ?? o.text ?? '') }
        return null
      })
      .filter((x): x is VarOption => !!x && x.value !== '')

  if (Array.isArray(v.options) && v.options.length) {
    const opts = fromPairs(v.options)
    if (opts.length) return opts
  }
  if (typeof v.values === 'string' && v.values.trim()) return v.values.split(',').map(parseCustomToken)
  if (Array.isArray(v.values) && v.values.length) return fromPairs(v.values)
  const q = varQueryText(v)
  if (q) return q.split(',').map(parseCustomToken).filter((o) => o.value !== '')
  return []
}

/** 变量默认选中的值（内部值语义：含 ALL_VALUE）；返回空数组表示由调用方决定 */
export function varDefaultSelection(v: GfVar): string[] {
  const raw: string[] = []
  const cur = v.current
  if (cur && typeof cur === 'object') {
    const val = cur.value
    if (Array.isArray(val)) val.forEach((x) => raw.push(String(x)))
    else if (val !== undefined && val !== null && val !== '') raw.push(String(val))
  } else if (typeof cur === 'string' && cur) {
    raw.push(cur)
  }
  if (!raw.length && Array.isArray(v.options)) {
    for (const o of v.options as any[]) {
      if (o && typeof o === 'object' && o.selected) {
        if (o.text === 'All' || o.value === '$__all' || o.value === ALL_VALUE) raw.push(ALL_VALUE)
        else raw.push(String(o.value ?? o.text ?? ''))
      }
    }
  }
  return raw.map((r) => (r === '$__all' || r === 'All' || r === ALL_VALUE ? ALL_VALUE : r)).filter((r) => r !== '')
}

/** 清洗选择：过滤不在选项里的值，必要时回退到默认/All/首项 */
export function sanitizeVarSelection(v: GfVar, options: VarOption[], sel: string[] | undefined, allowAll: boolean): string[] {
  const valid = new Set(options.map((o) => o.value))
  const hasAll = allowAll && !!v.includeAll
  if (!options.length) {
    // 选项为空（变量查询失败、或隐藏变量没有候选）时保留看板里存下来的选中值，
    // 否则表达式里的 $var 会被替换成空串，导致 `mountpoint=""` 之类的无数据。
    const fallback = (sel && sel.length ? sel : varDefaultSelection(v)).filter((s) => s !== ALL_VALUE && s !== '')
    return v.multi ? fallback : fallback.slice(0, 1)
  }
  let out = (sel || []).filter((s) => valid.has(s) || (hasAll && s === ALL_VALUE))
  if (!out.length) {
    const def = varDefaultSelection(v).filter((s) => valid.has(s) || (hasAll && s === ALL_VALUE))
    if (def.length) out = def
  }
  if (!out.length) out = hasAll && options.length ? [ALL_VALUE] : options.length ? [options[0].value] : []
  if (!v.multi && out.length > 1) out = [out[0]]
  return out
}

/** 把「选中值」展开为实际替换用的值（All → 全部；并标记 all） */
export function resolveVarState(v: GfVar, options: VarOption[], selected: string[]): VarState {
  const allowAll = !!v.includeAll
  const isAll = allowAll && selected.includes(ALL_VALUE)
  return {
    values: isAll ? options.map((o) => o.value) : selected.filter((s) => s !== ALL_VALUE),
    all: isAll,
    allValue: v.allValue || undefined,
    multi: !!v.multi,
    options,
  }
}

function escapeRegex(s: string): string {
  return String(s).replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
}

/**
 * PromQL 双引号字符串里的正则转义：`\.` 在 PromQL 中会被当非法转义（422 invalid syntax），
 * 必须写成 `\\.`（字符串解析成正则 `\.`）。Grafana 在 =~ / !~ 引号内同样是双反斜杠。
 */
function escapeRegexInPromql(s: string): string {
  return escapeRegex(s).replace(/\\/g, '\\\\')
}

function formatVarSingle(v: string, f: string): string {
  if (f === 'json') return JSON.stringify(v)
  if (f === 'singlequote') return `'${v.replace(/'/g, "\\'")}'`
  if (f === 'doublequote') return `"${v.replace(/"/g, '\\"')}"`
  if (f === 'csv' || f === 'raw') return v
  return v
}

/**
 * 变量值替换格式。
 * 对齐 Grafana Prometheus 数据源行为：
 * - 在 `=~` / `!~` 正则字符串内，值会做正则转义；All 且未配置 allValue 时展开为 `(v1|v2|...)`
 *   （显式候选列表，而不是 `.*`，避免把其它集群/节点的数据算进来）；
 * - 标题 / 文本等展示场景（allAsText）下 All 显示为 `All`。
 */
function formatVarValues(st: VarState, fmt: string | undefined, regexCtx: boolean, allAsText: boolean): string {
  const f = (fmt || '').trim().toLowerCase()
  if (st.all) {
    const custom = st.allValue && st.allValue !== '$__all' ? st.allValue : ''
    if (allAsText && !f) return 'All'
    if (f === 'regex' || regexCtx) {
      if (custom) return custom
      const esc = regexCtx ? escapeRegexInPromql : escapeRegex
      if (st.options.length) return '(' + st.options.map((o) => esc(o.value)).join('|') + ')'
      return '.*'
    }
    if (f === 'json') return JSON.stringify(st.options.map((o) => o.value))
    return custom || '.*'
  }
  const vals = st.values.length ? st.values : ['']
  if (f === 'regex' || regexCtx) {
    const esc = regexCtx ? escapeRegexInPromql : escapeRegex
    const escd = vals.map((v) => esc(String(v)))
    if (escd.length === 1) return escd[0]
    return '(' + escd.join('|') + ')'
  }
  if (vals.length === 1) return formatVarSingle(String(vals[0]), f)
  if (f === 'pipe') return vals.join('|')
  if (f === 'csv') return vals.join(',')
  if (f === 'json') return JSON.stringify(vals)
  if (f === 'singlequote') return vals.map((v) => `'${String(v).replace(/'/g, "\\'")}'`).join(',')
  if (f === 'doublequote') return vals.map((v) => `"${String(v).replace(/"/g, '\\"')}"`).join(',')
  if (f === 'raw') return vals.join(',')
  // 默认与 Grafana 一致：多值用 | 连接（用于 =~ 正则）
  return vals.join('|')
}

/** 判断 text 中 index 处的字符是否位于 PromQL 正则匹配字符串内（=~ / !~ 后的引号串） */
function inRegexQuoteAt(text: string, index: number): boolean {
  let quote: string | null = null
  let quoteStart = -1
  for (let i = 0; i < index; i++) {
    const ch = text[i]
    if (quote) {
      if (ch === '\\') { i++; continue }
      if (ch === quote) quote = null
    } else if (ch === '"' || ch === '`' || ch === "'") {
      quote = ch
      quoteStart = i
    }
  }
  if (!quote) return false
  const before = text.slice(0, quoteStart).trimEnd()
  return before.endsWith('=~') || before.endsWith('!~')
}

export interface SubstituteOpts {
  /** 展示场景（面板标题/行标题/文本内容）：All 显示为 All，而不是正则值 */
  allAsText?: boolean
}

/** 替换 $var / ${var} / ${var:format} / [[var]] / [[var:format]] 以及内置变量 */
export function substituteVars(
  text: string,
  states: Record<string, VarState>,
  builtins?: Record<string, string>,
  opts?: SubstituteOpts,
): string {
  if (!text) return text
  const fromState = (name: string, fmt: string | undefined, offset: number): string | null => {
    const st = states[name]
    if (st) return formatVarValues(st, fmt, inRegexQuoteAt(text, offset), !!opts?.allAsText)
    if (builtins && name in builtins) return builtins[name]
    return null
  }
  return text.replace(
    /\$\{([A-Za-z_][A-Za-z0-9_]*)(?::([^}]+))?\}|\[\[([A-Za-z_][A-Za-z0-9_]*)(?::([^\]]+))?\]\]|\$([A-Za-z_][A-Za-z0-9_]*)/g,
    (whole, n1, f1, n2, f2, n3, offset) => {
      const name = n1 || n2 || n3
      const fmt = f1 || f2
      const rep = fromState(name, fmt, offset)
      return rep === null ? whole : rep
    },
  )
}

export function formatDuration(sec: number): string {
  const s = Math.max(1, Math.round(sec))
  if (s % 86400 === 0) return `${s / 86400}d`
  if (s % 3600 === 0) return `${s / 3600}h`
  if (s % 60 === 0) return `${s / 60}m`
  return `${s}s`
}

/** 根据时间范围与面板宽度估算查询步长（秒），对齐到常见步长档位 */
export function calcStep(startSec: number, endSec: number, widthPx: number): number {
  const range = Math.max(1, endSec - startSec)
  const points = Math.min(1000, Math.max(120, Math.floor(widthPx)))
  const raw = range / points
  const ladder = [1, 2, 5, 10, 15, 30, 60, 120, 300, 600, 900, 1800, 3600, 7200, 21600, 43200, 86400]
  for (const s of ladder) if (s >= raw) return s
  return Math.ceil(raw / 86400) * 86400
}

/** 内置时间变量：$__interval / $__rate_interval / $__range / $__from / $__to 等 */
export function buildBuiltins(startSec: number, endSec: number, widthPx: number, scrapeSec = 15): Record<string, string> {
  const rangeSec = Math.max(1, endSec - startSec)
  const step = calcStep(startSec, endSec, widthPx)
  const rateStep = Math.max(1, Math.round(Math.max(step + scrapeSec, 4 * scrapeSec)))
  return {
    __interval: formatDuration(step),
    __interval_ms: String(step * 1000),
    __rate_interval: formatDuration(rateStep),
    __rate_interval_ms: String(rateStep * 1000),
    __range: formatDuration(rangeSec),
    __range_s: String(Math.round(rangeSec)),
    __range_ms: String(Math.round(rangeSec * 1000)),
    __from: String(Math.round(startSec * 1000)),
    __to: String(Math.round(endSec * 1000)),
  }
}

/* ------------------------------ 单位格式化 ------------------------------ */

const NAMED_COLORS: Record<string, string> = {
  green: '#73bf69',
  'dark-green': '#37872d',
  'semi-dark-green': '#56a64b',
  'light-green': '#96d98d',
  'super-light-green': '#c8f2c2',
  red: '#f2495c',
  'dark-red': '#c4162a',
  'semi-dark-red': '#e02f44',
  'light-red': '#ff7383',
  'super-light-red': '#ffa6b0',
  yellow: '#fade2a',
  'dark-yellow': '#f2cc0c',
  'semi-dark-yellow': '#f2cc0c',
  'light-yellow': '#f9e988',
  'super-light-yellow': '#fff3b0',
  orange: '#ff9830',
  'dark-orange': '#fa6400',
  'semi-dark-orange': '#ff780a',
  'light-orange': '#ffb357',
  'super-light-orange': '#ffd8a5',
  blue: '#5794f2',
  'dark-blue': '#1f60c4',
  'semi-dark-blue': '#3274d9',
  'light-blue': '#8ab8ff',
  'super-light-blue': '#c7dbff',
  purple: '#b877d9',
  'dark-purple': '#8f3bb8',
  'semi-dark-purple': '#a352cc',
  'light-purple': '#ca95e6',
  'super-light-purple': '#deb6f2',
}

export function normalizeColor(c?: string, dflt = '#73bf69'): string {
  if (!c) return dflt
  const raw = String(c).trim()
  const k = raw.toLowerCase()
  if (NAMED_COLORS[k]) return NAMED_COLORS[k]
  if (/^(#[0-9a-f]{3,8}|rgba?\(.+\)|hsla?\(.+\))/i.test(raw)) return raw
  return dflt
}

function trimNum(n: number, decimals: number | null): string {
  if (decimals !== null && decimals !== undefined && Number.isFinite(decimals)) {
    const d = Math.max(0, Math.min(10, Math.round(decimals)))
    return n.toFixed(d)
  }
  if (!Number.isFinite(n)) return String(n)
  if (n === 0) return '0'
  if (Number.isInteger(n)) return String(n)
  // 对齐 Grafana 的自动小数位：0.44→0.440、7.6→7.60、41.1→41.1、98.4→98.4、174→174
  const abs = Math.abs(n)
  if (abs >= 0.01) {
    const dec = Math.max(0, Math.min(6, 2 - Math.floor(Math.log(abs) / Math.LN10)))
    return n.toFixed(dec)
  }
  return Number(n.toPrecision(3)).toString()
}

function scaleUnits(n: number, base: number, units: string[]): { v: number; u: string } {
  let v = Math.abs(n)
  let i = 0
  while (v >= base && i < units.length - 1) {
    v /= base
    i++
  }
  return { v: n < 0 ? -v : v, u: units[i] }
}

const BYTE_SI = ['B', 'kB', 'MB', 'GB', 'TB', 'PB', 'EB']
const BYTE_IEC = ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB', 'EiB']
const SHORT_SI = ['', 'K', 'M', 'G', 'T', 'P']

function fmtTime(sec: number, decimals: number | null): string {
  const a = Math.abs(sec)
  if (a < 1e-3) return `${trimNum(sec * 1e6, decimals)} µs`
  if (a < 1) return `${trimNum(sec * 1000, decimals)} ms`
  if (a < 60) return `${trimNum(sec, decimals)} s`
  if (a < 3600) return `${trimNum(sec / 60, decimals)} min`
  if (a < 86400) return `${trimNum(sec / 3600, decimals)} h`
  return `${trimNum(sec / 86400, decimals)} d`
}

/** Grafana 单位格式化：支持 short / percent / percentunit / percent(0-100) / percent(0.0-1.0) / bytes / decbytes /
 *  time(ms,s,µs,ns) / 速率(reqps,ops,Bps,bps) / 自定义 "prefix:suffix" 或纯后缀 */
export function formatValue(n: number, unit?: string, decimals?: number | null): string {
  const dec = decimals === undefined ? null : decimals
  if (typeof n !== 'number' || Number.isNaN(n)) return 'NaN'
  if (!Number.isFinite(n)) return n > 0 ? '∞' : '-∞'
  const u = (unit || 'none').trim()
  if (!u || u === 'none') return trimNum(n, dec)

  if (u === 'short') {
    const r = scaleUnits(n, 1000, SHORT_SI)
    return trimNum(r.v, dec) + (r.u ? ' ' + r.u : '')
  }
  if (u === 'percent' || u === 'percentunit' || u.startsWith('percent(')) {
    const isUnit = u === 'percentunit' || /\(0(?:\.0+)?\s*[-–]\s*1(?:\.0+)?\)/.test(u)
    const v = isUnit ? n * 100 : n
    return `${dec !== null ? v.toFixed(Math.max(0, Math.min(10, dec))) : trimNum(v, null)}%`
  }
  if (u === 'bytes' || u === 'decbytes' || u === 'kbytes' || u === 'mbytes' || u === 'gbytes') {
    if (u === 'bytes') {
      const r = scaleUnits(n, 1024, BYTE_IEC)
      return `${trimNum(r.v, dec)} ${r.u}`
    }
    if (u === 'decbytes') {
      const r = scaleUnits(n, 1000, BYTE_SI)
      return `${trimNum(r.v, dec)} ${r.u}`
    }
    const units = u === 'kbytes' ? ['kB', 'MB', 'GB', 'TB'] : u === 'mbytes' ? ['MB', 'GB', 'TB'] : ['GB', 'TB', 'PB']
    const r = scaleUnits(n, 1024, units)
    return `${trimNum(r.v, dec)} ${r.u}`
  }
  if (u === 'Bps' || u === 'binBps') {
    const r = scaleUnits(n, u === 'Bps' ? 1000 : 1024, u === 'Bps' ? BYTE_SI : BYTE_IEC)
    return `${trimNum(r.v, dec)} ${r.u}/s`
  }
  if (u === 'bps' || u === 'binbps') {
    const units = u === 'bps' ? ['bps', 'kbps', 'Mbps', 'Gbps', 'Tbps'] : ['bps', 'Kib/s', 'Mib/s', 'Gib/s', 'Tib/s']
    const r = scaleUnits(n, u === 'bps' ? 1000 : 1024, units)
    return `${trimNum(r.v, dec)} ${r.u}`
  }
  if (u === 'locale') {
    const opts: Intl.NumberFormatOptions =
      dec !== null ? { minimumFractionDigits: dec, maximumFractionDigits: dec } : { maximumFractionDigits: 2 }
    return n.toLocaleString('en-US', opts)
  }
  if (u === 's' || u === 'dtdurations') return fmtTime(n, dec)
  if (u === 'ms' || u === 'dtdurationms') return fmtTime(n / 1000, dec)
  if (u === 'µs' || u === 'us') return fmtTime(n / 1e6, dec)
  if (u === 'ns') return fmtTime(n / 1e9, dec)
  if (u === 'm') return trimNum(n, dec) + ' min'
  if (u === 'h') return trimNum(n, dec) + ' h'
  if (u === 'd') return trimNum(n, dec) + ' d'
  if (u === 'reqps' || u === 'ops' || u === 'rps' || u === 'cps') {
    const r = scaleUnits(n, 1000, SHORT_SI)
    return `${trimNum(r.v, dec)}${r.u} ${u === 'cps' ? 'cps' : u === 'ops' ? 'ops/s' : 'req/s'}`
  }
  if (u === 'hertz' || u === 'Hz') {
    const r = scaleUnits(n, 1000, ['Hz', 'kHz', 'MHz', 'GHz'])
    return `${trimNum(r.v, dec)} ${r.u}`
  }
  if (u === 'bool') return n ? '是' : '否'

  // 自定义单位："prefix:suffix" 或纯后缀
  const ci = u.indexOf(':')
  if (ci >= 0) {
    const pre = u.slice(0, ci)
    const suf = u.slice(ci + 1).trim()
    return `${pre}${trimNum(n, dec)}${suf ? ' ' + suf : ''}`
  }
  return `${trimNum(n, dec)} ${u}`
}

/* ------------------------------ 阈值与字段配置 ------------------------------ */

export interface ThresholdStep {
  color: string
  value: number | null
}

function parseStepsFromLegacy(panel: GfPanel): ThresholdStep[] {
  const colors: string[] = Array.isArray(panel.colors) ? panel.colors : []
  let vals: number[] = []
  if (typeof panel.thresholds === 'string') {
    vals = panel.thresholds
      .split(',')
      .map((s) => Number(s.trim()))
      .filter((x) => Number.isFinite(x))
  } else if (Array.isArray(panel.thresholds)) {
    vals = panel.thresholds.map((t: any) => Number(t?.value ?? t)).filter((x: number) => Number.isFinite(x))
  }
  if (!vals.length && !colors.length) return []
  vals.sort((a, b) => a - b)
  const base = normalizeColor(colors[0], '#73bf69')
  const steps: ThresholdStep[] = [{ color: base, value: null }]
  vals.forEach((v, i) => {
    const c = colors[i + 1] || colors[i] || base
    steps.push({ color: normalizeColor(c, base), value: v })
  })
  return steps
}

/** 解析阈值阶梯；兼容现代 fieldConfig 与旧版 singlestat/gauge 的 thresholds/colors */
export function parseThresholdsFrom(value: any, legacyPanel?: GfPanel): ThresholdStep[] {
  const raw = value?.steps
  if (Array.isArray(raw) && raw.length) {
    // Grafana 阈值 mode=percentage 时 steps 的 value 是 "百分比数值"（如 80/90），实际字段值是 0-1 比例（percentunit）
    const pct = value?.mode === 'percentage'
    const steps: ThresholdStep[] = raw.map((s: any, i: number) => ({
      color: normalizeColor(s?.color, i === 0 ? '#73bf69' : '#f2495c'),
      value:
        s?.value === null || s?.value === undefined || s?.value === ''
          ? null
          : pct
            ? Number(s.value) / 100
            : Number(s.value),
    }))
    steps.sort((a, b) => (a.value === null ? -Infinity : a.value) - (b.value === null ? -Infinity : b.value))
    return steps
  }
  if (legacyPanel) return parseStepsFromLegacy(legacyPanel)
  return []
}

/** 取数值命中的阈值颜色（value >= step.value 的最后一档） */
export function thresholdColor(v: number | null, steps: ThresholdStep[], dflt = '#5794f2'): string {
  if (!steps.length) return dflt
  if (v === null || !Number.isFinite(v)) return steps[0].color
  let color = steps[0].color
  for (const s of steps) {
    if (s.value === null || v >= s.value) color = s.color
    else break
  }
  return color
}

export interface FieldProps {
  unit: string
  decimals: number | null
  min: number | null
  max: number | null
  thresholds: ThresholdStep[]
  colorMode: string
  fixedColor: string
  displayName: string
  noValue: string
  lineWidth: number | null
  fillOpacity: number | null
  showPoints: string
  stackMode: string
  barWidth: number | null
  /** Grafana fieldConfig.mappings：值/区间/正则/特殊值 → 文本+颜色 */
  mappings: ValueMapping[]
  custom: Record<string, any>
}

export interface ValueMappingResult {
  text?: string
  color?: string
  index?: number
}

export interface ValueMapping {
  type: string
  options?: Record<string, any>
}

/** 归一化 mappings：兼容 8.x 的 `{type:'value', options:{'0':{text}}}` 与 9+ 的 matrix 形式 */
export function normalizeMappings(v: any): ValueMapping[] {
  return Array.isArray(v) ? v.filter((x) => x && typeof x === 'object') : []
}

/**
 * 解析值映射（与 Grafana 语义一致）：
 * - special：`match`(null/nan/true/false/empty) 或 `options` 里的特殊值键
 * - value：options 是以值为 key 的对象（旧格式）或数组 [{value,result}]（新格式）
 * - range：options.from/to 数值区间
 * - regex：options.pattern 匹配文本
 */
export function mapValue(raw: string | number | null, mappings: ValueMapping[]): ValueMappingResult | null {
  if (!mappings || !mappings.length) return null
  const num = raw === null || raw === undefined || raw === '' ? null : Number(raw)
  const isNum = num !== null && Number.isFinite(num)
  const text = raw === null || raw === undefined ? '' : String(raw)
  for (const m of mappings) {
    const t = String(m.type || '')
    const o: any = m.options
    if (!o) continue
    if (t === 'value') {
      const pairs: Array<[string, any]> = Array.isArray(o)
        ? o.map((x: any) => [String(x?.value), x?.result])
        : Object.keys(o).map((k) => [k, o[k]])
      for (const [k, res] of pairs) {
        if (k === text || (isNum && Number(k) === num)) {
          const r = res && typeof res === 'object' ? res : { text: String(res ?? '') }
          return { text: r.text !== undefined ? String(r.text) : undefined, color: r.color, index: r.index }
        }
      }
    } else if (t === 'special') {
      const res = o.match !== undefined ? o.result : o
      const match = String(o.match || '')
      const hit =
        (match === 'null' && (raw === null || raw === undefined)) ||
        (match === 'nan' && isNum && Number.isNaN(num)) ||
        (match === 'empty' && text === '') ||
        (match === 'true' && text === 'true') ||
        (match === 'false' && text === 'false')
      if (hit && res && typeof res === 'object') {
        return { text: res.text !== undefined ? String(res.text) : undefined, color: res.color, index: res.index }
      }
    } else if (t === 'range') {
      if (!isNum) continue
      const from = o.from === null || o.from === undefined || o.from === '' ? -Infinity : Number(o.from)
      const to = o.to === null || o.to === undefined || o.to === '' ? Infinity : Number(o.to)
      if (num >= from && num <= to) {
        const res = o.result && typeof o.result === 'object' ? o.result : {}
        return { text: res.text !== undefined ? String(res.text) : undefined, color: res.color, index: res.index }
      }
    } else if (t === 'regex') {
      try {
        const re = new RegExp(String(o.pattern || ''))
        if (re.test(text)) {
          const res = o.result && typeof o.result === 'object' ? o.result : {}
          return { text: res.text !== undefined ? String(res.text) : undefined, color: res.color, index: res.index }
        }
      } catch {
        /* 忽略非法正则 */
      }
    }
  }
  return null
}

function numOrNull(v: any): number | null {
  if (v === null || v === undefined || v === '' || v === 'auto') return null
  const n = Number(v)
  return Number.isFinite(n) ? n : null
}

function legacyUnit(panel: GfPanel): string {
  const t = (panel.type || '').toLowerCase()
  if (t === 'graph' || t === 'timeseries') {
    const f = panel.yaxes?.[0]?.format
    if (typeof f === 'string' && f) return f === 'percent' ? 'percent(0-100)' : f
    return ''
  }
  if (t === 'singlestat' && typeof panel.format === 'string') return panel.format === 'none' ? '' : panel.format
  return ''
}

function overrideMatches(matcher: any, name: string, refId: string): boolean {
  if (!matcher) return false
  const opt = matcher.options
  switch (matcher.id) {
    case 'byName': {
      if (typeof opt !== 'string') return false
      if (opt.startsWith('/') && opt.lastIndexOf('/') > 0) {
        const last = opt.lastIndexOf('/')
        try {
          return new RegExp(opt.slice(1, last), opt.slice(last + 1)).test(name)
        } catch {
          return false
        }
      }
      return opt === name
    }
    case 'byRegexp': {
      if (typeof opt !== 'string' || !opt) return false
      try {
        // Grafana 的 byRegexp 覆盖按整列名匹配（等价于 ^(?:regex)$）：如 (内存使用|内存总) 只命中这些列，不会误伤 "内存使用%"
        return new RegExp('^(?:' + opt + ')$').test(name)
      } catch {
        return false
      }
    }
    case 'byFrameRefID':
      return String(opt) === refId
    default:
      return false
  }
}

/** 合并 fieldConfig.defaults 与匹配的 overrides，得到某条序列最终生效的字段属性 */
export function resolveFieldProps(panel: GfPanel, seriesName = '', refId = ''): FieldProps {
  const d = panel.fieldConfig?.defaults || {}
  const customIn = { ...(d.custom || {}) }
  const props: FieldProps = {
    unit: d.unit || legacyUnit(panel) || '',
    decimals: numOrNull(d.decimals),
    min: numOrNull(d.min),
    max: numOrNull(d.max),
    thresholds: parseThresholdsFrom(d.thresholds, panel),
    colorMode: d.color?.mode || (d.color?.fixedColor ? 'fixed' : 'thresholds'),
    fixedColor: d.color?.fixedColor || '',
    displayName: '',
    noValue: typeof d.noValue === 'string' && d.noValue ? d.noValue : '无数据',
    lineWidth: numOrNull(customIn.lineWidth),
    fillOpacity: numOrNull(customIn.fillOpacity),
    showPoints: typeof customIn.showPoints === 'string' ? customIn.showPoints : '',
    stackMode: typeof customIn.stacking?.mode === 'string' ? customIn.stacking.mode : '',
    barWidth: numOrNull(customIn.barWidth),
    mappings: normalizeMappings(d.mappings),
    custom: customIn,
  }
  if (props.min === null) props.min = numOrNull(panel.yaxes?.[0]?.min)
  if (props.max === null) props.max = numOrNull(panel.yaxes?.[0]?.max)
  if (!props.unit && panel.type === 'gauge' && typeof panel.format === 'string' && panel.format !== 'none') props.unit = panel.format
  const overrides = Array.isArray(panel.fieldConfig?.overrides) ? panel.fieldConfig.overrides : []
  for (const ov of overrides) {
    if (!overrideMatches(ov?.matcher, seriesName, refId)) continue
    for (const pr of ov.properties || []) {
      const id = String(pr?.id || '')
      const v = pr?.value
      switch (id) {
        case 'unit':
          props.unit = typeof v === 'string' ? v : props.unit
          break
        case 'decimals':
          props.decimals = numOrNull(v)
          break
        case 'min':
          props.min = numOrNull(v)
          break
        case 'max':
          props.max = numOrNull(v)
          break
        case 'thresholds':
          props.thresholds = parseThresholdsFrom(v)
          break
        case 'color':
          if (v && typeof v === 'object') {
            props.colorMode = v.mode || 'thresholds'
            if (v.fixedColor) props.fixedColor = v.fixedColor
          }
          break
        case 'displayName':
          props.displayName = typeof v === 'string' ? v : props.displayName
          break
        case 'mappings':
          props.mappings = normalizeMappings(v)
          break
        case 'noValue':
          if (typeof v === 'string' && v) props.noValue = v
          break
        default:
          if (id.startsWith('custom.')) {
            const k = id.slice(7)
            props.custom[k] = v
            if (k === 'lineWidth') props.lineWidth = numOrNull(v)
            if (k === 'fillOpacity') props.fillOpacity = numOrNull(v)
            if (k === 'showPoints' && typeof v === 'string') props.showPoints = v
            if (k === 'stacking' && typeof v?.mode === 'string') props.stackMode = v.mode
            if (k === 'barWidth') props.barWidth = numOrNull(v)
          }
      }
    }
  }
  return props
}

/* ------------------------------ 序列名 / reduce / 取值 ------------------------------ */

export function formatLegend(fmt: string | undefined, metric: Record<string, string>): string {
  const fallback = formatMetric(metric)
  const f = (fmt || '').trim()
  if (!f) return fallback
  const out = f.replace(/\{\{\s*([^{}]+?)\s*\}\}/g, (_m, key) => {
    const k = String(key).trim()
    return metric[k] ?? ''
  })
  return out.trim() || fallback
}

/** 一条序列的展示名：优先 legendFormat（{{label}} 替换），否则默认 {__name__="..."} 形式 */
export function seriesDisplayName(series: PromSeries, target?: GfTarget): string {
  if (target?.legendFormat) {
    const s = formatLegend(target.legendFormat, series.metric)
    if (s) return s
  }
  return formatMetric(series.metric)
}

export function parsePointValue(v: string | number | undefined | null): number {
  if (v === 'NaN' || v === undefined || v === null || v === '') return NaN
  if (v === '+Inf' || v === 'Inf' || v === 'Infinity') return Infinity
  if (v === '-Inf' || v === '-Infinity') return -Infinity
  return Number(v)
}

/** 对一条序列的点做 reduce（stat / gauge / table 用）。calc 取 Grafana reduceOptions.calcs[0] 的值 */
export function reducePoints(points: { t: number; v: string }[], calc = 'lastNotNull'): number | null {
  if (!points || !points.length) return null
  const nums = points.map((p) => parsePointValue(p.v))
  const valid = nums.filter((x) => !Number.isNaN(x))
  switch (calc) {
    case 'last':
      return Number.isNaN(nums[nums.length - 1]) ? null : nums[nums.length - 1]
    case 'first':
      return Number.isNaN(nums[0]) ? null : nums[0]
    case 'firstNotNull':
      return valid.length ? valid[0] : null
    case 'mean':
    case 'avg':
      return valid.length ? valid.reduce((a, b) => a + b, 0) / valid.length : null
    case 'max':
      return valid.length ? Math.max(...valid) : null
    case 'min':
      return valid.length ? Math.min(...valid) : null
    case 'sum':
      return valid.length ? valid.reduce((a, b) => a + b, 0) : null
    case 'count':
      return nums.length
    case 'range':
      return valid.length ? Math.max(...valid) - Math.min(...valid) : null
    case 'lastNotNull':
    default:
      return valid.length ? valid[valid.length - 1] : null
  }
}

/** 序列最后一个有效数值（无点或全 NaN 返回 null） */
export function lastNotNull(points: { t: number; v: string }[]): number | null {
  return reducePoints(points, 'lastNotNull')
}

/** instant 查询结果（每个 series 只有单点）转为数值 */
export function instantValue(series: PromSeries): number | null {
  const pts = series.points || []
  if (!pts.length) return null
  const n = parsePointValue(pts[pts.length - 1].v)
  return Number.isNaN(n) ? null : n
}

/** 面板展示的字段属性：用第一条序列/目标的名称与 refId 匹配 overrides 作为面板级默认 */
export function panelBaseField(panel: GfPanel): FieldProps {
  return resolveFieldProps(panel, '', '')
}

/**
 * 每条序列用哪个 Y 轴。对齐 Grafana：同一 axisPlacement + 单位 的字段共用一个 scale，
 * 因此「总磁盘量（bytes）」在左、「平均使用率（percent）」在右（auto 的第二组单位走右轴）。
 * 旧版 graph 面板则用 seriesOverrides[].yaxis=2 + yaxes[1].show 判定。
 */
export function computeSeriesAxis(panel: GfPanel, names: string[], refIdOf: (name: string) => string): Record<string, 'left' | 'right'> {
  const out: Record<string, 'left' | 'right'> = {}
  if (!names.length) return out
  const legacy = (panel.type || '').toLowerCase() === 'graph'
  if (legacy) {
    const y2shown = panel.yaxes?.[1]?.show !== false
    const overrides = Array.isArray(panel.seriesOverrides) ? panel.seriesOverrides : []
    for (const name of names) {
      let axis: 'left' | 'right' = 'left'
      for (const ov of overrides) {
        const alias = String(ov?.alias || '')
        if (!alias) continue
        let hit = false
        if (alias.startsWith('/') && alias.lastIndexOf('/') > 0) {
          const last = alias.lastIndexOf('/')
          try {
            hit = new RegExp(alias.slice(1, last)).test(name)
          } catch {
            hit = false
          }
        } else hit = alias === name || alias === '*'
        if (hit && Number(ov?.yaxis) === 2 && y2shown) axis = 'right'
      }
      out[name] = axis
    }
    return out
  }
  // 现代 timeseries：按 (axisPlacement, unit) 分组，第二组（≠ 第一组）放右轴
  const groups: string[] = []
  const groupOf = new Map<string, string>()
  for (const name of names) {
    const p = resolveFieldProps(panel, name, refIdOf(name))
    const placement = String(p.custom?.axisPlacement || 'auto')
    if (placement === 'hidden') {
      groupOf.set(name, '')
      continue
    }
    const key = placement + '|' + (p.unit || '')
    if (!groups.includes(key)) groups.push(key)
    groupOf.set(name, key)
  }
  const first = groups[0]
  for (const name of names) {
    const g = groupOf.get(name)
    out[name] = g && g !== first ? 'right' : 'left'
  }
  return out
}

/** 右轴的单位（用于格式化右轴刻度，如平均使用率的 percent） */
export function computeRightAxisUnit(panel: GfPanel, names: string[], axis: Record<string, 'left' | 'right'>): string {
  for (const n of names) if (axis[n] === 'right') return resolveFieldProps(panel, n, '').unit || ''
  return ''
}

/** 是否统计类面板（默认用瞬时查询） */
export function isStatLike(type?: string): boolean {
  const t = (type || '').toLowerCase()
  return t === 'stat' || t === 'singlestat' || t === 'gauge' || t === 'bargauge' || t === 'table'
}

/** 面板 target 实际查询方式：统计类默认 instant；timeseries 默认 range；target.instant=true 强制 instant */
export function targetIsInstant(panelType: string | undefined, target: GfTarget, graphMode?: string): boolean {
  if (target.instant === true) return true
  if (target.range === false) return true
  // stat 面板配了迷你趋势图（graphMode=area/line）时需要区间数据，否则背景曲线没有点
  const t = (panelType || '').toLowerCase()
  if ((t === 'stat' || t === 'singlestat') && (graphMode === 'area' || graphMode === 'line')) return false
  return isStatLike(panelType)
}

/** 面板类型归一化：旧版 graph → timeseries，singlestat → stat */
export function panelKind(panel: GfPanel): string {
  const t = (panel.type || 'timeseries').toLowerCase()
  if (t === 'graph') return 'timeseries'
  if (t === 'singlestat') return 'stat'
  return t
}

export const SUPPORTED_PANEL_KINDS = ['timeseries', 'stat', 'gauge', 'bargauge', 'piechart', 'table', 'text', 'row']

/* ------------------------------ 表格转换管线（Grafana transformations 兼容） ------------------------------ */

export interface TableInputSeries {
  metric: Record<string, string>
  points: Array<{ t: number; v: number }>
}

export interface TableInput {
  target: GfTarget
  series: TableInputSeries[]
}

export interface TableColumnModel {
  key: string
  name: string
  props: FieldProps
  /** 空值时展示文案（未显式配置 noValue 时为空字符串） */
  noValue: string
  isValue: boolean
  isTime: boolean
}

export interface TableModel {
  columns: TableColumnModel[]
  rows: Array<Array<string | number | null>>
  totalRows: number
}

interface Frame {
  refId: string
  labels: string[]
  rows: Array<Record<string, any>>
}

interface WorkCol {
  key: string
  name: string
}

interface WorkTable {
  cols: WorkCol[]
  rows: Array<Record<string, any>>
}

function seriesLastValue(s: TableInputSeries): number | null {
  const pts = s.points || []
  const p = pts.length ? pts[pts.length - 1] : null
  if (!p) return null
  const v = typeof p.v === 'number' ? p.v : Number(p.v)
  return Number.isFinite(v) ? v : null
}

function buildFrames(inputs: TableInput[]): Frame[] {
  const out: Frame[] = []
  ;(inputs || []).forEach((inp, idx) => {
    const series = inp.series || []
    if (!series.length) return
    const refId = inp.target?.refId || String.fromCharCode(65 + idx)
    const labelSet = new Set<string>()
    for (const s of series) {
      for (const k of Object.keys(s.metric || {})) if (k !== '__name__') labelSet.add(k)
    }
    const labels = [...labelSet].sort()
    const rows = series.map((s) => {
      const row: Record<string, any> = {}
      for (const l of labels) {
        if (s.metric && s.metric[l] !== undefined) row[l] = s.metric[l]
      }
      const pts = s.points || []
      const p = pts.length ? pts[pts.length - 1] : null
      row.Time = p ? p.t : null
      row['Value #' + refId] = seriesLastValue(s)
      return row
    })
    out.push({ refId, labels, rows })
  })
  return out
}

function legendOfTarget(panel: GfPanel, refId: string): string {
  const t = (panel.targets || []).find((x) => (x.refId || 'A') === refId)
  return String(t?.legendFormat || '').trim()
}

function simpleTable(frames: Frame[], panel: GfPanel): WorkTable {
  const labelSet = new Set<string>()
  for (const f of frames) for (const l of f.labels) labelSet.add(l)
  const labels = [...labelSet].sort()
  const framesSorted = frames
  const cols: WorkCol[] = [
    ...labels.map((l) => ({ key: l, name: l })),
    ...framesSorted.map((f) => {
      const lg = legendOfTarget(panel, f.refId)
      return { key: 'Value #' + f.refId, name: framesSorted.length === 1 ? lg || 'Value' : lg || 'Value #' + f.refId }
    }),
  ]
  const rows: Array<Record<string, any>> = []
  for (const f of framesSorted) rows.push(...f.rows)
  return { cols, rows }
}

function mergeFrames(frames: Frame[]): WorkTable {
  const nonEmpty = frames.filter((f) => f.rows.length)
  if (!nonEmpty.length) return { cols: [], rows: [] }
  const labelSet = new Set<string>()
  for (const f of nonEmpty) for (const l of f.labels) labelSet.add(l)
  const labels = [...labelSet].sort()
  const common = nonEmpty[0].labels.filter((l) => nonEmpty.every((f) => f.labels.includes(l)))
  const cols: WorkCol[] = [
    ...labels.map((l) => ({ key: l, name: l })),
    { key: 'Time', name: 'Time' },
    ...nonEmpty.map((f) => ({ key: 'Value #' + f.refId, name: 'Value #' + f.refId })),
  ]
  const map = new Map<string, Record<string, any>>()
  let seq = 0
  for (const f of nonEmpty) {
    for (const r of f.rows) {
      const key = common.length ? common.map((l) => String(r[l] ?? '')).join('\u0001') : '\u0000' + seq++
      let out = map.get(key)
      if (!out) {
        out = {}
        map.set(key, out)
      }
      for (const l of f.labels) if (out[l] === undefined && r[l] !== undefined) out[l] = r[l]
      out['Value #' + f.refId] = r['Value #' + f.refId]
      if (out.Time === undefined) out.Time = r.Time
    }
  }
  return { cols, rows: [...map.values()] }
}

function seriesToColumns(frames: Frame[], opts: any): WorkTable {
  const byField = String(opts?.byField || '').trim()
  const labelSet = new Set<string>()
  for (const f of frames) for (const l of f.labels) labelSet.add(l)
  const labels = [...labelSet].sort()
  const cols: WorkCol[] = [
    ...labels.map((l) => ({ key: l, name: l })),
    ...frames.map((_, i) => ({ key: 'Time ' + (i + 1), name: 'Time ' + (i + 1) })),
    ...frames.map((f) => ({ key: 'Value #' + f.refId, name: 'Value #' + f.refId })),
  ]
  const map = new Map<string, Record<string, any>>()
  frames.forEach((f, i) => {
    for (const r of f.rows) {
      const key = byField ? String(r[byField] ?? '') : String(map.size) + ':' + i
      let out = map.get(key)
      if (!out) {
        out = {}
        map.set(key, out)
      }
      for (const l of f.labels) if (out[l] === undefined && r[l] !== undefined) out[l] = r[l]
      out['Time ' + (i + 1)] = r.Time
      out['Value #' + f.refId] = r['Value #' + f.refId]
    }
  })
  return { cols, rows: [...map.values()] }
}

function applyOrganize(table: WorkTable, opts: any): WorkTable {
  const exclude = (opts?.excludeByName as Record<string, boolean>) || {}
  const rename = (opts?.renameByName as Record<string, string>) || {}
  const index = (opts?.indexByName as Record<string, number>) || {}
  const kept = table.cols
    .filter((c) => !exclude[c.key] && !exclude[c.name])
    .map((c) => {
      const origName = c.name
      let name = c.name
      if (rename[c.key] !== undefined) name = String(rename[c.key])
      else if (rename[origName] !== undefined) name = String(rename[origName])
      const rawIdx = index[c.key] !== undefined ? index[c.key] : index[origName]
      const idxNum = rawIdx === undefined || rawIdx === null || (rawIdx as any) === '' ? null : Number(rawIdx)
      return { key: c.key, name, origName, idx: idxNum !== null && Number.isFinite(idxNum) ? idxNum : null }
    })
  const indexed = kept.filter((c) => c.idx !== null).sort((a, b) => (a.idx as number) - (b.idx as number))
  const rest = kept.filter((c) => c.idx === null)
  return { cols: [...indexed, ...rest].map((c) => ({ key: c.key, name: c.name })), rows: table.rows }
}

function applyFilterFields(table: WorkTable, opts: any): WorkTable {
  const inc = opts?.include
  const exc = opts?.exclude
  const patternTest = (name: string, pat: string): boolean => {
    try {
      return new RegExp(pat).test(name)
    } catch {
      return false
    }
  }
  const matchSpec = (spec: any, name: string): boolean => {
    if (!spec || typeof spec !== 'object') return false
    const names: string[] | null = Array.isArray(spec.names) ? spec.names.map(String) : null
    const pattern = typeof spec.pattern === 'string' && spec.pattern ? spec.pattern : null
    if (!names && !pattern) return false
    return (!!names && names.includes(name)) || (!!pattern && patternTest(name, pattern))
  }
  let cols = table.cols
  if (inc && (Array.isArray(inc.names) || (typeof inc.pattern === 'string' && inc.pattern))) {
    cols = cols.filter((c) => matchSpec(inc, c.name))
  }
  if (exc && (Array.isArray(exc.names) || (typeof exc.pattern === 'string' && exc.pattern))) {
    cols = cols.filter((c) => !matchSpec(exc, c.name))
  }
  return { cols, rows: table.rows }
}

function hasExplicitNoValue(panel: GfPanel, colName: string, refId: string): boolean {
  const d = panel.fieldConfig?.defaults || {}
  if (d.noValue !== undefined && d.noValue !== null && d.noValue !== '') return true
  const overrides = Array.isArray(panel.fieldConfig?.overrides) ? panel.fieldConfig!.overrides! : []
  for (const ov of overrides) {
    if (!overrideMatches(ov?.matcher, colName, refId)) continue
    for (const pr of ov.properties || []) if (pr?.id === 'noValue') return true
  }
  return false
}

/**
 * 把一组查询结果转换为表格模型：
 * - 兼容 Grafana transformations：seriesToColumns / merge / organize（exclude/rename/index）/ filterFieldsByName；
 * - 每列独立套用 fieldConfig.defaults + overrides 的 unit / decimals / thresholds / color / custom.*;
 * - 支持 options.sortBy（按显示列排序）与 noValue。
 */
export function buildTableModel(panel: GfPanel, inputs: TableInput[]): TableModel {
  const frames = buildFrames(inputs || [])
  if (!frames.length) return { columns: [], rows: [], totalRows: 0 }
  const transforms: any[] = Array.isArray((panel as any).transformations) ? (panel as any).transformations : []
  const joinNeeded = transforms.some((t) => t && (t.id === 'merge' || t.id === 'seriesToColumns'))
  let work: WorkTable | null = joinNeeded ? null : simpleTable(frames, panel)
  for (const tr of transforms) {
    if (!tr || typeof tr !== 'object') continue
    const id = String(tr.id || '')
    if (id === 'seriesToColumns') {
      if (!work) work = seriesToColumns(frames, tr.options || {})
    } else if (id === 'merge') {
      if (!work) work = mergeFrames(frames)
    } else if (id === 'organize') {
      if (work) work = applyOrganize(work, tr.options || {})
    } else if (id === 'filterFieldsByName') {
      if (work) work = applyFilterFields(work, tr.options || {})
    }
  }
  if (!work) work = simpleTable(frames, panel)
  if (!work.cols.length) return { columns: [], rows: [], totalRows: 0 }

  const columns: TableColumnModel[] = work.cols.map((c) => {
    const m = /^Value #(.+)$/.exec(c.key)
    const refId = m ? m[1] : ''
    const props = resolveFieldProps(panel, c.name, refId)
    const isValue = !!m
    const isTime = /^Time( \d+)?$/.test(c.key) || /^Time( \d+)?$/.test(c.name)
    return {
      key: c.key,
      name: c.name,
      props,
      noValue: hasExplicitNoValue(panel, c.name, refId) ? props.noValue : '',
      isValue,
      isTime,
    }
  })

  let rows = work.rows
  const sortBy: any[] = Array.isArray((panel.options as any)?.sortBy) ? (panel.options as any).sortBy : []
  if (sortBy.length) {
    const rule = sortBy[0] || {}
    // Grafana 的 sortBy.displayName 用的是「展示名」（override 后的名字），所以这里两种都匹配
    const ci = columns.findIndex((c) => c.props.displayName === rule.displayName || c.name === rule.displayName)
    if (ci >= 0) {
      const col = columns[ci]
      const colKey = col.key
      const numeric = col.isValue
      const dir = rule.desc ? -1 : 1
      // Grafana 的排序作用在字段原始值上（0/1 → Down/Up 时 Down 在前），映射只影响显示
      rows = rows
        .map((r, i) => ({ r, i }))
        .sort((a, b) => {
          const va = a.r[colKey]
          const vb = b.r[colKey]
          const na = va === null || va === undefined || va === ''
          const nb = vb === null || vb === undefined || vb === ''
          if (na && nb) return a.i - b.i
          if (na) return 1
          if (nb) return -1
          let cmp: number
          if (numeric || (typeof va === 'number' && typeof vb === 'number')) cmp = Number(va) - Number(vb)
          else cmp = String(va).localeCompare(String(vb), 'en')
          return cmp !== 0 ? cmp * dir : a.i - b.i
        })
        .map((x) => x.r)
    }
  }

  const totalRows = rows.length
  const limited = rows.slice(0, 500).map((row) => columns.map((c) => (row[c.key] === undefined ? null : row[c.key])))
  return { columns, rows: limited, totalRows }
}
