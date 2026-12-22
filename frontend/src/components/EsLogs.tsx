import { useLayoutEffect, useMemo, useRef, useState } from 'react'
import { Alert, AutoComplete, Button, Drawer, Empty, Input, Popover, Select, Spin, Tabs } from 'antd'
import { BarsOutlined, LeftOutlined, MinusCircleOutlined, PlusCircleOutlined, PlusOutlined, RightOutlined } from '@ant-design/icons'
import dayjs from 'dayjs'
import CopyButton from './CopyButton'
import LoadError from './LoadError'
import { useRemote } from '../hooks'
import { esApi, type ESFilter, type ESLog } from '../api/elasticsearch'

const fieldPattern = /^[a-zA-Z0-9_@][a-zA-Z0-9_@.-]*$/
const validField = (field: string) => field.length <= 128 && fieldPattern.test(field) && !field.includes('..') && !field.endsWith('.')
type Add = (condition: ESFilter) => void

export function valueOfField(source: ESLog['source'], field: string): unknown {
  if (Object.prototype.hasOwnProperty.call(source, field)) return source[field]
  return field.split('.').reduce<unknown>((obj, key) =>
    obj && typeof obj === 'object' && Object.prototype.hasOwnProperty.call(obj, key)
      ? (obj as Record<string, unknown>)[key] : undefined, source)
}

function display(value: unknown): string {
  if (value == null) return ''
  return typeof value === 'object' ? JSON.stringify(value) : String(value)
}

// Preserve nested documents for the JSON view, but use dotted paths for field queries.
function fieldsOf(source: ESLog['source']) {
  const fields = new Map<string, unknown>()
  function walk(obj: Record<string, unknown>, prefix: string, depth: number) {
    for (const [key, value] of Object.entries(obj)) {
      if (fields.size >= 256) return
      const field = prefix + key
      if (value && typeof value === 'object' && !Array.isArray(value) && depth < 6) {
        walk(value as Record<string, unknown>, field + '.', depth + 1)
      } else if (!fields.has(field) || !depth) fields.set(field, value)
    }
  }
  walk(source, '', 0)
  return fields
}

const commonFields = ['host', 'host_ip', 'ident', 'pri', 'pid', 'time', 'filebeat_time', '@version']
// presentFields 返回当前结果中实际出现的字段（含嵌套点号路径），供「搜索字段」下拉选择。
export function presentFields(items: ESLog[], timeField: string) {
  const names = new Set<string>()
  for (const item of items) {
    for (const field of fieldsOf(item.source).keys()) {
      if (validField(field) && field !== timeField) names.add(field)
      if (names.size >= 256) break
    }
    if (names.size >= 256) break
  }
  return [...names].sort((a, b) => a.localeCompare(b))
}
export function availableFields(items: ESLog[], timeField: string, messageField: string) {
  const names = new Set<string>()
  for (const item of items) {
    for (const field of fieldsOf(item.source).keys()) {
      if (validField(field)) names.add(field)
      if (names.size >= 256) break
    }
    if (names.size >= 256) break
  }
  return [...new Set([...commonFields.filter(f => names.has(f)), ...names, ...commonFields, timeField, messageField])]
}

export function AddFilter({ fields, onAdd, onOpen, open }: {
  fields: string[]; onAdd: Add; open: boolean; onOpen: (value: boolean) => void
}) {
  const [field, setField] = useState('')
  const [value, setValue] = useState('')
  const [exclude, setExclude] = useState(false)
  const [error, setError] = useState('')
  const submit = () => {
    if (!validField(field.trim())) return setError('请输入字段名，嵌套字段可用点号分隔。')
    if (!value.trim()) return setError('请输入筛选值。')
    onAdd({ field: field.trim(), value: value.trim(), exclude })
    onOpen(false)
  }
  return (
    <Popover trigger="click" open={open} placement="bottomLeft" onOpenChange={v => {
      if (v) { setField(''); setValue(''); setExclude(false); setError('') }
      onOpen(v)
    }} title="添加字段条件" content={
      <div className="es-filter-form">
        <div>
          <AutoComplete className="es-field-name" value={field} onChange={setField} placeholder="字段名，如 ident"
            aria-label="筛选字段" options={fields.map(value => ({ value }))}
            filterOption={(q, option) => !!option?.value.toLowerCase().includes(q.toLowerCase())} />
          <Select aria-label="筛选关系" value={exclude ? 'not' : 'in'} onChange={v => setExclude(v === 'not')}
            options={[{ value: 'in', label: '包含' }, { value: 'not', label: '排除' }]} />
        </div>
        <Input placeholder="输入字段值" autoComplete="off" aria-label="筛选值" value={value} maxLength={256}
          onChange={e => setValue(e.target.value)} onPressEnter={submit} />
        {error && <Alert type="error" message={error} />}
        <Button type="primary" onClick={submit}>应用筛选</Button>
      </div>
    }>
      <Button icon={<PlusOutlined />}>添加筛选</Button>
    </Popover>
  )
}

