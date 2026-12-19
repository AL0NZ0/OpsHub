import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import type { PointerEvent as ReactPointerEvent } from 'react'
import { useNavigate } from 'react-router-dom'
import {
  Alert, AutoComplete, Button, Collapse, Drawer, Input, Modal, Popconfirm, Select, Spin, Tag, Tooltip,
} from 'antd'
import {
  AimOutlined, DeleteOutlined, EditOutlined, ExclamationCircleOutlined, FileTextOutlined, LinkOutlined, PlusOutlined,
  ReloadOutlined, SearchOutlined, ZoomInOutlined, ZoomOutOutlined,
} from '@ant-design/icons'
import { useClusterCtx } from '../../hooks'
import { topologyApi } from '../../api/topology'
import type {
  TopoDefEdge, TopoDefNode, TopoEdge, TopoMetricBinding, TopoNode, TopoSnapshot, TopoStatus, TopologyDoc, TopologyMeta,
} from '../../api/topology'
import { fmtTime } from '../../utils'
import PodLogDrawer from '../../components/PodLogDrawer'
import './topology.css'

const CARD_W = 224
const CARD_H = 118
const REFRESH_MS = 10000

const STATUS_LABEL: Record<TopoStatus, string> = { ok: '正常', degraded: '降级', bad: '异常', unknown: '未知' }
const STATUS_COLOR: Record<TopoStatus, string> = { ok: '#16a34a', degraded: '#d97706', bad: '#dc2626', unknown: '#94a3b8' }
const ROLE_OPTIONS = ['业务服务', '网关', '知识库', '数据库', '缓存', '消息队列', '实例', '存储', '外部依赖', '基础设施']
const RELATION_OPTIONS = ['调用', '依赖', '转发', '存储', '数据流', '写入']

/** 把毫秒差格式化成「3分钟」「2小时15分」「1天3时」这种紧凑时长。 */
function fmtDur(ms: number): string {
  const s = Math.floor(Math.max(0, ms) / 1000)
  if (s < 60) return `${s}秒`
  const m = Math.floor(s / 60)
  if (m < 60) return `${m}分钟`
  const h = Math.floor(m / 60)
  if (h < 24) return m % 60 ? `${h}小时${m % 60}分` : `${h}小时`
  const d = Math.floor(h / 24)
  return h % 24 ? `${d}天${h % 24}时` : `${d}天`
}

interface PositionedNode extends TopoNode {
  x: number
  y: number
}

interface EdgeView extends TopoEdge {
  d: string
  mx: number
  my: number
  status: TopoStatus
}

function randomNodeId(existing: Set<string>): string {
  for (;;) {
    const id = 'm-' + Math.random().toString(36).slice(2, 8)
    if (!existing.has(id)) return id
  }
}

/** 连线几何：左右相邻走水平贝塞尔，垂直相邻走竖直贝塞尔；返回路径与曲线中点（放关系标签）。 */
function edgeGeometry(s: PositionedNode, t: PositionedNode): { d: string; mx: number; my: number } {
  const scx = s.x + CARD_W / 2
  const scy = s.y + CARD_H / 2
  const tcx = t.x + CARD_W / 2
  const tcy = t.y + CARD_H / 2
  let sx: number, sy: number, tx: number, ty: number, c1x: number, c1y: number, c2x: number, c2y: number
  if (tcx > scx + 60 || tcx < scx - 60) {
    const right = tcx > scx
    sx = right ? s.x + CARD_W : s.x
    sy = scy
    tx = right ? t.x : t.x + CARD_W
    ty = tcy
    const dx = Math.max(48, Math.abs(tx - sx) * 0.45)
    c1x = right ? sx + dx : sx - dx
    c1y = sy
    c2x = right ? tx - dx : tx + dx
    c2y = ty
  } else {
    const down = tcy > scy
    sx = scx
    sy = down ? s.y + CARD_H : s.y
    tx = tcx
    ty = down ? t.y : t.y + CARD_H
    const dy = Math.max(48, Math.abs(ty - sy) * 0.45)
    c1x = sx
    c1y = down ? sy + dy : sy - dy
    c2x = tx
    c2y = down ? ty - dy : ty + dy
  }
  const d = `M ${sx} ${sy} C ${c1x} ${c1y}, ${c2x} ${c2y}, ${tx} ${ty}`
  const mx = 0.125 * sx + 0.375 * c1x + 0.375 * c2x + 0.125 * tx
  const my = 0.125 * sy + 0.375 * c1y + 0.375 * c2y + 0.125 * ty
  return { d, mx, my }
}

// ---------- 新增 / 编辑手工节点表单 ----------

interface NodeFormValues {
  name: string
  role: string
  note: string
  metric?: TopoMetricBinding
}

