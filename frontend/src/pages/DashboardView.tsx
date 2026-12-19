import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useNavigate, useParams, useSearchParams } from 'react-router-dom'
import { Alert, Button, DatePicker, Empty, Modal, Select, Spin, Tag, Tooltip, message } from 'antd'
import { ArrowLeftOutlined, CaretDownOutlined, CaretRightOutlined, DownloadOutlined, ReloadOutlined } from '@ant-design/icons'
import dayjs from 'dayjs'
import { dashboardApi, datasourceApi, promApi, type DashboardDetail, type DataSource } from '../api'
import {
  ALL_VALUE,
  applyVarRegex,
  buildBuiltins,
  buildLayout,
  compactLayout,
  customVarOptions,
  isVarVisible,
  parseVarQuery,
  panelKind,
  queryResultText,
  resolveVarDatasource,
  resolveVarState,
  sanitizeVarSelection,
  substituteVars,
  varLabel,
  varQueryText,
  type GfDashboard,
  type GfVar,
  type LayoutItem,
  type VarOption,
  type VarState,
} from '../grafanaCompat'
import PanelRenderer, { type PanelCtx } from '../components/dash/PanelRenderer'

const RANGE_OPTS = [
  { value: '15m', label: '最近 15 分钟', sec: 900 },
  { value: '30m', label: '最近 30 分钟', sec: 1800 },
  { value: '1h', label: '最近 1 小时', sec: 3600 },
  { value: '6h', label: '最近 6 小时', sec: 21600 },
  { value: '24h', label: '最近 24 小时', sec: 86400 },
  { value: '7d', label: '最近 7 天', sec: 604800 },
  { value: 'custom', label: '自定义时间范围', sec: 0 },
]
const REFRESH_OPTS = [
  { value: '', label: '不自动刷新' },
  { value: '30s', label: '30 秒' },
  { value: '1m', label: '1 分钟' },
  { value: '5m', label: '5 分钟' },
]

function rangeSecOf(key: string): number {
  return RANGE_OPTS.find((o) => o.value === key)?.sec || 3600
}

function refreshMsOf(v: string): number {
  const m = v.match(/^(\d+)(s|m)$/)
  if (!m) return 0
  return Number(m[1]) * (m[2] === 'm' ? 60000 : 1000)
}

/** 把 Grafana 看板的 time.from（now-6h 等）映射到预设范围 */
function gfRangeKey(from?: string): string {
  const m = (from || '').match(/^now-(\d+)([smhd])$/)
  if (!m) return ''
  const n = Number(m[1])
  const unit = m[2]
  const sec = n * (unit === 's' ? 1 : unit === 'm' ? 60 : unit === 'h' ? 3600 : 86400)
  return RANGE_OPTS.find((o) => o.sec === sec)?.value || ''
}

/** 拉取模板变量选项：query 变量支持 label_values(...) / metrics(regex) / query_result(promql) */
async function fetchVarOptions(v: GfVar, dsId: string, states: Record<string, VarState>, builtins: Record<string, string>): Promise<VarOption[]> {
  const type = (v.type || 'query').toLowerCase()
  if (type === 'custom') return customVarOptions(v)
  if (type === 'interval') {
    const raw = varQueryText(v) || String(v.current?.value ?? '')
    const items = raw.split(',').map((x) => x.trim()).filter(Boolean)
    return Array.from(new Set(items)).map((x) => ({ text: x, value: x }))
  }
  if (type === 'constant' || type === 'textbox') {
    const t = varQueryText(v) || String(v.current?.value ?? '')
    return t !== '' ? [{ text: t, value: t }] : []
  }
  if (type !== 'query' || !dsId) return []
  const q = substituteVars(varQueryText(v), states, builtins)
  const parsed = parseVarQuery(q)
  let vals: string[] = []
  try {
    if (parsed.kind === 'label_values') {
      vals = await promApi.labelValues(dsId, parsed.label, parsed.metric ? [parsed.metric] : undefined)
    } else if (parsed.kind === 'metrics') {
      const all = await promApi.metrics(dsId)
      if (parsed.regex) {
        const re = new RegExp(`^(?:${parsed.regex})$`)
        vals = all.filter((x) => re.test(x))
      } else vals = all
    } else if (parsed.kind === 'query_result') {
      // query_result(...)：跑一次瞬时查询，按 Grafana 的文本格式取出值，再由变量 regex 提纯
      const r = await promApi.query(dsId, parsed.expr)
      vals = queryResultText(r.resultType, r.series || [])
    } else if (parsed.kind === 'promql') {
      // 其余原生 PromQL 变量暂不支持，返回空选项
      vals = []
    }
  } catch {
    vals = []
  }
  vals = applyVarRegex(vals, v.regex)
  vals = Array.from(new Set(vals)).sort(
    (a, b) => a.localeCompare(b, 'en', { sensitivity: 'base' }) || (a < b ? -1 : a > b ? 1 : 0),
  )
  return vals.map((s) => ({ text: s, value: s }))
}