function filterable(value: unknown) {
  return value != null && typeof value !== 'object' && !!String(value).trim() && String(value).length <= 256
}

function FieldActions({ field, value, onAdd }: { field: string; value: string; onAdd: Add }) {
  return <>
    <Button size="small" type="text" title="只看此值" aria-label={`包含 ${field}`} icon={<PlusCircleOutlined />}
      onClick={() => onAdd({ field, value, exclude: false })} />
    <Button size="small" type="text" title="排除此值" aria-label={`排除 ${field}`} icon={<MinusCircleOutlined />}
      onClick={() => onAdd({ field, value, exclude: true })} />
  </>
}

export function FieldSummary({ items, fields, onAdd }: { items: ESLog[]; fields: string[]; onAdd: Add }) {
  const [open, setOpen] = useState(false)
  const [selected, setSelected] = useState('')
  const field = selected || fields[0]
  const summary = useMemo(() => {
    if (!open) return []
    const counts = new Map<string, number>()
    for (const item of items) {
      const raw = valueOfField(item.source, field)
      if (!filterable(raw)) continue
      const text = String(raw)
      counts.set(text, (counts.get(text) || 0) + 1)
    }
    return [...counts].sort((a, b) => b[1] - a[1]).slice(0, 10)
  }, [items, field, open])
  return (
    <Popover open={open} trigger="click" placement="bottomRight" onOpenChange={setOpen} title="本页高频值 · 前 10 项" content={
      <div className="es-field-summary">
        <Select showSearch aria-label="统计字段" value={field} onChange={setSelected} options={fields.map(value => ({ value }))}
          style={{ width: '100%', marginBottom: 8 }} />
        {summary.map(([value, count]) => <div key={value} className="es-field-stat">
          <div><i style={{ width: `${count * 100 / items.length}%` }} /><span title={value}>{value}</span><b>{count}</b></div>
          <FieldActions field={field} value={value} onAdd={v => { setOpen(false); onAdd(v) }} />
        </div>)}
        {!summary.length && <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="本页没有可筛选的短值" />}
      </div>
    }>
      <Button icon={<BarsOutlined />} disabled={!items.length} size="small">字段统计</Button>
    </Popover>
  )
}