function NodeFormModal({ open, mode, initial, dataSources, onCancel, onSubmit }: {
  open: boolean
  mode: 'create' | 'edit'
  initial?: TopoDefNode
  dataSources: TopologyMeta['dataSources']
  onCancel: () => void
  onSubmit: (values: NodeFormValues) => void
}) {
  const [name, setName] = useState('')
  const [role, setRole] = useState('业务服务')
  const [note, setNote] = useState('')
  const [dsId, setDsId] = useState('')
  const [selector, setSelector] = useState('')
  const [requestExpr, setRequestExpr] = useState('')
  const [errorExpr, setErrorExpr] = useState('')
  const [latencyExpr, setLatencyExpr] = useState('')
  const [healthExpr, setHealthExpr] = useState('')
  const [err, setErr] = useState('')

  useEffect(() => {
    if (!open) return
    setName(initial?.name || '')
    setRole(initial?.role || '业务服务')
    setNote(initial?.note || '')
    // 新增节点默认不绑定指标（节点只作为拓扑示意）：如果默认选中第一个数据源，
    // 用户不填选择器直接确定会被「请填写标签选择器或至少一条自定义查询」卡住，
    // 相当于纯展示节点建不出来。编辑已有节点时保留它原来的绑定。
    setDsId(initial?.metric?.datasourceId || '')
    setSelector(initial?.metric?.selector || '')
    setRequestExpr(initial?.metric?.requestExpr || '')
    setErrorExpr(initial?.metric?.errorExpr || '')
    setLatencyExpr(initial?.metric?.latencyExpr || '')
    setHealthExpr(initial?.metric?.healthExpr || '')
    setErr('')
  }, [open, initial, dataSources])

  const submit = () => {
    const trimmedName = name.trim()
    if (!trimmedName) {
      setErr('请填写节点名称')
      return
    }
    const s = selector.trim()
    const r = requestExpr.trim()
    const e = errorExpr.trim()
    const l = latencyExpr.trim()
    const h = healthExpr.trim()
    let metric: TopoMetricBinding | undefined
    if (dsId || s || r || e || l || h) {
      if (!dsId) {
        setErr('已填写指标配置，请选择数据源；不需要指标请清空标签选择器与自定义查询')
        return
      }
      if (!s && !r && !e && !l && !h) {
        setErr('请填写标签选择器或至少一条自定义查询；不需要指标请把数据源清空')
        return
      }
      metric = {
        datasourceId: dsId,
        selector: s || undefined,
        requestExpr: r || undefined,
        errorExpr: e || undefined,
        latencyExpr: l || undefined,
        healthExpr: h || undefined,
      }
    }
    onSubmit({ name: trimmedName, role: role.trim() || '业务组件', note: note.trim(), metric })
  }

  return (
    <Modal
      open={open}
      title={mode === 'create' ? '新增节点' : '编辑节点'}
      onCancel={onCancel}
      onOk={submit}
      okText="确定"
      cancelText="取消"
      width={560}
      destroyOnClose
    >
      <div className="topo-form">
        <div style={{ marginBottom: 10 }}>
          <div className="topo-metric-label" style={{ marginBottom: 4 }}>节点名称</div>
          <Input value={name} maxLength={64} showCount onChange={e => setName(e.target.value)} placeholder="例如：LLM Gateway" />
        </div>
        <div style={{ marginBottom: 10 }}>
          <div className="topo-metric-label" style={{ marginBottom: 4 }}>类型</div>
          <AutoComplete
            value={role}
            options={ROLE_OPTIONS.map(r => ({ value: r }))}
            onChange={v => setRole(v || '')}
            style={{ width: '100%' }}
            placeholder="选择或输入类型，如：网关 / 知识库 / 实例"
          />
        </div>
        <div style={{ marginBottom: 14 }}>
          <div className="topo-metric-label" style={{ marginBottom: 4 }}>备注</div>
          <Input value={note} maxLength={300} onChange={e => setNote(e.target.value)} placeholder="可选，写清这个节点代表什么、出了问题找谁" />
        </div>

        <div className="topo-detail-section" style={{ marginTop: 4 }}>
          <h4>指标绑定（可选）</h4>
          <div style={{ marginBottom: 10 }}>
            <div className="topo-metric-label" style={{ marginBottom: 4 }}>Prometheus 数据源</div>
            <Select
              allowClear
              value={dsId || undefined}
              placeholder="不绑定指标（节点只作为拓扑示意）"
              style={{ width: '100%' }}
              options={dataSources.map(d => ({ value: d.id, label: d.isDefault ? `${d.name}（默认）` : d.name }))}
              onChange={v => setDsId(v || '')}
            />
          </div>
          <div style={{ marginBottom: 8 }}>
            <div className="topo-metric-label" style={{ marginBottom: 4 }}>标签选择器</div>
            <Input
              value={selector}
              onChange={e => setSelector(e.target.value)}
              placeholder={'job="llm-gateway"' }
              disabled={!dsId}
              className="mono"
            />
            <div className="topo-form-hint">
              按标准指标名自动生成：请求量（http_requests_total）、成功率（status=~"5.."）、P95（http_request_duration_seconds_bucket）、健康检查（up）。错误率 5% 以上降级、20% 以上异常，up=0 直接异常。
            </div>
          </div>
          <Collapse
            size="small"
            items={[{
              key: 'adv',
              label: '高级：自定义 PromQL（留空则使用标准表达式）',
              children: (
                <div>
                  {([
                    ['请求量', requestExpr, setRequestExpr, "sum(rate(http_requests_total{job=\"xxx\"}[30s]))"],
                    ['错误数', errorExpr, setErrorExpr, "sum(rate(http_requests_total{job=\"xxx\",status=~\"5..\"}[30s]))"],
                    ['P95 延迟（秒）', latencyExpr, setLatencyExpr, "histogram_quantile(0.95, sum(rate(http_request_duration_seconds_bucket{job=\"xxx\"}[30s])) by (le))"],
                    ['健康检查（≥1 正常）', healthExpr, setHealthExpr, "max(up{job=\"xxx\"})"],
                  ] as [string, string, (v: string) => void, string][]).map(([label, val, setter, ph]) => (
                    <div key={label} style={{ marginBottom: 8 }}>
                      <div className="topo-metric-label" style={{ marginBottom: 4 }}>{label}</div>
                      <Input.TextArea
                        value={val}
                        onChange={e => setter(e.target.value)}
                        placeholder={ph}
                        autoSize={{ minRows: 1, maxRows: 3 }}
                        disabled={!dsId}
                        className="mono"
                      />
                    </div>
                  ))}
                </div>
              ),
            }]}
          />
        </div>
        {err && <Alert type="error" showIcon message={err} style={{ marginTop: 10 }} />}
      </div>
    </Modal>
  )
}

// ---------- 页面 ----------

