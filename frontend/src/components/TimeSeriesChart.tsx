import { useEffect, useMemo, useRef, useState } from 'react'
import { Empty } from 'antd'
import type { PromSeries } from '../api'
import { fmtAxisTime, fmtDateTime, fmtVal, prepareChartSeries } from '../prom'

interface Props {
  series: PromSeries[]
  start: number
  end: number
  onZoom?: (start: number, end: number) => void
  onResetZoom?: () => void
  zoomed?: boolean
  height?: number
  /** 数值格式化（如 Grafana 单位 bytes / percent）；不传则沿用 fmtVal */
  valueFormat?: (v: number) => string
  /** 右轴数值格式化（双轴面板里百分比等次要单位） */
  rightValueFormat?: (v: number) => string
  /** 每条序列使用哪个 Y 轴（Grafana axisPlacement / seriesOverrides.yaxis） */
  seriesAxis?: Record<string, 'left' | 'right'>
  /** 右轴标签（Grafana custom.axisLabel） */
  rightAxisLabel?: string
  /** 隐藏底部图例（兼容 Grafana 旧版 graph 面板 legend.show=false：仅保留悬停提示） */
  hideLegend?: boolean
}

interface Prepared {
  name: string
  color: string
  series: PromSeries
}

/** 图表最多绘制的曲线条数：真实环境一条 up 可能返回数千条序列，全画既慢又不可读 */
export const MAX_CURVE_SERIES = 50

function niceNum(range: number, round: boolean): number {
  const r = range || 1
  const exp = Math.floor(Math.log10(r))
  const f = r / Math.pow(10, exp)
  let nf: number
  if (round) nf = f < 1.5 ? 1 : f < 3 ? 2 : f < 7 ? 5 : 10
  else nf = f <= 1 ? 1 : f <= 2 ? 2 : f <= 5 ? 5 : 10
  return nf * Math.pow(10, exp)
}

function niceYDomain(min: number, max: number, count = 5) {
  // 数据全部 >= 0 时（如速率/百分比/字节数）下界固定为 0，避免出现 -190 Mib/s 这类无意义的负刻度
  const zeroFloor = min >= 0
  if (min === max) {
    const d = Math.abs(min) * 0.1 || 1
    min -= d
    max += d
  } else {
    const p = (max - min) * 0.06
    min -= p
    max += p
  }
  const range = niceNum(max - min, false)
  const step = niceNum(range / Math.max(1, count - 1), true)
  let nmin = Math.floor(min / step) * step
  const nmax = Math.ceil(max / step) * step
  if (zeroFloor && nmin < 0) nmin = 0
  const ticks: number[] = []
  const lim = nmax + step * 0.5
  for (let v = nmin; v <= lim; v += step) ticks.push(Number(v.toPrecision(12)))
  return { min: nmin, max: nmax, ticks }
}

function nearestPoint(pts: PromSeries['points'], t: number) {
  if (!pts || !pts.length) return null
  let lo = 0
  let hi = pts.length - 1
  while (hi - lo > 1) {
    const mid = (lo + hi) >> 1
    if (pts[mid].t < t) lo = mid
    else hi = mid
  }
  return Math.abs(pts[lo].t - t) <= Math.abs(pts[hi].t - t) ? pts[lo] : pts[hi]
}

