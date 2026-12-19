import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { Alert, AutoComplete, Button, Drawer, Empty, Popover, Select, Spin, Tabs, Tooltip } from 'antd'
import {
  LeftOutlined, MinusCircleOutlined, PlusCircleOutlined, PlusOutlined, RightOutlined,
} from '@ant-design/icons'
import dayjs from 'dayjs'
import CopyButton from './CopyButton'
import LoadError from './LoadError'
import { Highlight } from './EsLogs'
import { useRemote } from '../hooks'
import { lokiApi, type LokiLabelFilter, type LokiLog } from '../api/loki'

const labelNamePattern = /^[a-zA-Z_][a-zA-Z0-9_]*$/
export function validLabelName(label: string) {
  return labelNamePattern.test(label) && !label.startsWith('__')
}
const controlChars = /[\u0000-\u001f\u007f]/
const validLabelValue = (value: string) => value.length <= 256 && !!value.trim() && !controlChars.test(value)
type Add = (filter: LokiLabelFilter) => void

export function AddFilter({ dsId, labels, onAdd, onOpen, open }: {
  dsId: string
  labels: string[]
  onAdd: Add
  open: boolean
  onOpen: (value: boolean) => void
}) {
  const [label, setLabel] = useState('')
  const [value, setValue] = useState('')
  const [exclude, setExclude] = useState(false)
  const [error, setError] = useState('')
  const [values, setValues] = useState<string[]>([])
  const [loadingValues, setLoadingValues] = useState(false)

  useEffect(() => {
    const name = label.trim()
    if (!open || !validLabelName(name)) {
      setValues([])
      setLoadingValues(false)
      return
    }
    const controller = new AbortController()
    setLoadingValues(true)
    const timer = window.setTimeout(() => {
      lokiApi.labelValues(dsId, name, controller.signal)
        .then(list => { if (!controller.signal.aborted) setValues(list || []) })
        .catch(() => { if (!controller.signal.aborted) setValues([]) })
        .finally(() => { if (!controller.signal.aborted) setLoadingValues(false) })
    }, 250)
    return () => {
      window.clearTimeout(timer)
      controller.abort()
    }
  }, [open, dsId, label])

  const submit = () => {
    const name = label.trim()
    const text = value.trim()
    if (!validLabelName(name)) return setError('请输入标签名，需以字母或下划线开头，仅包含字母、数字和下划线。')
    if (!validLabelValue(text)) return setError('请输入标签值，不能为空或包含控制字符，最多 256 个字符。')
    onAdd({ label: name, value: text, exclude })
    onOpen(false)
  }

  return (
    <Popover trigger="click" open={open} placement="bottomLeft" onOpenChange={v => {
      if (v) { setLabel(''); setValue(''); setExclude(false); setError(''); setValues([]) }
      onOpen(v)
    }} title="添加标签过滤" content={
      <div className="es-filter-form">
        <div>
          <AutoComplete className="es-field-name" value={label} onChange={v => {
            setLabel(v)
            setValue('')
            setError('')
          }} placeholder="标签名，如 job"
            aria-label="标签名" options={labels.map(name => ({ value: name }))}
            filterOption={(q, option) => !!option?.value.toLowerCase().includes(q.toLowerCase())} />
          <Select aria-label="过滤关系" value={exclude ? 'not' : 'in'} onChange={v => setExclude(v === 'not')}
            options={[{ value: 'in', label: '包含' }, { value: 'not', label: '排除' }]} />
        </div>
        <AutoComplete value={value} onChange={setValue} placeholder={loadingValues ? '正在加载标签值…' : '输入或选择标签值'}
          aria-label="标签值" options={values.map(v => ({ value: v }))} maxLength={256}
          filterOption={(q, option) => !!option?.value.toLowerCase().includes(q.toLowerCase())}
          onKeyDown={e => { if (e.key === 'Enter') submit() }} />
        {error && <Alert type="error" message={error} />}
        <Button type="primary" onClick={submit}>应用过滤</Button>
      </div>
    }>
      <Button icon={<PlusOutlined />}>添加标签</Button>
    </Popover>
  )
}

function displayValue(value: string) {
  return value || '(空)'
}

