import { useMemo, useState } from 'react'
import { Empty } from 'antd'
import { formatValue, normalizeColor, thresholdColor, type FieldProps, type GfPanel } from '../../grafanaCompat'

/** Grafana palette-classic 颜色序列（按序列索引取色） */
const CLASSIC_PALETTE = [
  '#7EB26D', '#EAB839', '#6ED0E0', '#EF843C', '#E24D42', '#1F78C1',
  '#BA43A9', '#705DA0', '#508642', '#CCA300', '#447EBC', '#C15C17',
  '#890F0D', '#557EBF', '#2F4F4F', '#3F6833', '#967302', '#2F575E',
  '#99440A', '#58140C', '#052B51', '#511749', '#3F2B5B', '#508642',
]

export interface PieRow {
  name: string
  value: number | null
  text: string
  color: string
  props: FieldProps
}

function shade(hex: string, factor: number): string {
  const m = /^#([0-9a-f]{3}|[0-9a-f]{6})$/i.exec(hex.trim())
  if (!m) return hex
  const h = m[1].length === 3 ? m[1].split('').map((x) => x + x).join('') : m[1]
  const c = [0, 2, 4].map((i) => Math.round(Math.min(255, parseInt(h.slice(i, i + 2), 16) * factor)))
  return `rgb(${c[0]}, ${c[1]}, ${c[2]})`
}

/** 依 fieldConfig 取色：固定色 > 阈值色 > palette-classic（Grafana 默认行为） */
export function pieColor(props: FieldProps, value: number | null, index: number): string {
  if (props.colorMode === 'fixed') return normalizeColor(props.fixedColor, CLASSIC_PALETTE[index % CLASSIC_PALETTE.length])
  if (props.thresholds?.length) {
    const base = CLASSIC_PALETTE[index % CLASSIC_PALETTE.length]
    return thresholdColor(value, props.thresholds, base)
  }
  if (props.colorMode === 'palette-classic-by-name') {
    let hash = 0
    for (const ch of String(value)) hash = (hash * 31 + ch.charCodeAt(0)) % 997
    return CLASSIC_PALETTE[hash % CLASSIC_PALETTE.length]
  }
  return CLASSIC_PALETTE[index % CLASSIC_PALETTE.length]
}

interface Slice extends PieRow {
  value: number
  ratio: number
  start: number
  end: number
  color: string
  gradient: string
}

function point(cx: number, cy: number, r: number, angle: number): [number, number] {
  return [cx + r * Math.sin(angle), cy - r * Math.cos(angle)]
}

function arcPath(cx: number, cy: number, outer: number, inner: number, ratio: number, start: number): string {
  const angle = ratio * Math.PI * 2
  const fmt = (p: [number, number]) => `${p[0].toFixed(2)} ${p[1].toFixed(2)}`
  if (ratio >= 0.99999) {
    const mid = start + Math.PI
    return [
      `M ${fmt(point(cx, cy, outer, start))}`,
      `A ${outer} ${outer} 0 1 1 ${fmt(point(cx, cy, outer, mid))}`,
      `A ${outer} ${outer} 0 1 1 ${fmt(point(cx, cy, outer, start))}`,
      inner > 0 ? `L ${fmt(point(cx, cy, inner, start))}` : `L ${cx} ${cy}`,
      inner > 0 ? `A ${inner} ${inner} 0 1 0 ${fmt(point(cx, cy, inner, mid))}` : '',
      inner > 0 ? `A ${inner} ${inner} 0 1 0 ${fmt(point(cx, cy, inner, start))}` : '',
      'Z',
    ].filter(Boolean).join(' ')
  }
  const large = ratio > 0.5 ? 1 : 0
  const end = start + angle
  if (inner <= 0) {
    return `M ${cx} ${cy} L ${fmt(point(cx, cy, outer, start))} A ${outer} ${outer} 0 ${large} 1 ${fmt(point(cx, cy, outer, end))} Z`
  }
  return [
    `M ${fmt(point(cx, cy, outer, start))}`,
    `A ${outer} ${outer} 0 ${large} 1 ${fmt(point(cx, cy, outer, end))}`,
    `L ${fmt(point(cx, cy, inner, end))}`,
    `A ${inner} ${inner} 0 ${large} 0 ${fmt(point(cx, cy, inner, start))}`,
    'Z',
  ].join(' ')
}

