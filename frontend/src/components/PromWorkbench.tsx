import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { useSearchParams } from 'react-router-dom'
import {
  Alert,
  Button,
  Checkbox,
  DatePicker,
  Dropdown,
  Input,
  Popover,
  Select,
  Space,
  Spin,
  Table,
  Tabs,
  Tag,
  Tooltip,
  message,
} from 'antd'
import {
  ClearOutlined,
  CodeOutlined,
  DownloadOutlined,
  HistoryOutlined,
  LineChartOutlined,
  ReloadOutlined,
  SearchOutlined,
  TableOutlined,
  ThunderboltOutlined,
} from '@ant-design/icons'
import dayjs, { type Dayjs } from 'dayjs'
import { promApi, type DataSource, type MetricMeta, type PromQueryResult, type PromSeries } from '../api'
import { fmtClock, fmtDateTime, fmtVal, formatMetric, parseDurationSeconds, resultToCsv } from '../prom'
import { completionContext, matchNames, type AcMatch } from '../promAutocomplete'
import TimeSeriesChart from './TimeSeriesChart'

const QUICK_RANGES = [
  { value: '5m', label: '最近 5 分钟', seconds: 300 },
  { value: '15m', label: '最近 15 分钟', seconds: 900 },
  { value: '1h', label: '最近 1 小时', seconds: 3600 },
  { value: '6h', label: '最近 6 小时', seconds: 21600 },
  { value: '24h', label: '最近 24 小时', seconds: 86400 },
  { value: '7d', label: '最近 7 天', seconds: 604800 },
]

const REFRESH_OPTIONS = [
  { value: 0, label: '关闭' },
  { value: 15, label: '15 秒' },
  { value: 30, label: '30 秒' },
  { value: 60, label: '1 分钟' },
  { value: 300, label: '5 分钟' },
]

const EXAMPLES = [
  { label: '在线目标 up', expr: 'up' },
  { label: '各 job 在线目标数', expr: 'sum by (job) (up)' },
  { label: '各实例 CPU 空闲率', expr: 'avg by (instance) (rate(node_cpu_seconds_total{mode="idle"}[5m]))' },
  { label: '各实例 CPU 使用率', expr: '100 - (avg by (instance) (rate(node_cpu_seconds_total{mode="idle"}[5m])) * 100)' },
  { label: '节点内存使用率', expr: '100 * (1 - node_memory_MemAvailable_bytes / node_memory_MemTotal_bytes)' },
  { label: 'HTTP 请求速率（按 job）', expr: 'sum by (job) (rate(http_requests_total[5m]))' },
  { label: '容器 CPU 使用（按 namespace）', expr: 'sum by (namespace) (rate(container_cpu_usage_seconds_total[5m]))' },
  { label: '容器内存使用（按 namespace）', expr: 'sum by (namespace) (container_memory_working_set_bytes)' },
]

const HIST_KEY = 'opshub_prom_history'
const AC_KEY = 'opshub_prom_autocomplete'
const AC_LIMIT = 100

type AcKind = 'metric' | 'labelName' | 'labelValue'

interface AcState {
  open: boolean
  kind: AcKind
  /** labelValue 上下文所属标签名 */
  labelName?: string
  /** labelValue 上下文是否已位于引号内 */
  quoted?: boolean
  /** 标签值首次拉取中 */
  loading?: boolean
  items: AcMatch[]
  total: number
  index: number
  start: number
  end: number
  query: string
  /** 用户是否用方向键/悬停主动选择了候选项（决定 Enter 是补全还是执行查询） */
  navigated: boolean
}

const EMPTY_AC: AcState = { open: false, kind: 'metric', items: [], total: 0, index: 0, start: 0, end: 0, query: '', navigated: false, loading: false }

/** 括号 / 引号自动配对表：输入左侧符号时自动补全右侧 */
const PAIR_MAP: Record<string, string> = { '(': ')', '[': ']', '{': '}', '"': '"', "'": "'", '`': '`' }
const OPENERS = new Set(Object.keys(PAIR_MAP))
const CLOSERS = new Set(Object.values(PAIR_MAP))

/** 指标 / 标签名立方体图标（对齐 Grafana 候选列表） */
function CubeIcon() {
  return (
    <svg className="prom-ac-icon" width="14" height="14" viewBox="0 0 16 16" fill="none" aria-hidden="true">
      <path d="M8 1.4 13.7 4.6v6.8L8 14.6 2.3 11.4V4.6L8 1.4Z" stroke="currentColor" strokeWidth="1.35" strokeLinejoin="round" />
      <path d="M2.3 4.6 8 7.8l5.7-3.2M8 7.8v6.8" stroke="currentColor" strokeWidth="1.35" strokeLinejoin="round" />
    </svg>
  )
}

/** 标签值吊牌图标 */
function TagIcon() {
  return (
    <svg className="prom-ac-icon prom-ac-icon-tag" width="14" height="14" viewBox="0 0 16 16" fill="none" aria-hidden="true">
      <path d="M2.2 2.2h5.9L14 8.1l-5.9 5.9-5.9-5.9V2.2Z" stroke="currentColor" strokeWidth="1.35" strokeLinejoin="round" />
      <circle cx="5.2" cy="5.2" r="1.2" fill="currentColor" />
    </svg>
  )
}