function StreamTags({ stream, max, onAdd, onExclude }: {
  stream: Record<string, string>
  max?: number
  onAdd?: (filter: LokiLabelFilter) => void
  onExclude?: (filter: LokiLabelFilter) => void
}) {
  const entries = Object.entries(stream || {})
  if (!entries.length) return <span className="loki-no-label">无标签</span>
  const shown = max ? entries.slice(0, max) : entries
  return <>
    {shown.map(([label, value]) => onAdd ? (
      <Tooltip key={label} title={`筛选 ${label}="${value}"`}>
        <button type="button" className="loki-stream-tag" onClick={() => onAdd({ label, value, exclude: false })}>
          {label}=<b>{value || '(空)'}</b>
        </button>
      </Tooltip>
    ) : (
      <span key={label} className="loki-stream-tag">
        {label}=<b>{value || '(空)'}</b>
      </span>
    ))}
    {max && entries.length > max && (
      <Tooltip title={entries.slice(max).map(([k, v]) => `${k}=${v}`).join('\n')}>
        <small>+{entries.length - max}</small>
      </Tooltip>
    )}
    {onExclude && shown.map(([label, value]) => (
      <Button key={`exclude-${label}`} size="small" type="text" title="排除此标签值"
        aria-label={`排除 ${label}=${value}`} icon={<MinusCircleOutlined />}
        onClick={() => onExclude({ label, value, exclude: true })} />
    ))}
  </>
}

export function LokiRow({ item, pattern, onAdd, onOpen }: {
  item: LokiLog
  pattern?: RegExp
  onAdd: Add
  onOpen: () => void
}) {
  const line = item.line || ''
  return (
    <div className="es-log-row">
      <time>{dayjs(item.time).format('MM-DD HH:mm:ss.SSS')}</time>
      <div className="es-origin loki-stream-cell">
        <StreamTags stream={item.stream} max={2} onAdd={onAdd} />
      </div>
      <button className="es-message" onClick={onOpen}>
        <Highlight text={line.length > 4000 ? line.slice(0, 4000) + '…' : line} pattern={pattern} />
      </button>
      <div className="es-row-actions">
        <CopyButton text={line} tooltip="复制日志" />
        <Button type="text" size="small" icon={<RightOutlined />} aria-label="日志详情" title="日志详情" onClick={onOpen} />
      </div>
    </div>
  )
}

function StreamContext({ dsId, item }: { dsId: string; item: LokiLog }) {
  const current = useRef<HTMLDivElement>(null)
  const entries = Object.entries(item.stream || {})
  const filters = entries.slice(0, 12).map(([label, value]) => ({ label, value, exclude: false }))
  const tooMany = entries.length > 12
  const result = useRemote(tooMany ? null : JSON.stringify([dsId, item.id, item.time, item.stream]), async signal => {
    const base = { filters, keyword: '', mode: 'phrase' as const, offset: 0 }
    const [before, after] = await Promise.all([
      item.time > 0
        ? lokiApi.search(dsId, { ...base, start: Math.max(0, item.time - 60000), end: item.time, order: 'desc', size: 25 }, signal)
        : null,
      lokiApi.search(dsId, {
        ...base, start: item.time, end: Math.min(item.time + 60000, 253402300800000), order: 'asc', size: 26,
      }, signal),
    ])
    const seen = new Set([item.id])
    const unique = (row: LokiLog) => {
      if (seen.has(row.id)) return false
      seen.add(row.id)
      return true
    }
    const earlier = (before?.items || []).filter(unique).slice(0, 25).reverse()
    const later = after.items.filter(unique).slice(0, 25)
    return {
      rows: [...earlier, item, ...later],
      warnings: [...new Set([...(before?.warnings || []), ...(after.warnings || [])])],
    }
  })
  useLayoutEffect(() => {
    const row = current.current
    const container = row?.parentElement
    if (row && container) container.scrollTop = row.offsetTop - (container.clientHeight - row.offsetHeight) / 2
  }, [result.data])
  const streamText = Object.entries(item.stream || {}).map(([k, v]) => `${k}="${v}"`).join(', ') || '（无标签）'
  return <div className="es-context">
    <div className="updated">同一数据流 {'{'} {streamText} {'}'} · 前后各 1 分钟，最多各 25 条，忽略关键词。</div>
    <LoadError {...result} />
    {tooMany && <div className="updated">该日志包含超过 12 个流标签，无法按完整数据流查询上下文。</div>}
    {result.loading && <Spin size="small" />}
    {result.data?.warnings.map(warning => <Alert key={warning} type="warning" showIcon message={warning} />)}
    {result.data?.rows.length === 1 && <div className="updated">时间范围内未找到同一数据流的其他日志。</div>}
    <div className="es-context-list">
      {result.data?.rows.map(row => {
        const selected = row.id === item.id
        return <div className="es-context-row" key={row.id} ref={selected ? current : undefined} aria-current={selected}>
          <time>{dayjs(row.time).format('HH:mm:ss.SSS')}{selected && <strong>当前</strong>}</time>
          <span>{row.line}</span>
        </div>
      })}
    </div>
  </div>
}