interface Props {
  panel: GfPanel
  rows: PieRow[]
  width: number
  height: number
}

/** Grafana piechart 兼容渲染：环形/饼图、图例表格、扇区标注、悬浮提示、图例点击隐藏 */
export default function PieChartBody({ panel, rows, width, height }: Props) {
  const [hidden, setHidden] = useState<Record<string, boolean>>({})
  const [hover, setHover] = useState<number>()
  const options = (panel.options || {}) as any
  const donut = (options.pieType || 'donut') !== 'pie'
  const legend = options.legend || {}
  const showLegend = legend.showLegend !== false
  const displayMode = legend.displayMode === 'list' ? 'list' : 'table'
  const placement = legend.placement === 'bottom' ? 'bottom' : 'right'
  const legendValues: string[] = Array.isArray(legend.values) ? legend.values : []
  const showPercentCol = legendValues.includes('percent') && !legendValues.includes('value')
  const showNameCol = legendValues.includes('name')
  const labels: string[] = Array.isArray(options.displayLabels) ? options.displayLabels : []

  const visible = useMemo(
    () => rows.filter((r) => r.value !== null && Number.isFinite(r.value) && (r.value as number) > 0 && !hidden[r.name]),
    [rows, hidden],
  )
  const total = visible.reduce((sum, r) => sum + (r.value as number), 0)

  const slices = useMemo<Slice[]>(() => {
    if (!total) return []
    let acc = -Math.PI / 2
    return visible.map((r, i) => {
      const value = r.value as number
      const ratio = value / total
      const slice: Slice = {
        ...r, value, ratio, start: acc, end: acc + ratio * Math.PI * 2,
        color: pieColor(r.props, value, i),
        gradient: `piegrad-${i}-${r.name.replace(/[^\w-]/g, '_')}`,
      }
      acc += ratio * Math.PI * 2
      return slice
    })
  }, [visible, total])

  if (!rows.length) return <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="无数据" />
  if (!total) {
    return (
      <div className="dash-center">
        <span className="dash-pie-empty">无正值数据</span>
      </div>
    )
  }

  const legendW = showLegend && placement === 'right' ? Math.min(Math.max(96, width * 0.46), 240) : 0
  const chartW = showLegend && placement === 'right' ? Math.max(60, width - legendW - 12) : width
  const chartH = showLegend && placement === 'bottom' ? Math.max(60, height - 46) : height
  const size = Math.max(56, Math.min(chartW, chartH))
  const outer = size / 2 - 2
  const inner = donut ? outer * (2 / 3) : 0
  const cx = size / 2
  const cy = size / 2
  const pct = (v: number) => `${formatValue((v / total) * 100, 'percent')}`

  const legendTable = (
    <div className={`dash-pie-legend${displayMode === 'list' ? ' list' : ''}`}>
      {displayMode === 'table' ? (
        <table>
          <thead>
            <tr>
              {showNameCol && <th />}
              <th>{showPercentCol ? 'Percent' : 'Value'}</th>
            </tr>
          </thead>
          <tbody>
            {rows.map((r) => (
              <tr key={r.name} className={hidden[r.name] ? 'is-off' : undefined}
                onClick={() => setHidden((prev) => ({ ...prev, [r.name]: !prev[r.name] }))}
                title={`${r.name} · 点击隐藏/显示`}>
                <td>
                  <span className="dash-pie-swatch" style={{ background: pieColor(r.props, r.value, rows.indexOf(r)) }} />
                  <span className="dash-pie-label">{r.props.displayName || r.name}</span>
                </td>
                <td className="dash-pie-val">
                  {showPercentCol
                    ? (r.value !== null && total ? pct(r.value) : r.text)
                    : (r.value === null ? r.text : formatValue(r.value, r.props.unit, r.props.decimals))}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      ) : (
        rows.map((r) => (
          <div key={r.name} className={`dash-pie-list-row${hidden[r.name] ? ' is-off' : ''}`}
            onClick={() => setHidden((prev) => ({ ...prev, [r.name]: !prev[r.name] }))}>
            <span className="dash-pie-swatch" style={{ background: pieColor(r.props, r.value, rows.indexOf(r)) }} />
            <span className="dash-pie-label">{r.props.displayName || r.name}</span>
            <span className="dash-pie-val">{r.value === null ? r.text : formatValue(r.value, r.props.unit, r.props.decimals)}</span>
          </div>
        ))
      )}
    </div>
  )

  const hoverSlice = hover !== undefined ? slices[hover] : undefined

  return (
    <div className={`dash-pie ${placement}`}>
      <div className="dash-pie-chart" style={{ width: showLegend && placement === 'right' ? undefined : '100%' }}>
        <div className="dash-pie-plot" style={{ width: size, height: size }}>
          <svg viewBox={`0 0 ${size} ${size}`} width={size} height={size} role="img" aria-label="饼图">
            <defs>
              {slices.map((s) => (
                <radialGradient key={s.gradient} id={s.gradient} gradientUnits="userSpaceOnUse" cx={cx} cy={cy} r={outer}>
                  <stop offset={inner > 0 ? inner / outer : 0} stopColor={shade(s.color, 0.74)} />
                  <stop offset="1" stopColor={shade(s.color, 0.92)} />
                </radialGradient>
              ))}
            </defs>
            {slices.length === 1 ? (
              <path d={arcPath(cx, cy, outer, inner, 1, -Math.PI / 2)} fill={`url(#${slices[0].gradient})`}
                stroke="#fff" strokeWidth={1} onMouseEnter={() => setHover(0)} onMouseLeave={() => setHover(undefined)} />
            ) : (
              slices.map((s, i) => (
                <path key={s.name} d={arcPath(cx, cy, outer, inner, s.ratio, s.start)}
                  fill={`url(#${s.gradient})`} stroke="#fff" strokeWidth={1}
                  className={hover === i ? 'is-hover' : undefined}
                  onMouseEnter={() => setHover(i)} onMouseLeave={() => setHover(undefined)}>
                  <title>{`${s.name}: ${formatValue(s.value, s.props.unit, s.props.decimals)} (${pct(s.value)})`}</title>
                </path>
              ))
            )}
            {labels.length > 0 && slices.map((s, i) => {
              if (s.ratio < 0.06) return null
              const mid = (s.start + s.end) / 2
              const [x, y] = point(cx, cy, inner > 0 ? (outer + inner) / 2 : outer * 0.62, mid)
              const text = labels
                .map((k) => (k === 'name' ? (s.props.displayName || s.name) : k === 'percent' ? pct(s.value) : formatValue(s.value, s.props.unit, s.props.decimals)))
                .join(' ')
              return (
                <text key={`l-${i}`} x={x} y={y} textAnchor="middle" dominantBaseline="middle"
                  className="dash-pie-label-text" fontSize={Math.max(9, Math.min(13, size / 18))}>
                  {text}
                </text>
              )
            })}
          </svg>
          {hoverSlice && (
            <div className="dash-pie-tip">
              <span className="dash-pie-swatch" style={{ background: hoverSlice.color }} />
              <strong>{hoverSlice.props.displayName || hoverSlice.name}</strong>
              <span>{formatValue(hoverSlice.value, hoverSlice.props.unit, hoverSlice.props.decimals)}</span>
              <span className="dash-pie-tip-pct">{pct(hoverSlice.value)}</span>
            </div>
          )}
        </div>
      </div>
      {showLegend && legendTable}
    </div>
  )
}