export default function DashboardView() {
  const { id = '' } = useParams()
  const nav = useNavigate()
  const [, setSp] = useSearchParams()

  const [dash, setDash] = useState<DashboardDetail | null>(null)
  const [dsList, setDsList] = useState<DataSource[]>([])
  const [dsReady, setDsReady] = useState(false)
  const [loadErr, setLoadErr] = useState('')
  const [loading, setLoading] = useState(true)

  const [rangeKey, setRangeKey] = useState(() => new URLSearchParams(window.location.search).get('range') || '')
  const [customRange, setCustomRange] = useState<[number, number] | null>(() => {
    const usp = new URLSearchParams(window.location.search)
    const f = Number(usp.get('from'))
    const t = Number(usp.get('to'))
    return usp.get('range') === 'custom' && Number.isFinite(f) && Number.isFinite(t) && f > 0 && t > f ? [f, t] : null
  })
  const [refresh, setRefresh] = useState(() => {
    const v = localStorage.getItem('opshub_dash_refresh')
    return v === null ? '30s' : v
  })
  const [nowSec, setNowSec] = useState(() => Math.floor(Date.now() / 1000))
  const [tick, setTick] = useState(0)

  const [varOptions, setVarOptions] = useState<Record<string, VarOption[]>>({})
  const [varSel, setVarSel] = useState<Record<string, string[]>>({})
  const [varStates, setVarStates] = useState<Record<string, VarState>>({})
  const [varLoading, setVarLoading] = useState<Record<string, boolean>>({})
  const [varsReady, setVarsReady] = useState(false)
  const varSeq = useRef(0)
  const rangeKeyRef = useRef(rangeKey)
  rangeKeyRef.current = rangeKey
  const customRangeRef = useRef(customRange)
  customRangeRef.current = customRange

  const [gridWidth, setGridWidth] = useState(0)
  const gridRef = useRef<HTMLDivElement>(null)
  const [collapsed, setCollapsed] = useState<Set<string>>(new Set())
  const [zoomItem, setZoomItem] = useState<LayoutItem | null>(null)

  /* ---------- 载入看板与数据源列表 ---------- */
  useEffect(() => {
    let alive = true
    setLoading(true)
    setLoadErr('')
    setDash(null)
    setDsList([])
    setDsReady(false)
    setVarsReady(false)
    setVarOptions({})
    setVarSel({})
    setVarStates({})
    setCollapsed(new Set())
    setZoomItem(null)
    varSeq.current++
    Promise.all([dashboardApi.get(id), datasourceApi.list()])
      .then(([d, ds]) => {
        if (!alive) return
        setDash(d)
        setDsList((ds || []).filter(source => source.type === 'prometheus'))
        setDsReady(true)
      })
      .catch((e: any) => {
        if (alive) setLoadErr(e?.message || '加载看板失败')
      })
      .finally(() => {
        if (alive) setLoading(false)
      })
    return () => {
      alive = false
    }
  }, [id])

  const parsed = useMemo<GfDashboard | null>(() => (dash ? (dash.data as GfDashboard) : null), [dash])
  const layout = useMemo(() => (parsed ? buildLayout(parsed) : null), [parsed])
  const vars = useMemo<GfVar[]>(
    () => ((parsed?.templating?.list || []).filter((v) => v && typeof v === 'object' && v.name && (v.type || '').toLowerCase() !== 'adhoc') as GfVar[]),
    [parsed],
  )

  // 折叠状态默认按看板的 row.collapsed 初始化
  useEffect(() => {
    if (!layout) return
    setCollapsed(new Set(layout.rows.filter((r) => r.collapsed).map((r) => r.id)))
  }, [layout])

  /* ---------- 变量初始化（顺序拉取，支持级联） ---------- */
  useEffect(() => {
    if (!dash || !parsed || !dsReady) return
    const seq = ++varSeq.current
    setVarsReady(false)
    const rk = rangeKeyRef.current || gfRangeKey(parsed.time?.from) || '6h'
    if (!rangeKeyRef.current) setRangeKey(rk)
    const cr = customRangeRef.current
    const rsec = rk === 'custom' && cr ? cr[1] - cr[0] : rangeSecOf(rk)
    const nowT = Math.floor(Date.now() / 1000)
    const builtins = buildBuiltins(nowT - rsec, nowT, 1000)
    const dashDsId = dash.datasourceId || ''
    const usp = new URLSearchParams(window.location.search)

    if (!vars.length) {
      setVarOptions({})
      setVarSel({})
      setVarStates({})
      setVarLoading({})
      setVarsReady(true)
      setTick((t) => t + 1)
      return
    }
    ;(async () => {
      let statesNow: Record<string, VarState> = {}
      const opts: Record<string, VarOption[]> = {}
      const sels: Record<string, string[]> = {}
      for (const v of vars) {
        const kind = (v.type || 'query').toLowerCase()
        let options: VarOption[]
        if (kind === 'datasource') options = dsList.map((d) => ({ text: d.name, value: d.id }))
        else options = await fetchVarOptions(v, resolveVarDatasource(parsed, v, dsList, dashDsId, statesNow), statesNow, builtins)
        if (seq !== varSeq.current) return
        const urlSel = usp.getAll('var-' + v.name)
        const chosen = sanitizeVarSelection(v, options, urlSel.length ? urlSel : undefined, true)
        opts[v.name] = options
        sels[v.name] = chosen
        statesNow = { ...statesNow, [v.name]: resolveVarState(v, options, chosen) }
      }
      if (seq !== varSeq.current) return
      setVarOptions(opts)
      setVarSel(sels)
      setVarStates(statesNow)
      setVarLoading({})
      setVarsReady(true)
      setTick((t) => t + 1)
    })()
  }, [dash, parsed, dsReady, dsList, vars])

  /* ---------- 变量选择变化：更新当前变量 + 级联重算后续变量 ---------- */
  const onVarChange = (name: string, rawValues: string[]) => {
    if (!parsed || !dash) return
    const idx = vars.findIndex((v) => v.name === name)
    if (idx < 0) return
    const v = vars[idx]
    // All 与具体值互斥：从 All 勾选具体值 → 丢掉 All；勾选 All → 只保留 All；清空 → 回到 All
    let values = rawValues.slice()
    const prevVals = varSel[name] || []
    const allowAll = !!v.includeAll
    if (allowAll && values.includes(ALL_VALUE)) {
      if (prevVals.includes(ALL_VALUE) && values.length > 1) values = values.filter((x) => x !== ALL_VALUE)
      else if (!prevVals.includes(ALL_VALUE)) values = [ALL_VALUE]
    }
    if (!values.length && allowAll) values = [ALL_VALUE]
    if (!v.multi && values.length > 1) values = [values[0]]
    const seq = ++varSeq.current
    const curSel = { ...varSel, [name]: values }
    setVarSel(curSel)
    syncVarUrl(name, values)
    const next: Record<string, boolean> = {}
    for (let i = idx + 1; i < vars.length; i++) next[vars[i].name] = true
    setVarLoading(next)

    ;(async () => {
      let statesNow: Record<string, VarState> = {
        ...varStates,
        [name]: resolveVarState(v, varOptions[name] || [], values),
      }
      const opts = { ...varOptions }
      const sels = { ...curSel }
      const rk = rangeKeyRef.current || '6h'
      const cr = customRangeRef.current
      const rsec = rk === 'custom' && cr ? cr[1] - cr[0] : rangeSecOf(rk)
      const nowT = Math.floor(Date.now() / 1000)
      const builtins = buildBuiltins(nowT - rsec, nowT, 1000)
      const dashDsId = dash.datasourceId || ''
      for (let i = idx + 1; i < vars.length; i++) {
        const nv = vars[i]
        const kind = (nv.type || 'query').toLowerCase()
        let options: VarOption[]
        if (kind === 'datasource') options = dsList.map((d) => ({ text: d.name, value: d.id }))
        else options = await fetchVarOptions(nv, resolveVarDatasource(parsed, nv, dsList, dashDsId, statesNow), statesNow, builtins)
        if (seq !== varSeq.current) return
        const chosen = sanitizeVarSelection(nv, options, sels[nv.name], true)
        opts[nv.name] = options
        sels[nv.name] = chosen
        statesNow = { ...statesNow, [nv.name]: resolveVarState(nv, options, chosen) }
      }
      if (seq !== varSeq.current) return
      setVarOptions(opts)
      setVarSel(sels)
      setVarStates(statesNow)
      setVarLoading({})
      setTick((t) => t + 1)
    })().catch(() => setVarLoading({}))
  }

  // URL 同步 var-xxx（支持多值：重复参数）
  const syncVarUrl = (name: string, values: string[]) => {
    setSp((prev) => {
      const n = new URLSearchParams(prev)
      n.delete('var-' + name)
      values.forEach((v) => n.append('var-' + name, v))
      return n
    }, { replace: true })
  }

  /* ---------- 时间范围 / 自动刷新 ---------- */
  const customActive = rangeKey === 'custom' && !!customRange
  const startSec = customActive && customRange ? customRange[0] : nowSec - rangeSecOf(rangeKey && rangeKey !== 'custom' ? rangeKey : '6h')
  const endSec = customActive && customRange ? customRange[1] : nowSec

  const refreshAll = useCallback(() => {
    if (rangeKeyRef.current !== 'custom') setNowSec(Math.floor(Date.now() / 1000))
    setTick((t) => t + 1)
  }, [])

  const refreshMs = refreshMsOf(refresh)
  useEffect(() => {
    if (!refreshMs || customActive) return
    const t = window.setInterval(() => {
      if (document.hidden) return
      setNowSec(Math.floor(Date.now() / 1000))
      setTick((n) => n + 1)
    }, refreshMs)
    return () => window.clearInterval(t)
  }, [refreshMs, customActive])

  const onRangeChange = (val: string) => {
    const now = Math.floor(Date.now() / 1000)
    const patch: Record<string, string | null> = { range: val, from: null, to: null }
    if (val === 'custom') {
      let cr = customRange
      if (!cr) {
        cr = [now - 3600, now]
        setCustomRange(cr)
      }
      patch.from = String(cr[0])
      patch.to = String(cr[1])
    } else {
      localStorage.setItem('opshub_dash_range', val)
    }
    setSp((prev) => {
      const n = new URLSearchParams(prev)
      for (const [k, v] of Object.entries(patch)) {
        if (v === null) n.delete(k)
        else n.set(k, v)
      }
      return n
    }, { replace: true })
    setRangeKey(val)
    if (val !== 'custom') setNowSec(now)
    setTick((t) => t + 1)
  }

  const onCustomRange = (vals: any) => {
    if (!vals || !vals[0] || !vals[1]) return
    const cr: [number, number] = [vals[0].unix(), vals[1].unix()]
    setCustomRange(cr)
    setRangeKey('custom')
    setSp((prev) => {
      const n = new URLSearchParams(prev)
      n.set('range', 'custom')
      n.set('from', String(cr[0]))
      n.set('to', String(cr[1]))
      return n
    }, { replace: true })
    setTick((t) => t + 1)
  }

  const changeRefresh = (v: string) => {
    setRefresh(v)
  }
  useEffect(() => {
    localStorage.setItem('opshub_dash_refresh', refresh)
  }, [refresh])

  /* ---------- 网格宽度测量 ---------- */
  const ready = !!parsed && !!layout && dsReady && (!vars.length || varsReady) && !!rangeKey
  useEffect(() => {
    const el = gridRef.current
    if (!el) return
    const upd = () => setGridWidth(Math.max(320, Math.floor(el.clientWidth)))
    upd()
    const ro = new ResizeObserver(upd)
    ro.observe(el)
    return () => ro.disconnect()
  }, [ready])

  /* ---------- 面板上下文 ---------- */
  const dsLite = useMemo(() => dsList.map((d) => ({ id: d.id, name: d.name, type: d.type, isDefault: d.isDefault })), [dsList])
  const ctx = useMemo<PanelCtx>(() => {
    return {
      dash: parsed || {},
      dsList: dsLite,
      dashboardDsId: dash?.datasourceId || '',
      states: varStates,
      tick,
      startSec,
      endSec,
      gridWidth,
    }
  }, [parsed, dsLite, dash?.datasourceId, varStates, tick, startSec, endSec, gridWidth])

  const visibleItems = useMemo(() => {
    if (!layout) return []
    return collapsed.size ? compactLayout(layout.items, collapsed) : layout.items
  }, [layout, collapsed])

  const toggleRow = (rowId: string) => {
    setCollapsed((prev) => {
      const n = new Set(prev)
      if (n.has(rowId)) n.delete(rowId)
      else n.add(rowId)
      return n
    })
  }

  const changeDashDs = async (val: string) => {
    if (!dash) return
    try {
      const updated = await dashboardApi.update(dash.id, { datasourceId: val || '' })
      setDash(updated)
      message.success('已更新看板的默认数据源')
    } catch {
      /* 已提示 */
    }
  }

  const doExport = async () => {
    if (!dash) return
    try {
      const blob = await dashboardApi.exportRaw(dash.id)
      const url = URL.createObjectURL(blob instanceof Blob ? blob : new Blob([JSON.stringify(blob)], { type: 'application/json' }))
      const a = document.createElement('a')
      a.href = url
      a.download = `${dash.uid || 'dashboard'}.json`
      document.body.appendChild(a)
      a.click()
      a.remove()
      window.setTimeout(() => URL.revokeObjectURL(url), 1500)
    } catch (e: any) {
      message.error(e?.message || '导出失败')
    }
  }

  const visibleVars = vars.filter(isVarVisible)

  /* ---------- 渲染 ---------- */
  return (
    <div className="dash-page">
      <div className="dash-head">
        <div className="dash-head-left">
          <Button size="small" icon={<ArrowLeftOutlined />} onClick={() => nav('/dashboards')}>
            大盘列表
          </Button>
          <span className="dash-title" title={dash?.title || ''}>
            {dash?.title || '加载中…'}
          </span>
          {dash?.folder && <Tag className="dash-folder-tag">{dash.folder}</Tag>}
          {dash?.source === 'grafana' && <Tag color="blue">来自 Grafana</Tag>}
        </div>
        <div className="dash-head-right">
          <Tooltip title="该看板使用的数据源；「自动匹配」按面板 datasource 名称匹配，匹配不到回退全局默认数据源">
            <Select
              size="small"
              className="dash-ds-select"
              value={dash?.datasourceId || ''}
              options={[{ value: '', label: '数据源：自动匹配' }, ...dsList.map((d) => ({ value: d.id, label: '数据源：' + d.name }))]}
              onChange={changeDashDs}
              disabled={!dash}
              popupMatchSelectWidth={false}
            />
          </Tooltip>
          <Select
            size="small"
            className="dash-range-select"
            value={rangeKey || '6h'}
            options={RANGE_OPTS.map((o) => ({ value: o.value, label: o.label }))}
            onChange={onRangeChange}
          />
          {rangeKey === 'custom' && (
            <DatePicker.RangePicker
              size="small"
              showTime
              allowClear={false}
              value={customRange ? [dayjs.unix(customRange[0]), dayjs.unix(customRange[1])] : null}
              onChange={onCustomRange}
              style={{ width: 330 }}
            />
          )}
          <Select
            size="small"
            className="dash-refresh-select"
            value={refresh}
            options={REFRESH_OPTS}
            onChange={changeRefresh}
          />
          <Tooltip title="立即刷新">
            <Button size="small" icon={<ReloadOutlined />} onClick={refreshAll} aria-label="刷新看板" />
          </Tooltip>
          <Tooltip title="导出看板 JSON（Grafana 兼容，可再次导入）">
            <Button size="small" icon={<DownloadOutlined />} onClick={doExport} aria-label="导出看板" />
          </Tooltip>
        </div>
      </div>

      {ready && visibleVars.length > 0 && (
        <div className="dash-varbar">
          {visibleVars.map((v) => {
            const allAllowed = !!v.includeAll
            const opts = varOptions[v.name] || []
            const options = (allAllowed ? [{ text: 'All', value: ALL_VALUE }, ...opts] : opts).map((o) => ({ label: o.text, value: o.value }))
            const loadingFlag = !!varLoading[v.name] || (opts.length === 0 && varQueryText(v) !== '' && (v.type || 'query') === 'query')
            return (
              <div className="dash-var" key={v.name} data-var={v.name}>
                {v.hide !== 1 && <span className="dash-var-label">{varLabel(v)}</span>}
                {v.multi ? (
                  <Select
                    size="small"
                    mode="multiple"
                    className="dash-var-select"
                    value={varSel[v.name] || []}
                    options={options}
                    loading={loadingFlag}
                    allowClear={false}
                    showSearch
                    optionFilterProp="label"
                    maxTagCount={3}
                    popupMatchSelectWidth={false}
                    style={{ minWidth: 150, maxWidth: 320 }}
                    onChange={(vals) => onVarChange(v.name, vals as string[])}
                  />
                ) : (
                  <Select
                    size="small"
                    className="dash-var-select"
                    value={(varSel[v.name] || [])[0]}
                    options={options}
                    loading={loadingFlag}
                    showSearch
                    optionFilterProp="label"
                    popupMatchSelectWidth={false}
                    style={{ minWidth: 120, maxWidth: 260 }}
                    onChange={(val) => onVarChange(v.name, val === undefined || val === null ? [] : [String(val)])}
                  />
                )}
              </div>
            )
          })}
        </div>
      )}

      {loadErr ? (
        <Alert
          type="error"
          showIcon
          message="加载看板失败"
          description={loadErr}
          action={
            <Button size="small" onClick={() => nav('/dashboards')}>
              返回大盘列表
            </Button>
          }
        />
      ) : loading || !ready ? (
        <div className="dash-loading">
          <Spin />
          <span>加载看板…</span>
        </div>
      ) : layout && layout.items.length ? (
        <div className="dash-board">
          <div className="dash-grid" ref={gridRef} data-testid="dash-grid">
            {visibleItems.map((it) => {
              const kind = panelKind(it.panel)
              if (kind === 'row') {
                const rid = it.rowId || it.key
                const isCol = collapsed.has(rid)
                return (
                  <div
                    className={`dash-row${isCol ? ' collapsed' : ''}`}
                    key={it.key}
                    data-row-id={rid}
                    style={{ gridColumn: '1 / span 24', gridRow: `${it.pos.y + 1} / span 1` }}
                  >
                    <button type="button" className="dash-row-toggle" onClick={() => toggleRow(rid)} title={isCol ? '展开分组' : '折叠分组'}>
                      {isCol ? <CaretRightOutlined /> : <CaretDownOutlined />}
                      <span className="dash-row-title">{substituteVars(it.panel.title || '未命名分组', varStates, undefined, { allAsText: true })}</span>
                    </button>
                  </div>
                )
              }
              return <PanelRenderer key={it.key} item={it} ctx={ctx} onZoom={setZoomItem} />
            })}
          </div>
        </div>
      ) : (
        <div className="dash-empty">
          <Empty description="该看板没有面板" />
        </div>
      )}

      <Modal
        open={!!zoomItem}
        title={zoomItem?.panel.title || '面板'}
        width="92vw"
        style={{ top: 16, maxWidth: 1500 }}
        footer={null}
        onCancel={() => setZoomItem(null)}
        destroyOnHidden
        styles={{ body: { padding: 12 } }}
      >
        {zoomItem && <PanelRenderer item={zoomItem} ctx={ctx} zoomed />}
      </Modal>
    </div>
  )
}