/** 指标名按命中下标分段高亮（连续命中的字符合并为一个高亮片段） */
function HighlightedName({ name, indices }: { name: string; indices: number[] }) {
  if (!indices.length) return <>{name}</>
  const hit = new Set(indices)
  const out: ReactNode[] = []
  let i = 0
  while (i < name.length) {
    let j = i + 1
    const isHit = hit.has(i)
    while (j < name.length && hit.has(j) === isHit) j++
    const seg = name.slice(i, j)
    out.push(isHit ? <span key={i} className="prom-ac-hl">{seg}</span> : <span key={i}>{seg}</span>)
    i = j
  }
  return <>{out}</>
}

interface HistItem {
  expr: string
  tab: 'graph' | 'table'
  ts: number
}

function loadHistory(): HistItem[] {
  try {
    const raw = localStorage.getItem(HIST_KEY)
    const arr = raw ? JSON.parse(raw) : []
    if (!Array.isArray(arr)) return []
    return arr.filter((x) => x && typeof x.expr === 'string').slice(0, 30)
  } catch {
    return []
  }
}

interface RunOpts {
  tab?: 'graph' | 'table'
  expr?: string
  bounds?: { start: number; end: number }
  /** 本次执行使用的时间范围 key（用于同步 URL；不传则取当前 state） */
  range?: string
  addHistory?: boolean
  silent?: boolean
  syncUrl?: boolean
}