export function LokiLogDetail({ dsId, item, position, count, onPosition, onAdd, pattern, onZoom }: {
  dsId: string
  item: LokiLog
  position: number
  count: number
  onPosition: (index: number) => void
  onAdd: Add
  pattern?: RegExp
  onZoom: (time: number) => void
}) {
  const line = item.line || ''
  const entries = Object.entries(item.stream || {})
  const raw = JSON.stringify({ id: item.id, time: item.time, stream: item.stream, line: item.line }, null, 2)
  return <Drawer open title="日志详情" width={730} onClose={() => onPosition(-1)}
    extra={<div className="es-row-actions">
      <Button aria-label="上一条" size="small" disabled={!position} icon={<LeftOutlined />} onClick={() => onPosition(position - 1)} />
      <span>{position + 1} / {count}</span>
      <Button aria-label="下一条" size="small" disabled={position >= count - 1} icon={<RightOutlined />} onClick={() => onPosition(position + 1)} />
    </div>}>
    <div className="es-detail loki-detail">
      <div className="es-detail-head"><strong>{dayjs(item.time).format('YYYY-MM-DD HH:mm:ss.SSS')}</strong>
        <Button size="small" onClick={() => onZoom(item.time)}>定位前后 1 分钟</Button>
      </div>
      <div className="es-detail-id mono">{item.id}</div>
      <div className="loki-detail-stream">
        <StreamTags stream={item.stream} />
        {!!entries.length && <CopyButton text={entries.map(([k, v]) => `${k}="${v}"`).join(', ')} tooltip="复制流标签" />}
      </div>
      {line && <div className="es-detail-msg">
        <CopyButton text={line} tooltip="复制日志" />
        <pre><Highlight text={line} pattern={pattern} /></pre>
      </div>}
      <Tabs key={item.id} destroyOnHidden tabBarExtraContent={<CopyButton text={raw} type="default">复制 JSON</CopyButton>} items={[
        {
          key: 'labels', label: `流标签 (${entries.length})`, children: entries.length ? <>
            {entries.map(([label, value]) => <div key={label} className="es-detail-field">
              <strong>{label}</strong>
              <span>{displayValue(value)}</span>
              <div className="es-row-actions">
                {validLabelName(label) && validLabelValue(value) && <>
                  <Button size="small" type="text" title="只看此标签值" aria-label={`包含 ${label}=${value}`}
                    icon={<PlusCircleOutlined />} onClick={() => onAdd({ label, value, exclude: false })} />
                  <Button size="small" type="text" title="排除此标签值" aria-label={`排除 ${label}=${value}`}
                    icon={<MinusCircleOutlined />} onClick={() => onAdd({ label, value, exclude: true })} />
                </>}
                <CopyButton text={value} tooltip={`复制 ${label}`} />
              </div>
            </div>)}
          </> : <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="该日志没有流标签" />,
        },
        { key: 'context', label: '同数据流上下文', children: <StreamContext dsId={dsId} item={item} /> },
        { key: 'raw', label: '原始 JSON', children: <pre className="es-raw">{raw}</pre> },
      ]} />
    </div>
  </Drawer>
}