export default function TimeSeriesChart({ series, start, end, onZoom, onResetZoom, zoomed, height = 380, valueFormat, rightValueFormat, seriesAxis, rightAxisLabel, hideLegend }: Props) {
  const fmtN = (raw: string | number | undefined): string => {
    if (raw === undefined) return '-'
    if (!valueFormat) return fmtVal(String(raw))
    const n = typeof raw === 'number' ? raw : parseFloat(String(raw).replace(/^\+Inf$/, 'Infinity').replace(/^-Inf$/, '-Infinity'))
    return valueFormat(n)
  }
  const fmtRight = (raw: string | number | undefined): string => {
    if (raw === undefined) return '-'
    const n = typeof raw === 'number' ? raw : parseFloat(String(raw))
    if (!Number.isFinite(n)) return '-'
    if (rightValueFormat) return rightValueFormat(n)
    return valueFormat ? valueFormat(n) : fmtVal(String(raw))
  }
  const axisOf = (name: string): 'left' | 'right' => (seriesAxis?.[name] === 'right' ? 'right' : 'left')
  const hasRight = !!seriesAxis && Object.values(seriesAxis).some((a) => a === 'right')
  const wrapRef = useRef<HTMLDivElement>(null)
  const svgRef = useRef<SVGSVGElement>(null)
  const [width, setWidth] = useState(900)
  const [hidden, setHidden] = useState<Set<string>>(new Set())
  const [hover, setHover] = useState<{ x: number; t: number } | null>(null)
  const [drag, setDrag] = useState<{ x0: number; x1: number } | null>(null)
  const [clipId] = useState(() => 'tsclip' + Math.random().toString(36).slice(2, 9))

  useEffect(() => {
    const el = wrapRef.current
    if (!el) return
    const update = () => setWidth(Math.max(320, Math.floor(el.clientWidth)))
    update()
    const ro = new ResizeObserver(update)
    ro.observe(el)
    return () => ro.disconnect()
  }, [])

  const allPrepared: Prepared[] = useMemo(() => prepareChartSeries(series || []), [series])
  const prepared: Prepared[] = useMemo(() => allPrepared.slice(0, MAX_CURVE_SERIES), [allPrepared])
  const truncated = Math.max(0, allPrepared.length - prepared.length)
  const visible = prepared.filter((p) => !hidden.has(p.name))

  const H = height
  const M = { l: 60, r: hasRight ? 58 : 18, t: 16, b: 30 }
  const iw = Math.max(50, width - M.l - M.r)
  const ih = H - M.t - M.b
  const span = Math.max(1, end - start)

  const xScale = (t: number) => M.l + ((t - start) / span) * iw
  const clampX = (x: number) => Math.max(M.l, Math.min(M.l + iw, x))

  // ---- Y 轴范围（仅统计可见序列，左右轴各自计算） ----
  const domain = (list: Prepared[]) => {
    let mn = Infinity
    let mx = -Infinity
    for (const p of list) {
      for (const pt of p.series.points) {
        const v = Number(pt.v)
        if (!Number.isFinite(v)) continue
        if (v < mn) mn = v
        if (v > mx) mx = v
      }
    }
    if (!Number.isFinite(mn) || !Number.isFinite(mx)) return null
    return niceYDomain(mn, mx, 5)
  }
  const leftVisible = visible.filter((p) => axisOf(p.name) === 'left')
  const rightVisible = visible.filter((p) => axisOf(p.name) === 'right')
  const leftInfo = useMemo(() => domain(leftVisible), [leftVisible])
  const rightInfo = useMemo(() => domain(rightVisible), [rightVisible])
  // 单轴面板沿用原行为；双轴时若一侧为空，则回退到另一侧的范围
  const yInfo = leftInfo || (hasRight ? rightInfo : null)

  const yScale = (v: number) => yInfo ? M.t + ih - ((v - yInfo.min) / (yInfo.max - yInfo.min || 1)) * ih : M.t + ih
  const yScaleRight = (v: number) => rightInfo ? M.t + ih - ((v - rightInfo.min) / (rightInfo.max - rightInfo.min || 1)) * ih : M.t + ih

  const xTicks = useMemo(() => {
    const n = Math.max(2, Math.min(8, Math.floor(iw / 120)))
    const arr: number[] = []
    for (let i = 0; i <= n; i++) arr.push(start + (span * i) / n)
    return arr
  }, [iw, start, span])

  const paths = useMemo(() => {
    if (!yInfo && !rightInfo) return []
    return visible.map((p) => {
      let d = ''
      let pen = false
      const scaleY = axisOf(p.name) === 'right' ? yScaleRight : yScale
      for (const pt of p.series.points) {
        const v = Number(pt.v)
        if (!Number.isFinite(v)) {
          pen = false
          continue
        }
        const x = xScale(pt.t)
        const y = scaleY(v)
        d += (pen ? 'L' : 'M') + x.toFixed(1) + ' ' + y.toFixed(1)
        pen = true
      }
      return { name: p.name, color: p.color, d }
    })
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [visible, yInfo, rightInfo, iw, ih, start, span])

  const toggle = (name: string) => {
    setHidden((prev) => {
      const next = new Set(prev)
      if (next.has(name)) next.delete(name)
      else next.add(name)
      return next
    })
  }

  const handleMove = (e: React.MouseEvent) => {
    const rect = svgRef.current?.getBoundingClientRect()
    if (!rect) return
    const x = e.clientX - rect.left
    if (drag) {
      setDrag({ ...drag, x1: clampX(x) })
      return
    }
    if (x < M.l || x > M.l + iw) {
      setHover(null)
      return
    }
    const t = start + ((clampX(x) - M.l) / iw) * span
    setHover({ x: clampX(x), t })
  }

  const handleDown = (e: React.MouseEvent) => {
    if (!onZoom || e.button !== 0) return
    const rect = svgRef.current?.getBoundingClientRect()
    if (!rect) return
    const x = e.clientX - rect.left
    if (x < M.l || x > M.l + iw) return
    setDrag({ x0: clampX(x), x1: clampX(x) })
    setHover(null)
  }

  const handleUp = () => {
    if (!drag) return
    const a = Math.min(drag.x0, drag.x1)
    const b = Math.max(drag.x0, drag.x1)
    setDrag(null)
    if (b - a >= 12 && onZoom) {
      const t1 = start + ((a - M.l) / iw) * span
      const t2 = start + ((b - M.l) / iw) * span
      const s = Math.max(1, Math.round(t1))
      const e = Math.max(s + 1, Math.round(t2))
      onZoom(s, e)
    }
  }

  const handleLeave = () => {
    setHover(null)
    setDrag(null)
  }

  const empty = (
    <div className="ts-empty">
      <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={series && series.length ? '暂无可绘制的数值序列（结果可能全部为 NaN）' : '查询成功，但没有返回数据（可调整表达式或时间范围后重试）'} />
    </div>
  )
  if (!allPrepared.length) return <div className="ts-chart" ref={wrapRef}>{empty}</div>

  // hover 时每条序列取最近点
  const tipRows: { name: string; color: string; value: string }[] = []
  if (hover) {
    for (const p of visible) {
      const pt = nearestPoint(p.series.points, hover.t)
      if (!pt) continue
      tipRows.push({ name: p.name, color: p.color, value: fmtN(pt.v) })
    }
  }
  const tipShown = tipRows.slice(0, 10)
  const tipMore = tipRows.length - tipShown.length
  const tipLeft = hover ? Math.min(Math.max(hover.x + 14, 8), Math.max(8, width - 300)) : 0

  const plotRight = M.l + iw
  const plotBottom = M.t + ih

  return (
    <div className="ts-chart" ref={wrapRef}>
      <div className="ts-svg-wrap">
        <svg
          ref={svgRef}
          width={width}
          height={H}
          viewBox={`0 0 ${width} ${H}`}
          onMouseMove={handleMove}
          onMouseLeave={handleLeave}
          onMouseDown={handleDown}
          onMouseUp={handleUp}
          onDoubleClick={() => onResetZoom?.()}
          style={{ cursor: onZoom ? 'crosshair' : 'default', userSelect: 'none' }}
        >
          <defs>
            <clipPath id={clipId}>
              <rect x={M.l} y={M.t} width={iw} height={ih} />
            </clipPath>
          </defs>
          {/* 水平网格与 Y 轴刻度 */}
          {leftInfo &&
            leftInfo.ticks.map((tv) => {
              const y = yScale(tv)
              if (y < M.t - 1 || y > plotBottom + 1) return null
              return (
                <g key={'y' + tv}>
                  <line x1={M.l} x2={plotRight} y1={y} y2={y} stroke="#eef0f4" strokeWidth={1} />
                  <text x={M.l - 8} y={y + 4} textAnchor="end" fontSize={11} fill="#86909c">
                    {fmtN(tv)}
                  </text>
                </g>
              )
            })}
          {/* 右轴刻度与轴标签（双轴面板） */}
          {hasRight && rightInfo && (
            <g>
              {rightInfo.ticks.map((tv) => {
                const y = yScaleRight(tv)
                if (y < M.t - 1 || y > plotBottom + 1) return null
                return (
                  <text key={'yr' + tv} x={plotRight + 8} y={y + 4} textAnchor="start" fontSize={11} fill="#86909c">
                    {fmtRight(tv)}
                  </text>
                )
              })}
              <line x1={plotRight} x2={plotRight} y1={M.t} y2={plotBottom} stroke="#e3e4e6" strokeWidth={1} />
              {rightAxisLabel && (
                <text
                  x={plotRight + 44}
                  y={M.t + ih / 2}
                  textAnchor="middle"
                  fontSize={11}
                  fill="#86909c"
                  transform={`rotate(90 ${plotRight + 44} ${M.t + ih / 2})`}
                >
                  {rightAxisLabel}
                </text>
              )}
            </g>
          )}
          {/* X 轴刻度 */}
          {xTicks.map((tv, i) => {
            const x = xScale(tv)
            const anchor = i === 0 ? 'start' : i === xTicks.length - 1 ? 'end' : 'middle'
            return (
              <g key={'x' + i}>
                <line x1={x} x2={x} y1={plotBottom} y2={plotBottom + 4} stroke="#c9cdd4" strokeWidth={1} />
                <text x={x} y={H - 10} textAnchor={anchor} fontSize={11} fill="#86909c">
                  {fmtAxisTime(tv, span)}
                </text>
              </g>
            )
          })}
          <line x1={M.l} x2={plotRight} y1={plotBottom} y2={plotBottom} stroke="#e3e4e6" strokeWidth={1} />

          {/* 曲线 */}
          <g clipPath={`url(#${clipId})`}>
            {paths.map((p) => (
              <path key={p.name} d={p.d} fill="none" stroke={p.color} strokeWidth={1.7} strokeLinejoin="round" strokeLinecap="round" vectorEffect="non-scaling-stroke" data-series={p.name} />
            ))}
          </g>

          {/* hover 十字线与圆点 */}
          {hover && !drag && (yInfo || rightInfo) && (
            <g pointerEvents="none">
              <line x1={hover.x} x2={hover.x} y1={M.t} y2={plotBottom} stroke="#86909c" strokeDasharray="3 3" strokeWidth={1} />
              {visible.map((p) => {
                const pt = nearestPoint(p.series.points, hover.t)
                if (!pt) return null
                const v = Number(pt.v)
                if (!Number.isFinite(v)) return null
                const cx = xScale(pt.t)
                if (cx < M.l - 1 || cx > plotRight + 1) return null
                const cy = axisOf(p.name) === 'right' ? yScaleRight(v) : yScale(v)
                return <circle key={'dot' + p.name} cx={cx} cy={cy} r={3} fill="#fff" stroke={p.color} strokeWidth={1.8} />
              })}
            </g>
          )}

          {/* 框选缩放区域 */}
          {drag && Math.abs(drag.x1 - drag.x0) >= 2 && (
            <rect
              x={Math.min(drag.x0, drag.x1)}
              y={M.t}
              width={Math.abs(drag.x1 - drag.x0)}
              height={ih}
              fill="rgba(0,100,200,0.10)"
              stroke="rgba(0,100,200,0.45)"
              strokeWidth={1}
              pointerEvents="none"
            />
          )}
        </svg>

        {hover && !drag && tipRows.length > 0 && (
          <div className="ts-tooltip" style={{ left: tipLeft, top: M.t + 4 }}>
            <div className="ts-tooltip-time">{fmtDateTime(hover.t)}</div>
            {tipShown.map((r) => (
              <div className="ts-tooltip-row" key={r.name}>
                <span className="ts-dot" style={{ background: r.color }} />
                <span className="ts-tooltip-name" title={r.name}>
                  {r.name}
                </span>
                <span className="ts-tooltip-val">{r.value}</span>
              </div>
            ))}
            {tipMore > 0 && <div className="ts-tooltip-more">… 另有 {tipMore} 条序列</div>}
          </div>
        )}

        {onZoom && (
          <div className="ts-hint">{zoomed ? '已缩放 · 双击或点「重置缩放」还原' : '拖拽框选放大 · 双击重置'}</div>
        )}
      </div>

      {truncated > 0 && (
        <div className="ts-limit-tip" data-testid="ts-limit-tip">
          结果共 {allPrepared.length} 条序列，图表仅绘制按名称排序的前 {MAX_CURVE_SERIES} 条（其余 {truncated} 条未绘制）；建议用聚合函数（如{' '}
          <code>sum by (job) (…)</code>）或添加标签过滤减少序列，完整结果可切到「表格」查看。
        </div>
      )}

      {!yInfo && !rightInfo ? (
        empty
      ) : hideLegend ? null : (
        <div className="ts-legend">
          {prepared.map((p) => {
            const isHidden = hidden.has(p.name)
            const pts = p.series.points
            const last = pts && pts.length ? pts[pts.length - 1].v : undefined
            return (
              <button
                key={p.name}
                type="button"
                className={`ts-legend-item ${isHidden ? 'is-hidden' : ''}`}
                onClick={() => toggle(p.name)}
                title={`${p.name}（点击${isHidden ? '显示' : '隐藏'}）`}
              >
                <span className="ts-legend-swatch" style={{ background: p.color }} />
                <span className="ts-legend-name">{p.name}</span>
                <span className="ts-legend-val">{isHidden ? '已隐藏' : fmtN(last)}</span>
              </button>
            )
          })}
        </div>
      )}
    </div>
  )
}
