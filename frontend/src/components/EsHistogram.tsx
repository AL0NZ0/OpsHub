import { useRef, useState } from 'react'
import dayjs from 'dayjs'

export interface TimeBounds {
  start: number
  end: number
}

interface Props {
  data: { intervalMs: number; buckets: { time: number; count: number }[] }
  bounds: TimeBounds
  onZoom: (bounds: TimeBounds) => void
}

function intervalLabel(ms: number) {
  for (const [duration, label] of [[86400000, '天'], [3600000, '小时'], [60000, '分钟'], [1000, '秒']] as const) {
    if (ms && ms % duration === 0) return `${ms / duration} ${label}`
  }
  return `${ms} 毫秒`
}

export default function EsHistogram({ data, bounds, onZoom }: Props) {
  const drag = useRef<number>()
  const [over, setOver] = useState<number>()
  const { start, end } = bounds
  const { intervalMs, buckets } = data
  const span = end - start
  if (!buckets?.length || !intervalMs || span <= 0) return null
  const peak = buckets.reduce((highest, b) => Math.max(highest, b.count), 1)
  const format = span >= 86400000 ? 'MM-DD HH:mm' : span < 60000 ? 'HH:mm:ss.SSS' : 'HH:mm:ss'
  // ES rounds the first bucket down to an interval boundary. Clip both edges
  // against the absolute query range for consistent tick labels and drag selection.
  const at = (time: number) => Math.min(100, Math.max(0, (time - start) * 100 / span))
  const bucketAt = (target: HTMLElement, x: number) => {
    const { left, width } = target.getBoundingClientRect()
    const time = start + (x - left) * span / width
    const i = buckets.findIndex(b => time < b.time + intervalMs)
    return i < 0 ? buckets.length - 1 : i
  }
  const range = (a: number, b: number) => ({
    start: Math.max(start, buckets[Math.min(a, b)].time),
    end: Math.min(end, buckets[Math.max(a, b)].time + intervalMs),
  })
  const zoom = (a: number, b: number) => {
    const next = range(a, b)
    if (next.start < next.end && next.end - next.start < end - start) onZoom(next)
  }
  const label = (i: number) => {
    const segment = range(i, i)
    return `${dayjs(segment.start).format(format)} – ${dayjs(segment.end).format(format)} · ${buckets[i].count.toLocaleString()} 条`
  }
  const reset = () => { drag.current = undefined; setOver(undefined) }
  const first = drag.current ?? over
  return <section className="es-histogram" aria-label="日志时间分布">
    <div className="es-hist-caption">
      <span>每柱 {intervalLabel(intervalMs)}</span>
      <span>{over !== undefined && buckets[over] ? label(over) : '点击或拖选时间柱缩小范围'}</span>
    </div>
    <div className="es-plot">
      <div className="es-scale"><span>{peak.toLocaleString()}</span><span>0</span></div>
      <div className="es-bars" onPointerLeave={() => { if (drag.current === undefined) setOver(undefined) }}
        onPointerCancel={reset} onLostPointerCapture={reset}
        onPointerMove={e => {
          if (drag.current === undefined) return
          setOver(bucketAt(e.currentTarget, e.clientX))
        }}
        onPointerUp={e => {
          if (drag.current === undefined) return
          zoom(drag.current, bucketAt(e.currentTarget, e.clientX))
          reset()
        }}>
        {buckets.map((bucket, i) => (
          <button key={bucket.time} className="es-bar" aria-label={label(i)} disabled={buckets.length < 2}
            style={{ left: `${at(bucket.time)}%`, width: `${at(bucket.time + intervalMs) - at(bucket.time)}%` }}
            tabIndex={i === 0 ? 0 : -1}
            onKeyDown={e => {
              const target = e.key === 'ArrowLeft' ? e.currentTarget.previousElementSibling :
                e.key === 'ArrowRight' ? e.currentTarget.nextElementSibling : null
              if (target instanceof HTMLButtonElement) { e.preventDefault(); target.focus() }
            }}
            data-in-range={first !== undefined && over !== undefined && Math.min(first, over) <= i && i <= Math.max(first, over)}
            onPointerDown={e => {
              if (e.button !== 0 || !e.isPrimary) return
              drag.current = i
              e.currentTarget.parentElement?.setPointerCapture(e.pointerId)
              setOver(i)
            }}
            onClick={e => { if (e.detail === 0) zoom(i, i) }}
            onPointerEnter={() => setOver(i)} onFocus={() => setOver(i)} onBlur={() => setOver(undefined)}>
            <i style={{ height: bucket.count ? `max(2px, ${100 * bucket.count / peak}%)` : '0' }} />
          </button>
        ))}
      </div>
      <div className="es-axis">
        {[0, 1, 2, 3, 4].map(n => <span key={n} style={{ left: `${n * 25}%` }}>{dayjs(start + span * n / 4).format(format)}</span>)}
      </div>
    </div>
  </section>
}