/** Prometheus 查询工作台（参考 Prometheus 自带 Expression Browser，并增强：指标浏览器、历史、缩放、导出、URL 深链） */
export default function PromWorkbench({ ds }: { ds: DataSource }) {
  const [sp, setSp] = useSearchParams()
  const initExpr = sp.get('expr') || ''
  const initTab: 'graph' | 'table' = sp.get('tab') === 'table' ? 'table' : 'graph'
  const initRange = QUICK_RANGES.some((r) => r.value === sp.get('range')) ? (sp.get('range') as string) : '1h'

  const [expr, setExpr] = useState(initExpr)
  const [tab, setTab] = useState<'graph' | 'table'>(initTab)
  const [rangeKey, setRangeKey] = useState(initRange)
  const [customRange, setCustomRange] = useState<[Dayjs, Dayjs] | null>(null)
  const [stepInput, setStepInput] = useState('')
  const [refreshSec, setRefreshSec] = useState(0)
  const [zoom, setZoom] = useState<{ start: number; end: number } | null>(null)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [result, setResult] = useState<PromQueryResult | null>(null)
  const [ranTab, setRanTab] = useState<'graph' | 'table'>(initTab)
  const [ranBounds, setRanBounds] = useState<{ start: number; end: number } | null>(null)
  const [lastRunAt, setLastRunAt] = useState<number | null>(null)
  const [history, setHistory] = useState<HistItem[]>(() => loadHistory())
  const [histOpen, setHistOpen] = useState(false)

  const [metrics, setMetrics] = useState<string[]>([])
  const [meta, setMeta] = useState<Record<string, MetricMeta[]>>({})
  const [labels, setLabels] = useState<string[]>([])
  const [labelValues, setLabelValues] = useState<Record<string, string[]>>({})
  const [explorerLoading, setExplorerLoading] = useState(false)
  const [explorerErr, setExplorerErr] = useState('')
  const [metricKw, setMetricKw] = useState('')

  const [autoComplete, setAutoComplete] = useState<boolean>(() => {
    try {
      return localStorage.getItem(AC_KEY) !== '0'
    } catch {
      return true
    }
  })
  const [ac, setAc] = useState<AcState>(EMPTY_AC)
  const acRef = useRef<AcState>(EMPTY_AC)
  acRef.current = ac
  const acPanelRef = useRef<HTMLDivElement>(null)
  /** 已请求过标签值的标签名（避免重复请求 / 空结果反复拉取） */
  const labelFetchRef = useRef<Set<string>>(new Set())

  const taRef = useRef<any>(null)
  const runRef = useRef<(opts?: RunOpts) => void>(() => {})

  const loadExplorer = async (silent = false) => {
    if (!silent) setExplorerLoading(true)
    setExplorerErr('')
    try {
      const [ms, md, ls] = await Promise.all([
        promApi.metrics(ds.id),
        promApi.metadata(ds.id).catch(() => ({})),
        promApi.labels(ds.id).catch(() => []),
      ])
      setMetrics(ms || [])
      setMeta(md || {})
      // 隐藏 __name__（它由指标名补全覆盖，混在标签候选里只会干扰）
      setLabels((ls || []).filter((n) => n !== '__name__').slice().sort((a, b) => a.localeCompare(b, 'en', { sensitivity: 'base' }) || (a < b ? -1 : a > b ? 1 : 0)))
      // 手动刷新指标列表时一并清空标签值缓存，下次使用时重新拉取
      setLabelValues({})
      labelFetchRef.current = new Set()
    } catch (e: any) {
      setExplorerErr(e?.message || '加载指标列表失败')
    } finally {
      setExplorerLoading(false)
    }
  }

  useEffect(() => {
    loadExplorer()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [ds.id])

  const computeBounds = (rk = rangeKey, cr = customRange): { start: number; end: number } => {
    if (rk === 'custom' && cr && cr[0] && cr[1]) {
      return { start: Math.floor(cr[0].valueOf() / 1000), end: Math.floor(cr[1].valueOf() / 1000) }
    }
    const cfg = QUICK_RANGES.find((r) => r.value === rk) || QUICK_RANGES[2]
    const end = Math.floor(Date.now() / 1000)
    return { start: end - cfg.seconds, end }
  }

  const pushHistory = (q: string, t: 'graph' | 'table') => {
    setHistory((prev) => {
      const next = [{ expr: q, tab: t, ts: Date.now() }, ...prev.filter((h) => !(h.expr === q && h.tab === t))].slice(0, 30)
      try {
        localStorage.setItem(HIST_KEY, JSON.stringify(next))
      } catch {
        /* ignore */
      }
      return next
    })
  }

  const clearHistory = () => {
    setHistory([])
    try {
      localStorage.removeItem(HIST_KEY)
    } catch {
      /* ignore */
    }
  }

  const queryRequest = useRef<AbortController>()
  const execute = async (opts: RunOpts = {}) => {
    const targetTab = opts.tab ?? tab
    const q = (opts.expr ?? expr).trim()
    if (!q) {
      if (!opts.silent) message.warning('请输入 PromQL 查询语句')
      return
    }
    const bounds = opts.bounds ?? (targetTab === 'graph' && zoom ? zoom : computeBounds())
    const stepRaw = stepInput.trim()
    const stepSec = parseDurationSeconds(stepRaw)
    if (stepRaw && (Number.isNaN(stepSec) || stepSec <= 0)) {
      if (!opts.silent) message.warning('步长格式不正确，示例：15s / 1m / 5m 或纯数字（秒）')
      return
    }
    if (opts.silent && (queryRequest.current || document.hidden)) return
    queryRequest.current?.abort()
    const controller = new AbortController()
    queryRequest.current = controller
    if (!opts.silent) setLoading(true)
    setError('')
    try {
      const res =
        targetTab === 'graph'
          ? await promApi.queryRange(ds.id, q, bounds.start, bounds.end, stepSec, controller.signal)
          : await promApi.query(ds.id, q, bounds.end, controller.signal)
      if (controller.signal.aborted) return
      setResult(res)
      setRanTab(targetTab)
      setRanBounds(bounds)
      setLastRunAt(Date.now())
      if (opts.addHistory !== false && !opts.silent) pushHistory(q, targetTab)
      if (opts.syncUrl !== false) {
        const next = new URLSearchParams(sp)
        next.set('ds', ds.id)
        next.set('expr', q)
        next.set('tab', targetTab)
        const rk = opts.range ?? rangeKey
        if (rk !== 'custom') next.set('range', rk)
        else next.delete('range')
        setSp(next, { replace: true })
      }
    } catch (e: any) {
      if (controller.signal.aborted) return
      setError(e?.message || '查询失败')
      setResult(null)
      setRanBounds(bounds)
    } finally {
      if (queryRequest.current === controller) {
        queryRequest.current = undefined
        if (!opts.silent) setLoading(false)
      }
    }
  }

  runRef.current = (opts?: RunOpts) => {
    execute({ ...(opts || {}), silent: true, addHistory: false, syncUrl: false })
  }

  // 首次进入：URL 带 expr 时自动执行
  useEffect(() => {
    if (initExpr.trim()) execute({ expr: initExpr, tab: initTab, addHistory: false, syncUrl: false })
    return () => queryRequest.current?.abort()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  // 自动刷新
  useEffect(() => {
    if (!refreshSec) return
    const id = window.setInterval(() => runRef.current({}), refreshSec * 1000)
    return () => window.clearInterval(id)
  }, [refreshSec])

  const onRangeChange = (val: string) => {
    setRangeKey(val)
    setZoom(null)
    if (val === 'custom') {
      if (!customRange) setCustomRange([dayjs().subtract(1, 'hour'), dayjs()])
      return
    }
    if (expr.trim()) {
      const bounds = computeBounds(val, customRange)
      execute({ bounds, addHistory: false, range: val })
    }
  }

  const onCustomRangeChange = (val: any) => {
    if (!val || !val[0] || !val[1]) return
    setCustomRange(val as [Dayjs, Dayjs])
    setZoom(null)
    if (expr.trim()) {
      execute({ bounds: { start: val[0].unix(), end: val[1].unix() }, addHistory: false, range: 'custom' })
    }
  }

  const onTabChange = (t: string) => {
    const nt: 'graph' | 'table' = t === 'table' ? 'table' : 'graph'
    setTab(nt)
    if (expr.trim()) execute({ tab: nt, addHistory: true })
  }

  const onZoom = (s: number, e: number) => {
    setZoom({ start: s, end: e })
    execute({ tab: 'graph', bounds: { start: s, end: e }, addHistory: false })
  }

  const onResetZoom = () => {
    setZoom(null)
    if (expr.trim()) execute({ tab: 'graph', bounds: computeBounds(), addHistory: false })
  }

  const runExample = (ex: { expr: string }) => {
    setExpr(ex.expr)
    setZoom(null)
    execute({ expr: ex.expr, addHistory: true, bounds: computeBounds() })
  }

  const applyHistory = (h: HistItem) => {
    setHistOpen(false)
    setExpr(h.expr)
    setTab(h.tab)
    setZoom(null)
    execute({ expr: h.expr, tab: h.tab, addHistory: true, bounds: computeBounds() })
  }

  const insertMetric = (name: string) => {
    const el: HTMLTextAreaElement | undefined = taRef.current?.resizableTextArea?.textArea
    if (!el) {
      setExpr((cur) => (cur.trim() ? `${cur.trim()} ${name}` : name))
      return
    }
    const cur = expr
    const start = el.selectionStart ?? cur.length
    const end = el.selectionEnd ?? cur.length
    const before = cur.slice(0, start)
    const after = cur.slice(end)
    const sep = before && !/[\s(,{+\-*/]$/.test(before) ? ' ' : ''
    const afterSep = after && !/^[\s),}\]]/.test(after) ? ' ' : ''
    const next = before + sep + name + afterSep + after
    setExpr(next)
    const pos = (before + sep + name).length
    requestAnimationFrame(() => {
      el.focus()
      el.setSelectionRange(pos, pos)
    })
  }

  // ---------- 指标名 / 标签名 / 标签值自动补全 ----------
  const closeAc = () => setAc((prev) => (prev.open ? { ...EMPTY_AC } : prev))

  const ensureLabelValues = (name: string) => {
    if (!name || labelFetchRef.current.has(name)) return
    labelFetchRef.current.add(name)
    promApi
      .labelValues(ds.id, name)
      .then((vals) =>
        setLabelValues((prev) => ({ ...prev, [name]: Array.isArray(vals) ? [...vals].sort((a, b) => a.localeCompare(b, 'en', { sensitivity: 'base' }) || (a < b ? -1 : a > b ? 1 : 0)) : [] })),
      )
      .catch(() => setLabelValues((prev) => ({ ...prev, [name]: [] })))
  }

  /** 按给定文本与光标位置计算当前上下文并更新候选面板（供输入/光标移动/程序化插字符统一调用） */
  const computeAndSetAc = (value: string, caretPos: number, force = false) => {
    if (!autoComplete) {
      closeAc()
      return
    }
    const ctx = completionContext(value, caretPos)
    if (!ctx.valid || ctx.kind === 'none') {
      closeAc()
      return
    }
    // 指标名：只有输入了前缀（或 Ctrl+Space 手动触发）才弹；标签名/标签值：空 token 也自动弹（刚输入 { 或 = 时）
    if (ctx.kind === 'metric' && ctx.token === '' && !force) {
      closeAc()
      return
    }
    const base = {
      ...EMPTY_AC,
      open: true,
      index: 0,
      start: ctx.start,
      end: ctx.end,
      query: ctx.token,
      navigated: false,
      loading: false,
      labelName: ctx.labelName,
      quoted: ctx.quoted,
    }
    if (ctx.kind === 'labelName') {
      const { items, total } = matchNames(labels, ctx.token, AC_LIMIT)
      if (!items.length || (ctx.token !== '' && items[0].name === ctx.token)) {
        closeAc()
        return
      }
      setAc({ ...base, kind: 'labelName', items, total })
      return
    }
    if (ctx.kind === 'labelValue') {
      const label = ctx.labelName || ''
      const cached = labelValues[label]
      if (!cached) {
        ensureLabelValues(label)
        setAc({ ...base, kind: 'labelValue', labelName: label, items: [], total: 0, loading: true })
        return
      }
      // 标签值（IP、服务名、hash 等）只做连续子串匹配，子序列模糊只会带来噪声
      const { items, total } = matchNames(cached, ctx.token, AC_LIMIT, false)
      // 引号内的标签值完整输入后自动收起；未加引号时保留候选（回车/Tab 补全会自动补上引号）
      if (!items.length || (ctx.quoted && ctx.token !== '' && items[0].name === ctx.token)) {
        closeAc()
        return
      }
      setAc({ ...base, kind: 'labelValue', labelName: label, items, total })
      return
    }
    // 指标名：已完整输入某个指标名（精确命中并排在首位）时收起候选，避免遮挡下方查询控件；
    // 继续输入更长的名字（或删字符）会重新弹出，Ctrl+Space 也可随时手动唤出
    const { items, total } = matchNames(metrics, ctx.token, AC_LIMIT)
    if (!items.length || items[0].name === ctx.token) {
      closeAc()
      return
    }
    setAc({ ...base, kind: 'metric', items, total })
  }

  // 标签值异步返回后：若候选面板仍停留在「标签值加载中」，按当前文本/光标重新计算并展示
  useEffect(() => {
    const cur = acRef.current
    if (!cur.open || cur.kind !== 'labelValue' || !cur.labelName) return
    if (!(cur.labelName in labelValues)) return
    const el: HTMLTextAreaElement | undefined = taRef.current?.resizableTextArea?.textArea
    if (!el || document.activeElement !== el) {
      closeAc()
      return
    }
    computeAndSetAc(el.value, el.selectionStart ?? 0)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [labelValues])

  const updateAc = (force = false, elOverride?: HTMLTextAreaElement | null) => {
    if (!autoComplete) {
      closeAc()
      return
    }
    const el: HTMLTextAreaElement | undefined = elOverride || taRef.current?.resizableTextArea?.textArea
    if (!el) return
    if (el.selectionStart !== el.selectionEnd) {
      closeAc()
      return
    }
    computeAndSetAc(el.value, el.selectionStart ?? 0, force)
  }

  const acceptAc = (idx: number) => {
    const item = ac.items[idx]
    if (!item) {
      closeAc()
      return
    }
    const el: HTMLTextAreaElement | undefined = taRef.current?.resizableTextArea?.textArea
    const cur = el ? el.value : expr
    const before = cur.slice(0, ac.start)
    const after = cur.slice(ac.end)
    let ins = item.name
    if (ac.kind === 'labelValue') {
      const esc = item.name.replace(/\\/g, '\\\\').replace(/"/g, '\\"')
      ins = ac.quoted ? esc : `"${esc}"`
    }
    const next = before + ins + after
    setExpr(next)
    setAc({ ...EMPTY_AC })
    const pos = (before + ins).length
    requestAnimationFrame(() => {
      el?.focus()
      el?.setSelectionRange(pos, pos)
    })
  }

  const moveAc = (delta: number) => {
    if (!ac.open || !ac.items.length) return
    const n = ac.items.length
    const index = (ac.index + delta + n) % n
    setAc({ ...ac, index, navigated: true })
    requestAnimationFrame(() => {
      acPanelRef.current?.querySelector<HTMLElement>(`.prom-ac-item[data-idx="${index}"]`)?.scrollIntoView({ block: 'nearest' })
    })
  }

  const exportCsv = () => {
    if (!result) return
    const blob = new Blob([resultToCsv(result)], { type: 'text/csv;charset=utf-8' })
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = `prom-query-${new Date().toISOString().replace(/[:.]/g, '-').slice(0, 19)}.csv`
    document.body.appendChild(a)
    a.click()
    a.remove()
    URL.revokeObjectURL(url)
  }

  const explorer = useMemo(() => {
    const kw = metricKw.trim().toLowerCase()
    const all = kw ? metrics.filter((m) => m.toLowerCase().includes(kw)) : metrics
    return { list: all.slice(0, 300), total: all.length }
  }, [metrics, metricKw])

  const statsText = result
    ? `耗时 ${result.stats.durationMs} ms · ${result.stats.seriesCount} 条序列 · ${result.stats.pointCount} 个数据点${lastRunAt ? ` · ${fmtClock(lastRunAt / 1000)} 执行` : ''}`
    : ''

  const tableRows = (result?.series || []).map((s: PromSeries, i: number) => ({
    key: i,
    element: formatMetric(s.metric),
    value: s.points[0]?.v ?? '',
  }))

  const historyContent = (
    <div className="query-history">
      <div className="query-history-head">
        <span>最近查询（最多 30 条）</span>
        {history.length > 0 && (
          <Button type="link" size="small" icon={<ClearOutlined />} onClick={clearHistory} style={{ padding: 0 }}>
            清空
          </Button>
        )}
      </div>
      {history.length === 0 ? (
        <div className="query-history-empty">暂无查询历史</div>
      ) : (
        <div className="query-history-list">
          {history.map((h, i) => (
            <div className="query-history-item" key={i} onClick={() => applyHistory(h)} data-history-expr={h.expr}>
              <div className="query-history-expr mono">{h.expr}</div>
              <div className="query-history-meta">
                <Tag style={{ margin: 0 }}>{h.tab === 'graph' ? '图表' : '表格'}</Tag>
                <span>{fmtDateTime(h.ts / 1000)}</span>
              </div>
            </div>
          ))}
        </div>
      )}
    </div>
  )

  return (
    <div className="query-layout">
      <div className="query-main">
        {/* 查询编辑卡 */}
        <div className="page-card query-editor-card">
          <div className="query-editor-head">
            <span className="query-editor-label">
              <CodeOutlined /> PromQL 表达式
              <span className="query-editor-ds">{ds.name}</span>
            </span>
            <Space size={8}>
              <Checkbox
                className="query-ac-toggle"
                checked={autoComplete}
                onChange={(e) => {
                  const on = e.target.checked
                  setAutoComplete(on)
                  if (!on) closeAc()
                  try {
                    localStorage.setItem(AC_KEY, on ? '1' : '0')
                  } catch {
                    /* ignore */
                  }
                }}
                title="输入指标名 / 标签名 / 标签值时弹出候选：↑↓ 选择，Tab/Enter 补全，Esc 关闭，Ctrl+Space 手动触发；同时自动闭合括号与引号（圆括号 / 方括号 / 花括号 / 双引号 / 单引号 / 反引号），输入右括号可跳过已有闭合符"
              >
                启用自动补全
              </Checkbox>
              <Dropdown
                menu={{
                  items: EXAMPLES.map((ex, i) => ({ key: String(i), label: ex.label })),
                  onClick: ({ key }) => runExample(EXAMPLES[Number(key)]),
                }}
              >
                <Button size="small" icon={<ThunderboltOutlined />}>
                  示例查询
                </Button>
              </Dropdown>
              <Popover content={historyContent} trigger="click" placement="bottomRight" open={histOpen} onOpenChange={setHistOpen}>
                <Button size="small" icon={<HistoryOutlined />}>
                  历史{history.length > 0 ? ` (${history.length})` : ''}
                </Button>
              </Popover>
            </Space>
          </div>
          <div className="prom-input-wrap">
            <Input.TextArea
              ref={taRef}
              className="query-input mono"
              value={expr}
              onChange={(e) => {
                setExpr(e.target.value)
                updateAc(false, e.target as HTMLTextAreaElement)
              }}
              placeholder="输入 PromQL 表达式，例如 up 或 rate(http_requests_total[5m])；按 Enter 执行，Shift+Enter 换行"
              autoSize={{ minRows: 2, maxRows: 6 }}
              spellCheck={false}
              aria-label="PromQL 表达式"
              aria-autocomplete="list"
              aria-expanded={ac.open}
              onKeyDown={(e) => {
                if ((e.nativeEvent as any).isComposing) return
                const k = e.key
                const el = taRef.current?.resizableTextArea?.textArea as HTMLTextAreaElement | undefined

                // ---------- 括号 / 引号自动闭合（与「启用自动补全」开关一起生效） ----------
                if (autoComplete && el && !e.ctrlKey && !e.metaKey && !e.altKey) {
                  const ss = el.selectionStart ?? 0
                  const se = el.selectionEnd ?? 0
                  const val = el.value
                  if (OPENERS.has(k)) {
                    const isQuote = k === '"' || k === "'" || k === '`'
                    const ctxNow = completionContext(val, ss)
                    if (isQuote) {
                      // 光标已在相同的引号前：跳过已有引号，而不是再插一对
                      if (ss === se && val[ss] === k) {
                        e.preventDefault()
                        const caret = ss + 1
                        el.setSelectionRange(caret, caret)
                        computeAndSetAc(val, caret)
                        return
                      }
                      // 在字符串内输入引号：按普通字符处理（闭合字符串）
                      if (ctxNow.inString) return
                    } else if (ctxNow.inString) {
                      // 字符串 / 正则内不自动闭合括号（如正则量词 {2}）
                      return
                    }
                    const close = PAIR_MAP[k]
                    e.preventDefault()
                    const sel = val.slice(ss, se)
                    const next = val.slice(0, ss) + k + sel + close + val.slice(se)
                    setExpr(next)
                    if (sel) {
                      // 包裹选区并保持内部文本选中
                      setAc({ ...EMPTY_AC })
                      requestAnimationFrame(() => {
                        el.focus()
                        el.setSelectionRange(ss + 1, ss + 1 + sel.length)
                      })
                    } else {
                      const caret = ss + 1
                      computeAndSetAc(next, caret)
                      requestAnimationFrame(() => {
                        el.focus()
                        el.setSelectionRange(caret, caret)
                      })
                    }
                    return
                  }
                  // 输入右括号 / 引号时，若光标后面已是同一个闭合符则直接跳过（type-over）
                  if (CLOSERS.has(k) && ss === se && val[ss] === k) {
                    e.preventDefault()
                    const caret = ss + 1
                    el.setSelectionRange(caret, caret)
                    computeAndSetAc(val, caret)
                    return
                  }
                  // 空括号/空引号中间按 Backspace：成对删除
                  if (k === 'Backspace' && ss === se && ss > 0) {
                    const prevCh = val[ss - 1]
                    const nextCh = val[ss] ?? ''
                    if (PAIR_MAP[prevCh] && PAIR_MAP[prevCh] === nextCh) {
                      e.preventDefault()
                      const next = val.slice(0, ss - 1) + val.slice(ss + 1)
                      const caret = ss - 1
                      setExpr(next)
                      computeAndSetAc(next, caret)
                      requestAnimationFrame(() => {
                        el.focus()
                        el.setSelectionRange(caret, caret)
                      })
                      return
                    }
                  }
                }

                if (e.ctrlKey && (e.code === 'Space' || k === ' ')) {
                  e.preventDefault()
                  updateAc(true)
                  return
                }
                if (ac.open && (ac.items.length > 0 || ac.loading)) {
                  if (k === 'Escape') {
                    e.preventDefault()
                    closeAc()
                    return
                  }
                  if (!ac.items.length) {
                    // 标签值加载中：Enter 不执行查询也不插入换行，等待候选返回
                    if (k === 'Enter' && !e.shiftKey) e.preventDefault()
                    return
                  }
                  if (k === 'ArrowDown') {
                    e.preventDefault()
                    moveAc(1)
                    return
                  }
                  if (k === 'ArrowUp') {
                    e.preventDefault()
                    moveAc(-1)
                    return
                  }
                  if (k === 'Tab') {
                    e.preventDefault()
                    acceptAc(ac.index)
                    return
                  }
                  if (k === 'Enter' && e.shiftKey) {
                    closeAc()
                    return
                  }
                  if (k === 'Enter') {
                    e.preventDefault()
                    // 已用方向键/悬停选中某项，或当前还不是完整指标名（仍在输入前缀）时，Enter 补全候选；
                    // 已经是完整指标名且未选择候选项时保持原有「Enter 执行查询」习惯
                    const exact =
                      ac.kind === 'labelValue' && !ac.quoted
                        ? false
                        : ac.items.some((it) => it.name === ac.query)
                    if (ac.navigated || !exact) {
                      acceptAc(ac.index)
                      return
                    }
                    closeAc()
                    execute()
                    return
                  }
                }
                if (k === 'Enter' && !e.shiftKey) {
                  e.preventDefault()
                  execute()
                }
              }}
              onKeyUp={(e) => {
                if (e.key === 'ArrowLeft' || e.key === 'ArrowRight' || e.key === 'Home' || e.key === 'End') updateAc()
              }}
              onClick={(e) => updateAc(false, e.target as HTMLTextAreaElement)}
              onBlur={() => closeAc()}
            />
            {ac.open && (ac.loading || ac.items.length > 0) && (
              <div className="prom-ac-panel" data-kind={ac.kind} data-label={ac.labelName || undefined} ref={acPanelRef} role="listbox" aria-label="补全候选">
                {ac.loading && ac.items.length === 0 ? (
                  <div className="prom-ac-loading">
                    <Spin size="small" /> 正在加载标签值…
                  </div>
                ) : (
                  <>
                    <div className="prom-ac-list">
                      {ac.items.map((it, i) => {
                        const md = meta[it.name]?.[0]
                        const mtype = (md?.type || '').toLowerCase()
                        const isVal = ac.kind === 'labelValue'
                        const tip =
                          ac.kind === 'metric'
                            ? md?.help
                              ? `${it.name}\n${md.help}`
                              : it.name
                            : isVal
                              ? `标签值：${it.name}${ac.labelName ? `（${ac.labelName}）` : ''}`
                              : `标签名：${it.name}`
                        return (
                          <div
                            key={it.name}
                            className={`prom-ac-item${i === ac.index ? ' active' : ''}`}
                            data-metric={it.name}
                            data-idx={i}
                            role="option"
                            aria-selected={i === ac.index}
                            title={tip}
                            onMouseDown={(e) => e.preventDefault()}
                            onMouseEnter={() => {
                              if (ac.index !== i) setAc((prev) => (prev.open ? { ...prev, index: i } : prev))
                            }}
                            onClick={() => acceptAc(i)}
                          >
                            {isVal ? <TagIcon /> : <CubeIcon />}
                            <span className="prom-ac-name mono">
                              <HighlightedName name={it.name} indices={it.indices} />
                            </span>
                            {ac.kind === 'metric' && mtype && mtype !== 'unknown' && (
                              <span className={`explorer-mtype mt-${mtype} prom-ac-type`}>{mtype}</span>
                            )}
                          </div>
                        )
                      })}
                    </div>
                    {ac.total > ac.items.length && (
                      <div className="prom-ac-more">
                        匹配 {ac.total} 个，仅显示前 {ac.items.length} 个，继续输入缩小范围
                      </div>
                    )}
                  </>
                )}
              </div>
            )}
          </div>
          <div className="query-controls">
            <div className="query-ctl">
              <span className="query-ctl-label">时间范围</span>
              <Select
                style={{ width: 132 }}
                value={rangeKey}
                onChange={onRangeChange}
                options={[...QUICK_RANGES.map((r) => ({ value: r.value, label: r.label })), { value: 'custom', label: '自定义范围' }]}
                aria-label="时间范围"
              />
            </div>
            {rangeKey === 'custom' && (
              <DatePicker.RangePicker
                showTime
                allowClear={false}
                value={customRange as any}
                onChange={onCustomRangeChange}
                style={{ width: 340 }}
              />
            )}
            <div className="query-ctl">
              <span className="query-ctl-label">步长</span>
              <Tooltip title="留空自动计算；可填 15s / 1m / 5m 或纯数字（秒）">
                <Input
                  style={{ width: 104 }}
                  value={stepInput}
                  onChange={(e) => setStepInput(e.target.value)}
                  placeholder="自动"
                  aria-label="步长"
                />
              </Tooltip>
            </div>
            <div className="query-ctl">
              <span className="query-ctl-label">自动刷新</span>
              <Select style={{ width: 104 }} value={refreshSec} onChange={setRefreshSec} options={REFRESH_OPTIONS} aria-label="自动刷新" />
            </div>
            <div className="query-ctl-right">
              <Button type="primary" icon={<SearchOutlined />} loading={loading} onClick={() => execute()}>
                查询
              </Button>
            </div>
          </div>
        </div>

        {/* 结果卡 */}
        <div className="page-card query-result-card">
          <div className="query-result-header">
            <Tabs
              activeKey={tab}
              onChange={onTabChange}
              className="query-tabs"
              items={[
                {
                  key: 'graph',
                  label: (
                    <span>
                      <LineChartOutlined /> 图表
                    </span>
                  ),
                },
                {
                  key: 'table',
                  label: (
                    <span>
                      <TableOutlined /> 表格
                    </span>
                  ),
                },
              ]}
            />
            <Space size={10} wrap className="query-result-extra">
              {zoom && ranTab === 'graph' && (
                <Tag
                  color="blue"
                  closable
                  onClose={(e) => {
                    e.preventDefault()
                    onResetZoom()
                  }}
                  style={{ margin: 0 }}
                >
                  已缩放 {fmtClock(ranBounds?.start || 0, true)} ~ {fmtClock(ranBounds?.end || 0, true)}
                </Tag>
              )}
              {statsText && (
                <span className="query-stats" data-testid="query-stats">
                  {statsText}
                </span>
              )}
              <Tooltip title="导出当前结果为 CSV">
                <Button
                  size="small"
                  icon={<DownloadOutlined />}
                  disabled={!result || !result.series.length}
                  onClick={exportCsv}
                  aria-label="导出 CSV"
                >
                  导出
                </Button>
              </Tooltip>
            </Space>
          </div>

          {result?.warnings?.map((w, i) => (
            <Alert key={i} type="warning" showIcon message={w} style={{ marginBottom: 8 }} />
          ))}
          {error && <Alert type="error" showIcon message="查询失败" description={<span className="mono query-error-msg">{error}</span>} style={{ marginBottom: 8 }} />}

          {loading && !result ? (
            <div className="query-spin">
              <Spin tip="查询中…">
                <div style={{ width: 160, height: 80 }} />
              </Spin>
            </div>
          ) : !result ? (
            !error && (
              <div className="query-initial">
                <LineChartOutlined style={{ fontSize: 34, color: '#c9cdd4' }} />
                <div className="query-initial-title">输入 PromQL 表达式开始查询</div>
                <div className="query-initial-sub">
                  「图表」按时间范围执行区间查询并绘图，「表格」在结束时间执行瞬时查询；按 Enter 执行，Shift+Enter 换行
                </div>
                <div className="query-examples">
                  {EXAMPLES.slice(0, 6).map((ex) => (
                    <Tag key={ex.label} className="query-example-chip" onClick={() => runExample(ex)}>
                      {ex.label}
                    </Tag>
                  ))}
                </div>
              </div>
            )
          ) : ranTab === 'graph' ? (
            <TimeSeriesChart
              series={result.series}
              start={ranBounds?.start ?? 0}
              end={ranBounds?.end ?? 1}
              zoomed={!!zoom}
              onZoom={onZoom}
              onResetZoom={onResetZoom}
            />
          ) : (
            <Table
              rowKey="key"
              size="small"
              columns={[
                { title: '序列', dataIndex: 'element', key: 'element', render: (v: string) => <span className="mono query-series-name">{v}</span> },
                {
                  title: '值',
                  dataIndex: 'value',
                  key: 'value',
                  width: 220,
                  align: 'right' as const,
                  sorter: (a: any, b: any) => Number(a.value) - Number(b.value),
                  render: (v: string) => (
                    <Tooltip title={v}>
                      <span className="mono query-series-val">{fmtVal(v)}</span>
                    </Tooltip>
                  ),
                },
              ]}
              dataSource={tableRows}
              pagination={tableRows.length > 20 ? { pageSize: 20, showSizeChanger: true, showTotal: (t) => `共 ${t} 条序列` } : false}
              locale={{ emptyText: '查询成功，但返回结果为空' }}
              scroll={{ x: 600, y: 420 }}
            />
          )}
        </div>
      </div>

      {/* 指标浏览器 */}
      <aside className="page-card query-explorer">
        <div className="explorer-head">
          <div className="explorer-title">
            指标浏览器 <span className="explorer-count">{metrics.length}</span>
          </div>
          <Tooltip title="重新加载指标列表">
            <Button size="small" type="text" icon={<ReloadOutlined />} loading={explorerLoading} onClick={() => loadExplorer()} aria-label="刷新指标列表" />
          </Tooltip>
        </div>
        <Input
          allowClear
          prefix={<SearchOutlined style={{ color: '#86909c' }} />}
          placeholder="搜索指标名…"
          value={metricKw}
          onChange={(e) => setMetricKw(e.target.value)}
          style={{ marginBottom: 8 }}
          aria-label="搜索指标"
        />
        <div className="explorer-list">
          {explorerLoading && !metrics.length ? (
            <div className="explorer-empty">
              <Spin size="small" />
            </div>
          ) : explorerErr ? (
            <div className="explorer-empty explorer-err">{explorerErr}</div>
          ) : explorer.total === 0 ? (
            <div className="explorer-empty">{metrics.length ? '没有匹配的指标' : '暂无指标'}</div>
          ) : (
            <>
              {explorer.list.map((m) => {
                const md = meta[m]?.[0]
                const type = (md?.type || '').toLowerCase()
                return (
                  <div
                    key={m}
                    className="explorer-item"
                    onClick={() => insertMetric(m)}
                    title={md?.help ? `${m}\n${md.help}` : m}
                    data-metric={m}
                  >
                    <div className="explorer-item-top">
                      <span className="explorer-metric mono">{m}</span>
                      {type && type !== 'unknown' && <span className={`explorer-mtype mt-${type}`}>{type}</span>}
                    </div>
                    {md?.help && <div className="explorer-help">{md.help}</div>}
                  </div>
                )
              })}
              {explorer.total > explorer.list.length && (
                <div className="explorer-more">匹配 {explorer.total} 个，仅显示前 300 个，请输入关键字缩小范围</div>
              )}
            </>
          )}
        </div>
        <div className="explorer-tip">点击指标名插入到表达式光标处</div>
      </aside>
    </div>
  )
}