export default function Topology() {
  const { clusterId, cluster } = useClusterCtx()
  const navigate = useNavigate()

  const [meta, setMeta] = useState<TopologyMeta | null>(null)
  const [metaError, setMetaError] = useState('')
  const [doc, setDocState] = useState<TopologyDoc | null>(null)
  const docRef = useRef<TopologyDoc | null>(null)

  const [snap, setSnap] = useState<TopoSnapshot | null>(null)
  const [snapError, setSnapError] = useState('')
  const [refreshKey, setRefreshKey] = useState(0)
  const [nowMs, setNowMs] = useState(() => Date.now())

  const [edit, setEdit] = useState(false)
  const [selectedId, setSelectedId] = useState<string | null>(null)
  const [connectFrom, setConnectFrom] = useState<string | null>(null)
  const [edgeDraft, setEdgeDraft] = useState<{ source: string; target: string; relation: string } | null>(null)
  const [nodeForm, setNodeForm] = useState<{ mode: 'create' } | { mode: 'edit'; node: TopoDefNode } | null>(null)
  const [saveState, setSaveState] = useState<'idle' | 'saving' | 'saved' | 'error'>('idle')
  const [saveError, setSaveError] = useState('')
  const [conflict, setConflict] = useState('')

  const [view, setView] = useState({ x: 32, y: 24, zoom: 1 })
  const viewRef = useRef(view)
  viewRef.current = view
  const [panning, setPanning] = useState(false)
  const [draggingId, setDraggingId] = useState<string | null>(null)
  const canvasRef = useRef<HTMLDivElement>(null)
  const hasCanvas = !!meta

  // 可读性筛选：关键字、只看异常/降级、按命名空间折叠
  const [query, setQuery] = useState('')
  const [onlyIssues, setOnlyIssues] = useState(false)
  const [collapsedNs, setCollapsedNs] = useState<Record<string, boolean>>({})
  const toggleNs = (ns: string) => setCollapsedNs(m => ({ ...m, [ns]: !m[ns] }))

  // Pod 日志抽屉（从节点详情里的 Pod 列表打开）
  const [logPod, setLogPod] = useState<{ ns: string; name: string; containers: string[] } | null>(null)

  const applyDoc = useCallback((next: TopologyDoc | null) => {
    docRef.current = next
    setDocState(next)
  }, [])

  // ---------- 加载配置 ----------
  const loadMeta = useCallback(async (signal?: AbortSignal) => {
    try {
      const m = await topologyApi.get(clusterId, signal)
      if (signal?.aborted) return
      setMeta(m)
      setMetaError('')
      applyDoc(m.definition)
      setSaveState('idle')
    } catch (e: unknown) {
      if (!signal?.aborted) setMetaError((e as Error)?.message || '加载拓扑配置失败')
    }
  }, [clusterId, applyDoc])

  useEffect(() => {
    const c = new AbortController()
    void loadMeta(c.signal)
    return () => c.abort()
  }, [loadMeta])

  // ---------- 快照轮询：10 秒静默刷新，后台标签暂停，失败保留上次数据 ----------
  useEffect(() => {
    let stopped = false
    let inflight = false
    const ctrl = new AbortController()
    const load = async () => {
      if (document.hidden || inflight) return
      inflight = true
      try {
        const s = await topologyApi.snapshot(clusterId, ctrl.signal)
        if (!stopped) {
          setSnap(s)
          setSnapError('')
        }
      } catch (e: unknown) {
        if (!stopped && !ctrl.signal.aborted) setSnapError((e as Error)?.message || '拓扑快照刷新失败')
      } finally {
        inflight = false
      }
    }
    void load()
    const timer = window.setInterval(load, REFRESH_MS)
    const onVis = () => { if (!document.hidden) void load() }
    document.addEventListener('visibilitychange', onVis)
    return () => {
      stopped = true
      ctrl.abort()
      window.clearInterval(timer)
      document.removeEventListener('visibilitychange', onVis)
    }
  }, [clusterId, refreshKey])

  useEffect(() => {
    const t = window.setInterval(() => setNowMs(Date.now()), 1000)
    return () => window.clearInterval(t)
  }, [])

  // ---------- 保存：600ms 防抖 + 串行排队，版本号冲突时提示重新加载 ----------
  const timerRef = useRef<number | undefined>(undefined)
  const savingRef = useRef(false)
  const pendingRef = useRef(false)
  const mountedRef = useRef(true)
  useEffect(() => () => {
    mountedRef.current = false
    if (timerRef.current) window.clearTimeout(timerRef.current)
  }, [])

  const flushSave = useCallback(async () => {
    if (!docRef.current || !meta?.canEdit) return
    if (savingRef.current) {
      pendingRef.current = true
      return
    }
    savingRef.current = true
    setSaveState('saving')
    setSaveError('')
    try {
      for (;;) {
        pendingRef.current = false
        const d = docRef.current
        if (!d) break
        const payload: TopologyDoc = { discovery: d.discovery, nodes: d.nodes, edges: d.edges, positions: d.positions, version: d.version }
        const saved = await topologyApi.save(clusterId, payload)
        const cur = docRef.current
        if (cur) {
          const merged: TopologyDoc = { ...cur, version: saved.version, updatedBy: saved.updatedBy, updatedAt: saved.updatedAt }
          docRef.current = merged
          setDocState(merged)
        }
        if (!pendingRef.current) break
      }
      if (mountedRef.current) setSaveState('saved')
      setRefreshKey(k => k + 1)
    } catch (e: unknown) {
      if (mountedRef.current) {
        const err = e as { message?: string; status?: number }
        setSaveState('error')
        setSaveError(err?.message || '保存失败')
        if (err?.status === 409 || /已被其他人修改/.test(err?.message || '')) {
          setConflict(err?.message || '拓扑配置已被其他人修改')
        }
      }
    } finally {
      savingRef.current = false
    }
  }, [clusterId, meta?.canEdit])

  const scheduleSave = useCallback(() => {
    if (timerRef.current) window.clearTimeout(timerRef.current)
    timerRef.current = window.setTimeout(() => {
      pendingRef.current = true
      void flushSave()
    }, 600)
  }, [flushSave])

  const mutate = useCallback((fn: (d: TopologyDoc) => TopologyDoc) => {
    const cur = docRef.current
    if (!cur) return
    const next = fn(cur)
    docRef.current = next
    setDocState(next)
    scheduleSave()
  }, [scheduleSave])

  // ---------- 滚轮缩放（非 passive 监听才能 preventDefault） ----------
  useEffect(() => {
    const el = canvasRef.current
    if (!el) return
    const onWheel = (e: WheelEvent) => {
      e.preventDefault()
      const rect = el.getBoundingClientRect()
      const cx = e.clientX - rect.left
      const cy = e.clientY - rect.top
      const cur = viewRef.current
      const factor = e.deltaY < 0 ? 1.1 : 0.9
      const zoom = Math.min(1.8, Math.max(0.35, cur.zoom * factor))
      const wx = (cx - cur.x) / cur.zoom
      const wy = (cy - cur.y) / cur.zoom
      const next = { x: cx - wx * zoom, y: cy - wy * zoom, zoom }
      viewRef.current = next
      setView(next)
    }
    el.addEventListener('wheel', onWheel, { passive: false })
    return () => el.removeEventListener('wheel', onWheel)
  }, [hasCanvas])

  // Esc 取消连线模式
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== 'Escape') return
      setConnectFrom(null)
      setEdgeDraft(null)
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [])

  // ---------- 画布平移 ----------
  const panRef = useRef<{ x: number; y: number; vx: number; vy: number; moved: boolean } | null>(null)
  const onCanvasPointerDown = (e: ReactPointerEvent<HTMLDivElement>) => {
    if (e.button !== 0) return
    if ((e.target as HTMLElement).closest('.topo-card, .topo-banner, .topo-legend, .topo-zoom, .topo-canvas-empty-box, .topo-ns-head, .topo-ns-chip')) return
    panRef.current = { x: e.clientX, y: e.clientY, vx: viewRef.current.x, vy: viewRef.current.y, moved: false }
    setPanning(true)
    e.currentTarget.setPointerCapture(e.pointerId)
  }
  const onCanvasPointerMove = (e: ReactPointerEvent<HTMLDivElement>) => {
    const p = panRef.current
    if (!p) return
    const dx = e.clientX - p.x
    const dy = e.clientY - p.y
    if (Math.abs(dx) + Math.abs(dy) > 3) p.moved = true
    if (!p.moved) return
    const next = { x: p.vx + dx, y: p.vy + dy, zoom: viewRef.current.zoom }
    viewRef.current = next
    setView(next)
  }
  const onCanvasPointerUp = () => {
    const moved = panRef.current?.moved
    panRef.current = null
    setPanning(false)
    if (!moved && !connectFrom) setSelectedId(null)
  }

  // ---------- 节点拖动（编辑模式，手工与自动节点都可调位置） ----------
  const dragRef = useRef<{ id: string; startX: number; startY: number; origX: number; origY: number; moved: boolean } | null>(null)
  const dragMovedRef = useRef(false)
  const onCardPointerDown = (e: ReactPointerEvent<HTMLDivElement>, node: PositionedNode) => {
    if (e.button !== 0) return
    e.stopPropagation()
    if (!edit) return
    const cur = docRef.current
    if (!cur) return
    const orig = cur.positions[node.id] || { x: node.x, y: node.y }
    dragRef.current = { id: node.id, startX: e.clientX, startY: e.clientY, origX: orig.x, origY: orig.y, moved: false }
    setDraggingId(node.id)
    const onMove = (ev: PointerEvent) => {
      const dr = dragRef.current
      if (!dr) return
      const dx = (ev.clientX - dr.startX) / viewRef.current.zoom
      const dy = (ev.clientY - dr.startY) / viewRef.current.zoom
      if (Math.abs(dx) + Math.abs(dy) > 3) dr.moved = true
      if (!dr.moved) return
      const d = docRef.current
      if (!d) return
      const next: TopologyDoc = {
        ...d,
        positions: { ...d.positions, [dr.id]: { x: Math.round((dr.origX + dx) * 10) / 10, y: Math.round((dr.origY + dy) * 10) / 10 } },
      }
      docRef.current = next
      setDocState(next)
    }
    const onUp = () => {
      window.removeEventListener('pointermove', onMove)
      window.removeEventListener('pointerup', onUp)
      const dr = dragRef.current
      dragRef.current = null
      setDraggingId(null)
      if (dr?.moved) {
        dragMovedRef.current = true
        window.setTimeout(() => { dragMovedRef.current = false }, 0)
        scheduleSave()
      }
    }
    window.addEventListener('pointermove', onMove)
    window.addEventListener('pointerup', onUp)
  }

  // ---------- 派生数据 ----------
  const positioned: PositionedNode[] = useMemo(() => {
    return (snap?.nodes || []).map(n => {
      const p = doc?.positions[n.id] || { x: n.x, y: n.y }
      return { ...n, x: p.x, y: p.y }
    })
  }, [snap, doc?.positions])

  const nodeMap = useMemo(() => {
    const m = new Map<string, PositionedNode>()
    for (const n of positioned) m.set(n.id, n)
    return m
  }, [positioned])

  const filterActive = !!query.trim() || onlyIssues

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase()
    return positioned.filter(n => {
      if (onlyIssues && n.status !== 'bad' && n.status !== 'degraded') return false
      if (!q) return true
      return [n.name, n.namespace || '', n.role].some(s => s.toLowerCase().includes(q))
    })
  }, [positioned, query, onlyIssues])

  const visibleNodes = useMemo(
    () => filtered.filter(n => !(n.namespace && collapsedNs[n.namespace])),
    [filtered, collapsedNs],
  )
  const visibleIDs = useMemo(() => new Set(visibleNodes.map(n => n.id)), [visibleNodes])

  // 命名空间虚线分组框：按当前筛选结果计算每组节点包围盒
  const nsGroups = useMemo(() => {
    const map = new Map<string, PositionedNode[]>()
    for (const n of filtered) {
      if (!n.namespace) continue
      const arr = map.get(n.namespace)
      if (arr) arr.push(n)
      else map.set(n.namespace, [n])
    }
    const out: { ns: string; minX: number; minY: number; x: number; y: number; w: number; h: number; count: number; issues: number }[] = []
    for (const [ns, nodes] of map) {
      let minX = Infinity, minY = Infinity, maxX = -Infinity, maxY = -Infinity
      let issues = 0
      for (const n of nodes) {
        minX = Math.min(minX, n.x)
        minY = Math.min(minY, n.y)
        maxX = Math.max(maxX, n.x + CARD_W)
        maxY = Math.max(maxY, n.y + CARD_H)
        if (n.status === 'bad' || n.status === 'degraded') issues++
      }
      out.push({ ns, minX, minY, x: minX - 18, y: minY - 40, w: maxX - minX + 36, h: maxY - minY + 56, count: nodes.length, issues })
    }
    return out.sort((a, b) => a.ns.localeCompare(b.ns))
  }, [filtered])

  const edgeViews: EdgeView[] = useMemo(() => {
    const out: EdgeView[] = []
    for (const e of snap?.edges || []) {
      if (!visibleIDs.has(e.source) || !visibleIDs.has(e.target)) continue
      const s = nodeMap.get(e.source)
      const t = nodeMap.get(e.target)
      if (!s || !t) continue
      out.push({ ...e, ...edgeGeometry(s, t), status: t.status })
    }
    return out
  }, [snap, nodeMap, visibleIDs])

  const nameOf = (id: string) => nodeMap.get(id)?.name || id

  const ageSec = snap ? Math.max(0, Math.floor((nowMs - new Date(snap.generatedAt).getTime()) / 1000)) : 0
  const selected = selectedId ? nodeMap.get(selectedId) || null : null
  const selectedDef = useMemo(() => {
    if (!selectedId || !doc) return null
    return doc.nodes.find(n => n.id === selectedId) || null
  }, [selectedId, doc])
  const selectedRelations = useMemo(() => {
    if (!selectedId) return []
    return edgeViews.filter(e => e.source === selectedId || e.target === selectedId)
  }, [selectedId, edgeViews])

  // ---------- 操作 ----------
  const onNodeClick = (node: PositionedNode) => {
    if (dragMovedRef.current) return
    if (connectFrom) {
      if (node.id === connectFrom) {
        setConnectFrom(null)
        return
      }
      setEdgeDraft({ source: connectFrom, target: node.id, relation: '调用' })
      setConnectFrom(null)
      return
    }
    setSelectedId(node.id)
  }

  const createNode = (values: NodeFormValues) => {
    const cur = docRef.current
    if (!cur) return
    const id = randomNodeId(new Set(cur.nodes.map(n => n.id)))
    const rect = canvasRef.current?.getBoundingClientRect()
    const v = viewRef.current
    const cw = rect?.width || 1000
    const ch = rect?.height || 600
    let x = Math.round(((cw / 2 - v.x) / v.zoom - CARD_W / 2) * 10) / 10
    let y = Math.round(((ch / 2 - v.y) / v.zoom - CARD_H / 2) * 10) / 10
    // 视口中心已被占用时沿对角线挪开，避免新卡片直接盖住已有节点
    const occupied = (px: number, py: number) => positioned.some(n => Math.abs(n.x - px) < CARD_W + 12 && Math.abs(n.y - py) < CARD_H + 12)
    for (let i = 0; i < 24 && occupied(x, y); i++) {
      x = Math.round((x + 28) * 10) / 10
      y = Math.round((y + 28) * 10) / 10
    }
    const node: TopoDefNode = { id, name: values.name, role: values.role, note: values.note.trim() || undefined, metric: values.metric }
    mutate(d => ({
      ...d,
      nodes: [...d.nodes, node],
      positions: { ...d.positions, [id]: { x, y } },
    }))
    setNodeForm(null)
    setSelectedId(id)
  }

  const updateNode = (id: string, values: NodeFormValues) => {
    mutate(d => ({
      ...d,
      nodes: d.nodes.map(n => (n.id === id ? { ...n, name: values.name, role: values.role, note: values.note.trim() || undefined, metric: values.metric } : n)),
    }))
    setNodeForm(null)
  }

  const deleteNode = (id: string) => {
    mutate(d => {
      const positions = { ...d.positions }
      delete positions[id]
      return {
        ...d,
        nodes: d.nodes.filter(n => n.id !== id),
        edges: d.edges.filter(e => e.source !== id && e.target !== id),
        positions,
      }
    })
    setSelectedId(null)
  }

  const confirmEdge = () => {
    if (!edgeDraft) return
    const { source, target, relation } = edgeDraft
    const exists = (snap?.edges || []).some(e => e.source === source && e.target === target)
    if (!exists) {
      const edge: TopoDefEdge = { source, target, relation: relation.trim() || '调用' }
      mutate(d => (d.edges.some(e => e.source === source && e.target === target) ? d : { ...d, edges: [...d.edges, edge] }))
    }
    setEdgeDraft(null)
  }

  const deleteEdge = (edge: EdgeView) => {
    mutate(d => ({ ...d, edges: d.edges.filter(e => !(e.source === edge.source && e.target === edge.target)) }))
  }

  // 适应画布：把所有节点完整放进视野并居中，小图不放大到超过 100%
  const fitView = useCallback(() => {
    const rect = canvasRef.current?.getBoundingClientRect()
    if (!rect || positioned.length === 0) {
      const next = { x: 32, y: 24, zoom: 1 }
      viewRef.current = next
      setView(next)
      return
    }
    let minX = Infinity, minY = Infinity, maxX = -Infinity, maxY = -Infinity
    for (const n of positioned) {
      minX = Math.min(minX, n.x)
      minY = Math.min(minY, n.y)
      maxX = Math.max(maxX, n.x + CARD_W)
      maxY = Math.max(maxY, n.y + CARD_H)
    }
    const pad = 40
    const w = maxX - minX
    const h = maxY - minY
    const zoom = Math.min(1, Math.max(0.35, Math.min((rect.width - pad * 2) / w, (rect.height - pad * 2) / h)))
    const next = {
      x: Math.round((rect.width - w * zoom) / 2 - minX * zoom),
      y: Math.round((rect.height - h * zoom) / 2 - minY * zoom),
      zoom,
    }
    viewRef.current = next
    setView(next)
  }, [positioned])

  // 首次拿到节点时自动适应一次；之后只在点「适应画布」时触发，避免干扰用户手动缩放
  const fittedRef = useRef(false)
  useEffect(() => {
    fittedRef.current = false
  }, [clusterId])
  useEffect(() => {
    if (fittedRef.current || !snap || positioned.length === 0) return
    fittedRef.current = true
    fitView()
    // fitView 依赖 positioned，这里只希望在首次拿到快照时执行
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [snap, positioned.length === 0])

  const reloadAfterConflict = async () => {
    setConflict('')
    if (timerRef.current) window.clearTimeout(timerRef.current)
    pendingRef.current = false
    await loadMeta()
    setRefreshKey(k => k + 1)
  }

  const zoomBy = (factor: number) => {
    const v = viewRef.current
    const zoom = Math.min(1.8, Math.max(0.35, v.zoom * factor))
    const rect = canvasRef.current?.getBoundingClientRect()
    const cx = (rect?.width || 800) / 2
    const cy = (rect?.height || 500) / 2
    const wx = (cx - v.x) / v.zoom
    const wy = (cy - v.y) / v.zoom
    const next = { x: cx - wx * zoom, y: cy - wy * zoom, zoom }
    viewRef.current = next
    setView(next)
  }

  const manualNodes = doc?.nodes || []
  const discoveryNS = doc?.discovery.namespaces || []

  if (metaError) {
    return (
      <div className="topo-page">
        <div className="page-head">
          <div>
            <h2 className="page-title">服务拓扑</h2>
            <div className="page-desc">{cluster.name}</div>
          </div>
        </div>
        <Alert
          type="error"
          showIcon
          message="加载拓扑配置失败"
          description={metaError}
          action={<Button size="small" onClick={() => void loadMeta()}>重试</Button>}
        />
      </div>
    )
  }

  return (
    <div className="topo-page">
      <div className="page-head">
        <div>
          <h2 className="page-title">服务拓扑<span className="page-kind">Topology</span></h2>
          <div className="page-desc">
            {cluster.name} · 每 10 秒自动刷新
            {meta?.definition.updatedBy ? ` · 最近由 ${meta.definition.updatedBy} 于 ${fmtTime(meta.definition.updatedAt)} 编辑` : ''}
          </div>
        </div>
        <div className="toolbar">
          {meta?.canEdit && (
            <Button
              type={edit ? 'primary' : 'default'}
              icon={<EditOutlined />}
              onClick={() => {
                setEdit(v => !v)
                setConnectFrom(null)
                setEdgeDraft(null)
              }}
            >
              {edit ? '完成编辑' : '编辑拓扑'}
            </Button>
          )}
          {edit && (
            <Button type="primary" ghost icon={<PlusOutlined />} onClick={() => setNodeForm({ mode: 'create' })}>
              新增节点
            </Button>
          )}
          {edit ? (
            <Select
              mode="multiple"
              allowClear
              showSearch
              optionFilterProp="label"
              maxTagCount="responsive"
              style={{ minWidth: 250, maxWidth: 420 }}
              placeholder="自动发现范围：选择命名空间"
              value={discoveryNS}
              options={(meta?.namespaces || []).map(n => ({ value: n, label: n }))}
              onChange={(vals: string[]) => mutate(d => ({ ...d, discovery: { namespaces: vals } }))}
            />
          ) : (
            <span className="topo-fresh" title="自动发现会实时读取这些命名空间里的 Ingress / Service / 工作负载">
              自动发现：{discoveryNS.length ? discoveryNS.join('、') : '未启用'}
            </span>
          )}
          <Input
            allowClear
            size="small"
            prefix={<SearchOutlined />}
            placeholder="搜索节点名称 / 命名空间"
            value={query}
            onChange={e => setQuery(e.target.value)}
            style={{ width: 190 }}
            aria-label="搜索节点"
          />
          <Button
            size="small"
            type={onlyIssues ? 'primary' : 'default'}
            icon={<ExclamationCircleOutlined />}
            onClick={() => setOnlyIssues(v => !v)}
          >
            只看异常
          </Button>
          <div className="topo-toolbar-right">
            {saveState === 'saving' && <span className="topo-save-state">保存中…</span>}
            {saveState === 'saved' && <span className="topo-save-state saved">已保存</span>}
            {saveState === 'error' && (
              <Tooltip title={saveError}>
                <span className="topo-save-state error">保存失败：{saveError}</span>
              </Tooltip>
            )}
            {snapError && (
              <Tooltip title={snapError}>
                <Tag color="warning">刷新失败，展示上次数据</Tag>
              </Tooltip>
            )}
            <span className="topo-fresh">
              {snap ? <>数据更新于 <b>{ageSec} 秒前</b></> : '等待首次数据…'}
            </span>
            <Tooltip title="立即刷新">
              <Button icon={<ReloadOutlined />} onClick={() => setRefreshKey(k => k + 1)} />
            </Tooltip>
            <Tooltip title="适应画布">
              <Button icon={<AimOutlined />} onClick={fitView} />
            </Tooltip>
          </div>
        </div>
      </div>

      {!!snap?.warnings?.length && (
        <Alert type="warning" showIcon style={{ marginBottom: 12 }} message={snap.warnings.join('；')} />
      )}

      {!meta ? (
        <div className="page-card page-loading"><Spin />正在加载拓扑配置…</div>
      ) : (
        <div
          ref={canvasRef}
          className={`topo-canvas${panning ? ' panning' : ''}${connectFrom ? ' connect-mode' : ''}`}
          style={{
            backgroundImage: 'radial-gradient(#cfdbe9 1px, transparent 1px)',
            backgroundSize: `${24 * view.zoom}px ${24 * view.zoom}px`,
            backgroundPosition: `${view.x}px ${view.y}px`,
          }}
          onPointerDown={onCanvasPointerDown}
          onPointerMove={onCanvasPointerMove}
          onPointerUp={onCanvasPointerUp}
        >
          {connectFrom && (
            <div className="topo-banner">
              连线模式：点击目标节点，从「{nameOf(connectFrom)}」连出 · 按 Esc 取消
            </div>
          )}

          <div className="topo-world" style={{ transform: `translate(${view.x}px, ${view.y}px) scale(${view.zoom})` }}>
            {nsGroups.map(g => (collapsedNs[g.ns] ? (
              <div
                key={`ns-${g.ns}`}
                className="topo-ns-chip"
                style={{ left: g.minX, top: g.minY - 28 }}
                onPointerDown={e => e.stopPropagation()}
                onClick={() => toggleNs(g.ns)}
                role="button"
                tabIndex={0}
                title="展开该命名空间"
                onKeyDown={e => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); toggleNs(g.ns) } }}
              >
                ▸ {g.ns} · {g.count}{g.issues > 0 ? ` · ${g.issues} 异常` : ''}
              </div>
            ) : (
              <div
                key={`ns-${g.ns}`}
                className={`topo-ns-frame${g.issues > 0 ? ' has-issues' : ''}`}
                style={{ left: g.x, top: g.y, width: g.w, height: g.h }}
              >
                <div
                  className="topo-ns-head"
                  onPointerDown={e => e.stopPropagation()}
                  onClick={() => toggleNs(g.ns)}
                  role="button"
                  tabIndex={0}
                  title="点击折叠该命名空间"
                  onKeyDown={e => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); toggleNs(g.ns) } }}
                >
                  ▾ {g.ns} · {g.count} 个节点{g.issues > 0 ? ` · ${g.issues} 个异常` : ''}
                </div>
              </div>
            )))}
            <svg className="topo-edges" width={4000} height={3000} aria-hidden="true">
              {edgeViews.map(e => (
                <path key={e.id} className={`topo-edge-path ${e.status}${e.kind === 'manual' ? ' manual' : ''}`} d={e.d} />
              ))}
            </svg>
            {edgeViews.map(e => (
              <div key={`label-${e.id}`} className="topo-edge-label" style={{ left: e.mx, top: e.my }}>
                {e.relation}
              </div>
            ))}
            {visibleNodes.map(n => {
              const issueDur = n.since && n.status !== 'ok' && n.status !== 'unknown'
                ? fmtDur(nowMs - new Date(n.since).getTime())
                : ''
              return (
                <div
                  key={n.id}
                  className={`topo-card status-${n.status}${selectedId === n.id ? ' selected' : ''}${draggingId === n.id ? ' dragging' : ''}${connectFrom === n.id ? ' connect-source' : ''}`}
                  style={{ left: n.x, top: n.y }}
                  onPointerDown={e => onCardPointerDown(e, n)}
                  onClick={() => onNodeClick(n)}
                  role="button"
                  tabIndex={0}
                  aria-label={`${n.name}，${STATUS_LABEL[n.status]}`}
                  onKeyDown={e => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); onNodeClick(n) } }}
                >
                  <div className="topo-card-head">
                    <span className="topo-card-name" title={n.name}>{n.name}</span>
                    {!!n.alertCount && (
                      <span className="topo-alert-chip" title={n.alerts?.map(a => a.title).join('；') || `关联 ${n.alertCount} 条活跃告警`}>
                        告警 {n.alertCount}
                      </span>
                    )}
                    <span className={`topo-badge ${n.status}`}>{STATUS_LABEL[n.status]}</span>
                  </div>
                  <div className="topo-card-role" title={n.statusText}>
                    <span className="topo-card-role-text">{n.role}{n.namespace ? <span className="topo-card-ns"> · {n.namespace}</span> : null}</span>
                    {issueDur && <span className="topo-card-dur" title={`自 ${n.since ? fmtTime(n.since) : ''}`}>{issueDur}</span>}
                  </div>
                  {n.metrics && n.metrics.length > 0 ? (
                    <div className={`topo-card-metrics ${n.metrics.length <= 3 ? 'cols-3' : 'cols-2'}`}>
                      {n.metrics.slice(0, 4).map((m, i) => (
                        <div className="topo-metric" key={i}>
                          <span className="topo-metric-label">{m.label}</span>
                          <span className="topo-metric-value" title={m.value}>{m.value}</span>
                        </div>
                      ))}
                    </div>
                  ) : (
                    <div className="topo-card-empty-hint" title={n.statusText}>{n.statusText}</div>
                  )}
                  {n.status !== 'ok' && n.status !== 'unknown' && !!n.reasons?.length && (
                    <div className="topo-card-reason" title={n.reasons.join('；')}>{n.reasons[0]}</div>
                  )}
                </div>
              )
            })}
          </div>

          {positioned.length === 0 && (
            <div className="topo-canvas-empty">
              <div className="topo-canvas-empty-box">
                <strong>这张拓扑还是空的</strong>
                {edit
                  ? <>在上方「自动发现范围」里选中命名空间，集群里的 Service 与工作负载会自动铺到画布上；<br />业务组件、网关、知识库等点「新增节点」手工补，连线和位置都会被记住。</>
                  : '还没有配置拓扑。有 k8s:operate 权限的同事可以点右上角「编辑拓扑」开始配置。'}
              </div>
            </div>
          )}

          <div className="topo-legend" aria-hidden="true">
            {(['ok', 'degraded', 'bad', 'unknown'] as TopoStatus[]).map(s => (
              <span key={s}><i style={{ background: STATUS_COLOR[s] }} />{STATUS_LABEL[s]}</span>
            ))}
            {filterActive && <span style={{ color: '#1764dc' }}>筛选显示 {visibleNodes.length}/{positioned.length}</span>}
            <span style={{ color: '#7c8ea6' }}>滚轮缩放 · 空白处拖动平移{edit ? ' · 节点可拖动' : ''}</span>
          </div>

          <div className="topo-zoom">
            <Button size="small" type="text" icon={<ZoomOutOutlined />} aria-label="缩小" onClick={() => zoomBy(0.9)} />
            <span className="topo-zoom-val">{Math.round(view.zoom * 100)}%</span>
            <Button size="small" type="text" icon={<ZoomInOutlined />} aria-label="放大" onClick={() => zoomBy(1.1)} />
          </div>
        </div>
      )}

      {/* 节点详情 */}
      <Drawer
        open={!!selected}
        width={430}
        title={selected ? (
          <span style={{ display: 'inline-flex', alignItems: 'center', gap: 8 }}>
            <span>{selected.name}</span>
            <Tag color={selected.status === 'ok' ? 'success' : selected.status === 'bad' ? 'error' : selected.status === 'degraded' ? 'warning' : 'default'}>
              {STATUS_LABEL[selected.status]}
            </Tag>
            <Tag>{selected.kind === 'k8s' ? '自动发现' : '手工节点'}</Tag>
          </span>
        ) : ''}
        onClose={() => { setSelectedId(null); setLogPod(null) }}
        extra={edit && selected ? (
          <Button type="primary" size="small" icon={<LinkOutlined />} onClick={() => { setConnectFrom(selected.id); setSelectedId(null) }}>
            从此节点连线
          </Button>
        ) : null}
      >
        {selected && (
          <div>
            <div className="kv-grid">
              <span className="k">类型</span><span className="v">{selected.role}</span>
              {selected.namespace && <><span className="k">命名空间</span><span className="v">{selected.namespace}</span></>}
              <span className="k">状态说明</span><span className="v">{selected.statusText}</span>
              {selected.since && selected.status !== 'ok' && selected.status !== 'unknown' && (
                <>
                  <span className="k">持续时间</span>
                  <span className="v">{fmtDur(nowMs - new Date(selected.since).getTime())}（自 {fmtTime(selected.since)}）</span>
                </>
              )}
              {!!selected.flips24h && <><span className="k">24h 翻转</span><span className="v">{selected.flips24h} 次</span></>}
              {selected.note && <><span className="k">备注</span><span className="v">{selected.note}</span></>}
            </div>

            {!!selected.reasons?.length && (
              <div className="topo-detail-section">
                <h4>判定依据</h4>
                {selected.reasons.map((r, i) => <div key={i} className="topo-reason">· <span>{r}</span></div>)}
              </div>
            )}

            {!!selected.pods?.length && (
              <div className="topo-detail-section">
                <h4>Pod 状态（{selected.pods.length}）</h4>
                {selected.pods.map(p => (
                  <div className="topo-pod-row" key={p.name}>
                    <div className="topo-pod-main">
                      <div className="topo-pod-name-row">
                        <span className="topo-pod-name" title={p.name}>{p.name}</span>
                        {p.ready
                          ? <Tag color="success" style={{ marginInlineEnd: 0 }}>就绪</Tag>
                          : <Tag color="error" style={{ marginInlineEnd: 0 }}>{p.reason || '未就绪'}</Tag>}
                        {p.restarts > 0 && <span className="topo-pod-restarts">重启 {p.restarts}</span>}
                      </div>
                      {p.detail && <div className="topo-pod-detail" title={p.detail}>{p.detail}</div>}
                    </div>
                    <div className="topo-pod-actions">
                      <Button
                        size="small"
                        icon={<FileTextOutlined />}
                        onClick={() => setLogPod({ ns: selected.namespace || '', name: p.name, containers: p.containers || [] })}
                      >
                        日志
                      </Button>
                      <Button
                        size="small"
                        type="link"
                        style={{ paddingInline: 4 }}
                        onClick={() => navigate(`/clusters/${clusterId}/events?namespace=${encodeURIComponent(selected.namespace || '')}&object=${encodeURIComponent(p.name)}`)}
                      >
                        事件
                      </Button>
                    </div>
                  </div>
                ))}
                {selected.namespace && (
                  <Button
                    size="small"
                    type="link"
                    style={{ paddingInline: 0, marginTop: 4 }}
                    onClick={() => navigate(`/clusters/${clusterId}/events?namespace=${encodeURIComponent(selected.namespace || '')}`)}
                  >
                    查看命名空间 {selected.namespace} 的全部事件 →
                  </Button>
                )}
              </div>
            )}

            {!!selected.alerts?.length && (
              <div className="topo-detail-section">
                <h4>关联告警（{selected.alertCount || selected.alerts.length}）</h4>
                <div className="topo-alert-list">
                  {selected.alerts.map(a => (
                    <div className="topo-alert-row" key={a.id}>
                      <Tag
                        color={a.severity === 'critical' ? 'error' : a.severity === 'warning' ? 'warning' : 'default'}
                        style={{ marginInlineEnd: 0 }}
                      >
                        {a.severity || 'alert'}
                      </Tag>
                      <span className="topo-alert-title" title={a.title}>{a.title}</span>
                      <span className="topo-alert-time">{fmtTime(a.startsAt)}</span>
                    </div>
                  ))}
                </div>
                {!!selected.alertCount && selected.alertCount > selected.alerts.length && (
                  <div className="topo-form-hint">另有 {selected.alertCount - selected.alerts.length} 条活跃告警未展示</div>
                )}
              </div>
            )}

            {!!selected.history?.length && (
              <div className="topo-detail-section">
                <h4>状态变化</h4>
                {selected.history.map((c, i) => (
                  <div className="topo-change-row" key={i}>
                    <span className="topo-change-time">{fmtTime(c.at)}</span>
                    <span className="topo-change-body">
                      {STATUS_LABEL[c.from as TopoStatus] || c.from} → {STATUS_LABEL[c.to as TopoStatus] || c.to}
                    </span>
                  </div>
                ))}
                <div className="topo-form-hint">最近 7 天内的状态翻转，最多展示 5 条。</div>
              </div>
            )}

            {!!selected.metrics?.length && (
              <div className="topo-detail-section">
                <h4>当前指标</h4>
                <div className="kv-grid">
                  {selected.metrics.map((m, i) => (
                    <span key={i} style={{ display: 'contents' }}><span className="k">{m.label}</span><span className="v">{m.value}</span></span>
                  ))}
                </div>
              </div>
            )}

            {selectedDef && (
              <div className="topo-detail-section">
                <h4>指标绑定</h4>
                {selectedDef.metric ? (
                  <>
                    <div style={{ fontSize: 12.5, color: 'var(--muted)', marginBottom: 6 }}>
                      数据源：{meta?.dataSources.find(d => d.id === selectedDef.metric?.datasourceId)?.name || selectedDef.metric.datasourceId}
                    </div>
                    {selectedDef.metric.selector && (
                      <div className="topo-expr"><b>标签选择器</b>{selectedDef.metric.selector}</div>
                    )}
                    {selectedDef.metric.requestExpr && <div className="topo-expr"><b>请求量</b>{selectedDef.metric.requestExpr}</div>}
                    {selectedDef.metric.errorExpr && <div className="topo-expr"><b>错误数</b>{selectedDef.metric.errorExpr}</div>}
                    {selectedDef.metric.latencyExpr && <div className="topo-expr"><b>P95 延迟</b>{selectedDef.metric.latencyExpr}</div>}
                    {selectedDef.metric.healthExpr && <div className="topo-expr"><b>健康检查</b>{selectedDef.metric.healthExpr}</div>}
                    <div className="topo-form-hint">未显式覆盖的项按标准指标名自动生成；错误率 &gt;5% 降级、&gt;20% 异常，up=0 异常。</div>
                  </>
                ) : <div className="topo-form-hint">未绑定指标，节点只作为拓扑示意，状态显示为「未知」。</div>}
              </div>
            )}

            <div className="topo-detail-section">
              <h4>关联关系（{selectedRelations.length}）</h4>
              {selectedRelations.length === 0 && <div className="topo-form-hint">暂无连线。{edit ? '点右上角「从此节点连线」添加。' : ''}</div>}
              {selectedRelations.map(e => {
                const outgoing = e.source === selectedId
                const peer = outgoing ? e.target : e.source
                return (
                  <div className="topo-relation-row" key={e.id}>
                    <span className="topo-relation-kind">{e.kind === 'k8s' ? '自动' : '手工'}</span>
                    <Tag style={{ marginInlineEnd: 0 }}>{e.relation}</Tag>
                    <span className="topo-relation-name" title={nameOf(peer)}>
                      {outgoing ? '→ ' : '← '}{nameOf(peer)}
                    </span>
                    {edit && e.kind === 'manual' && (
                      <Popconfirm title="删除这条连线？" okText="删除" cancelText="取消" onConfirm={() => deleteEdge(e)}>
                        <Button size="small" type="text" danger icon={<DeleteOutlined />} aria-label="删除连线" />
                      </Popconfirm>
                    )}
                  </div>
                )
              })}
              {selected.kind === 'k8s' && (
                <div className="topo-form-hint">带「自动」的关系由集群资源实时推导（Ingress 路由、Service 选择器），不能手工删除。</div>
              )}
            </div>

            {edit && selected.kind === 'manual' && selectedDef && (
              <div className="topo-detail-section" style={{ display: 'flex', gap: 8 }}>
                <Button icon={<EditOutlined />} onClick={() => setNodeForm({ mode: 'edit', node: selectedDef })}>编辑节点</Button>
                <Popconfirm title="删除节点及其连线？" okText="删除" cancelText="取消" onConfirm={() => deleteNode(selected.id)}>
                  <Button danger icon={<DeleteOutlined />}>删除节点</Button>
                </Popconfirm>
              </div>
            )}
            {edit && selected.kind === 'k8s' && (
              <div className="topo-form-hint" style={{ marginTop: 14 }}>
                自动发现的节点由集群实时计算，不能在这里改名或删除；可以直接在画布上拖动调整位置。要换发现范围，修改右上角的命名空间选择。
              </div>
            )}
          </div>
        )}
      </Drawer>

      {/* 连线关系选择 */}
      <Modal
        open={!!edgeDraft}
        title="添加连线"
        okText="添加"
        cancelText="取消"
        onCancel={() => setEdgeDraft(null)}
        onOk={confirmEdge}
      >
        {edgeDraft && (
          <div>
            <div style={{ fontSize: 13, marginBottom: 12 }}>
              {nameOf(edgeDraft.source)} <span style={{ color: 'var(--muted)' }}>→</span> {nameOf(edgeDraft.target)}
            </div>
            <div className="topo-metric-label" style={{ marginBottom: 4 }}>关系类型</div>
            <Select
              style={{ width: '100%' }}
              value={edgeDraft.relation}
              options={RELATION_OPTIONS.map(r => ({ value: r, label: r }))}
              onChange={v => setEdgeDraft(d => (d ? { ...d, relation: v } : d))}
            />
            <div className="topo-form-hint">边的颜色跟随目标节点状态：目标异常边变红，目标降级边变黄。</div>
          </div>
        )}
      </Modal>

      {/* 新增 / 编辑节点 */}
      <NodeFormModal
        open={!!nodeForm}
        mode={nodeForm?.mode || 'create'}
        initial={nodeForm?.mode === 'edit' ? nodeForm.node : undefined}
        dataSources={meta?.dataSources || []}
        onCancel={() => setNodeForm(null)}
        onSubmit={values => {
          if (nodeForm?.mode === 'edit') updateNode(nodeForm.node.id, values)
          else createNode(values)
        }}
      />

      {/* 版本冲突 */}
      <Modal
        open={!!conflict}
        title="配置已被其他人修改"
        onCancel={() => setConflict('')}
        footer={[
          <Button key="cancel" onClick={() => setConflict('')}>先不处理</Button>,
          <Button key="reload" type="primary" onClick={() => void reloadAfterConflict()}>重新加载最新配置</Button>,
        ]}
      >
        <p>{conflict}</p>
        <p style={{ color: 'var(--muted)', fontSize: 13 }}>
          重新加载会放弃本页尚未保存成功的修改，并载入别人保存后的最新拓扑。如果已经保存成功过的改动不受影响。
        </p>
        {!!manualNodes.length && (
          <div className="topo-form-hint">当前页有 {manualNodes.length} 个手工节点。</div>
        )}
      </Modal>

      {/* Pod 日志（从节点详情的 Pod 列表打开） */}
      <PodLogDrawer
        open={!!logPod}
        onClose={() => setLogPod(null)}
        clusterId={clusterId}
        ns={logPod?.ns || ''}
        name={logPod?.name || ''}
        containers={logPod?.containers || []}
      />
    </div>
  )
}