// Escape user input and limit the number of highlighted fragments on very long records.
export function highlightPattern(keyword: string, mode: string) {
  const parts = mode === 'phrase' ? [keyword] : keyword.split(/\s+/).filter(Boolean).sort((a, b) => b.length - a.length)
  return keyword ? new RegExp('(' + parts.map(p => p.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')).join('|') + ')', 'ig') : undefined
}

export function Highlight({ text, pattern }: { text: string; pattern?: RegExp }) {
  if (!pattern) return <>{text}</>
  const tokens = text.slice(0, 2000).split(pattern, 61)
  return <>{tokens.map((t, i) => i % 2 ? <mark key={i}>{t}</mark> : t)}{text.slice(tokens.join('').length)}</>
}

interface LogProps {
  item: ESLog
  messageField: string
  pattern?: RegExp
}

export function LogRow({ item, messageField, pattern, onOpen, onAdd }: LogProps & { onOpen: () => void; onAdd: Add }) {
  const msg = display(valueOfField(item.source, messageField)) || JSON.stringify(item.source)
  const host = item.source.host
  const hostField = filterable(host) ? 'host' : 'host_ip'
  const origin = display(item.source[hostField]) || display(valueOfField(item.source, 'host.name'))
  const ident = display(item.source.ident)
  const pid = display(item.source.pid)
  return (
    <div className="es-log-row">
      <time>{dayjs(item.time).format('MM-DD HH:mm:ss.SSS')}</time>
      <div className="es-origin">
        {origin && filterable(item.source[hostField])
          ? <button title={`筛选 ${hostField} · ${origin}`} onClick={() => onAdd({ field: hostField, value: origin })}>{origin}</button>
          : <span title={origin || item.index}>{origin || item.index}</span>}
        {(ident || pid) && <small title={ident}>{ident}{pid && ` [${pid}]`}</small>}
      </div>
      <button className="es-message" onClick={onOpen}>
        <Highlight text={msg.length > 4000 ? msg.slice(0, 4000) + '…' : msg} pattern={pattern} />
      </button>
      <div className="es-row-actions">
        <CopyButton text={msg} tooltip="复制日志" />
        <Button type="text" size="small" icon={<RightOutlined />} aria-label="日志详情" title="日志详情" onClick={onOpen} />
      </div>
    </div>
  )
}

const identity = (row: ESLog) => JSON.stringify([row.index, row.id])

function LogContext({ dsId, item, host, messageField }: LogProps & { dsId: string; host: ESFilter }) {
  const current = useRef<HTMLDivElement>(null)
  const result = useRemote(JSON.stringify([dsId, item.index, item.id, item.time, host]), async signal => {
    const filter = { filters: [host], keyword: '', offset: 0 }
    const [before, after] = await Promise.all([
      item.time > 0 ? esApi.search(dsId, { ...filter, start: Math.max(0, item.time - 60000), end: item.time, order: 'desc', size: 25 }, signal) : null,
      esApi.search(dsId, { ...filter, start: item.time, end: Math.min(item.time + 60000, 253402300800000), order: 'asc', size: 26 }, signal),
    ])
    const seen = new Set([identity(item)])
    // A text mapping can match another host with the same tokens. Check the original value as well.
    const sameHost = (row: ESLog) => {
      const key = identity(row)
      if (seen.has(key) || valueOfField(row.source, host.field) !== host.value) return false
      seen.add(key)
      return true
    }
    const earlier = (before?.items || []).filter(sameHost).slice(0, 25).reverse()
    const later = after.items.filter(sameHost).slice(0, 25)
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
  return <div className="es-context">
    <div className="updated">{host.field} = {host.value} · 前后各 1 分钟，最多各 25 条，忽略其他筛选和关键词。</div>
    <LoadError {...result} />
    {result.loading && <Spin size="small" />}
    {result.data?.warnings.map(warning => <Alert key={warning} type="warning" showIcon message={warning} />)}
    {result.data?.rows.length === 1 && <div className="updated">时间范围内未找到其他同主机日志。</div>}
    <div className="es-context-list">
      {result.data?.rows.map(row => {
        const selected = row === item
        return <div className="es-context-row" key={identity(row)} ref={selected ? current : undefined} aria-current={selected}>
          <time>{dayjs(row.time).format('HH:mm:ss.SSS')}{selected && <strong>当前</strong>}</time>
          <span>{display(valueOfField(row.source, messageField)) || JSON.stringify(row.source)}</span>
        </div>
      })}
    </div>
  </div>
}

export function LogDetail({ dsId, item, position, count, onPosition, onAdd, messageField, pattern, onZoom }: LogProps & {
  dsId: string
  position: number; count: number; onPosition: (index: number) => void; onAdd: Add; onZoom: (time: number) => void
}) {
  const msg = display(valueOfField(item.source, messageField))
  const raw = JSON.stringify({ _index: item.index, _id: item.id, _source: item.source }, null, 2)
  const fields = fieldsOf(item.source)
  const host = ['host_ip', 'host.name', 'host'].map(field => ({ field, value: valueOfField(item.source, field) }))
    .find((f): f is ESFilter => typeof f.value === 'string' && filterable(f.value))
  return <Drawer open title="日志详情" width={730} onClose={() => onPosition(-1)}
    extra={<div className="es-row-actions">
      <Button aria-label="上一条" size="small" disabled={!position} icon={<LeftOutlined />} onClick={() => onPosition(position - 1)} />
      <span>{position + 1} / {count}</span>
      <Button aria-label="下一条" size="small" disabled={position >= count - 1} icon={<RightOutlined />} onClick={() => onPosition(position + 1)} />
    </div>}>
    <div className="es-detail">
      <div className="es-detail-head"><strong>{dayjs(item.time).format('YYYY-MM-DD HH:mm:ss.SSS')}</strong>
        <Button size="small" onClick={() => onZoom(item.time)}>定位前后 1 分钟</Button>
      </div>
      <div className="es-detail-id">{item.index} · {item.id}</div>
      {msg && <div className="es-detail-msg">
        <CopyButton text={msg} tooltip="复制消息" />
        <pre><Highlight text={msg} pattern={pattern} /></pre>
      </div>}
      <Tabs key={identity(item)} destroyOnHidden tabBarExtraContent={<CopyButton text={raw} type="default">复制 JSON</CopyButton>} items={[
        { key: 'fields', label: `字段 (${fields.size})`, children: <>
          {fields.size >= 256 && <Alert type="info" message="仅展示前 256 个字段，完整内容请查看 JSON。" />}
          {Array.from(fields).map(([field, value]) => <div key={field} className="es-detail-field">
            <strong>{field}</strong>
            <span>{value === null ? 'null' : display(value)}</span>
            <div className="es-row-actions">
              {validField(field) && filterable(value) && <FieldActions field={field} value={String(value)} onAdd={onAdd} />}
              <CopyButton text={value === null ? 'null' : display(value)} tooltip={`复制 ${field}`} />
            </div>
          </div>)}
        </> },
        ...(host ? [{ key: 'context', label: '同主机上下文', children: <LogContext dsId={dsId} item={item} host={host} messageField={messageField} /> }] : []),
        { key: 'raw', label: '原始 JSON', children: <pre className="es-raw">{raw}</pre> },
      ]} />
    </div>
  </Drawer>
}
