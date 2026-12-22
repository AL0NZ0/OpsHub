import { useMemo, useState } from 'react'
import { Alert, Button, Empty, Input, Pagination, Popover, Select, Spin, Tag, message } from 'antd'
import {
  ClockCircleOutlined, DatabaseOutlined, DownloadOutlined, ReloadOutlined, RollbackOutlined,
  SearchOutlined, SortAscendingOutlined, SortDescendingOutlined,
} from '@ant-design/icons'
import dayjs from 'dayjs'
import type { DataSource } from '../api'
import { esApi, type ESFilter, type ESLog, type ESSearchRequest } from '../api/elasticsearch'
import { useRemote } from '../hooks'
import EsHistogram, { type TimeBounds } from './EsHistogram'
import { AddFilter, availableFields, FieldSummary, highlightPattern, LogDetail, LogRow, presentFields } from './EsLogs'
import LoadError from './LoadError'
import './es-workbench.css'

const ranges = [
  { label: '最近 5 分钟', value: 5 }, { label: '最近 15 分钟', value: 15 }, { label: '最近 1 小时', value: 60 },
  { label: '最近 6 小时', value: 360 }, { label: '最近 24 小时', value: 1440 }, { label: '最近 7 天', value: 10080 },
]
const modes = [
  { label: '匹配短语', value: 'phrase' }, { label: '全部词', value: 'all' }, { label: '任意词', value: 'any' },
]
const refreshOptions = [
  { label: '自动刷新关', value: 0 }, { label: '每 15 秒', value: 15 }, { label: '每 30 秒', value: 30 },
  { label: '每 1 分钟', value: 60 }, { label: '每 5 分钟', value: 300 },
]
function recent(minutes: number): TimeBounds {
  const end = Date.now()
  return { start: end - minutes * 60000, end }
}
function initial(): Required<ESSearchRequest> {
  return { ...recent(15), keyword: '', mode: 'phrase', field: '', order: 'desc', filters: [], offset: 0, size: 100 }
}

function download(items: ESLog[]) {
  const content = items.map(item => JSON.stringify(item)).join('\n') + '\n'
  const a = document.createElement('a')
  a.href = URL.createObjectURL(new Blob([content], { type: 'application/x-ndjson;charset=utf-8' }))
  a.download = `logs-${dayjs().format('YYYYMMDD-HHmmss')}.jsonl`
  a.click()
  window.setTimeout(() => URL.revokeObjectURL(a.href), 1000)
}

export function CustomRange({ bounds, onChange, active }: {
  bounds: TimeBounds; onChange: (value: TimeBounds) => void; active: boolean
}) {
  const [open, setOpen] = useState(false)
  const [start, setStart] = useState('')
  const [end, setEnd] = useState('')
  const apply = () => {
    const from = new Date(start).getTime()
    const to = new Date(end).getTime()
    if (!Number.isFinite(from) || !Number.isFinite(to) || from <= 0 || from >= to) return message.warning('开始时间需早于结束时间')
    if (to - from > 7 * 86400000) return message.warning('查询范围不能超过 7 天')
    onChange({ start: from, end: to })
    setOpen(false)
  }
  return <Popover trigger="click" placement="bottomRight" open={open} onOpenChange={value => {
    if (value) {
      setStart(dayjs(bounds.start).format('YYYY-MM-DDTHH:mm:ss'))
      setEnd(dayjs(bounds.end).format('YYYY-MM-DDTHH:mm:ss'))
    }
    setOpen(value)
  }} title="自定义本地时间 · 最长 7 天" content={
    <div className="es-filter-form">
      <label>开始时间<Input type="datetime-local" step="1" value={start} onChange={e => setStart(e.target.value)} /></label>
      <label>结束时间（不含）<Input type="datetime-local" step="1" value={end} onChange={e => setEnd(e.target.value)} /></label>
      <Button type="primary" onClick={apply}>应用时间</Button>
    </div>
  }>
    <Button type={active ? 'primary' : 'default'} ghost={active} icon={<ClockCircleOutlined />}>自定义</Button>
  </Popover>
}

export default function EsWorkbench({ ds }: { ds: DataSource }) {
  const index = ds.extra?.indexPattern || 'dw_syslog_*'
  const timeField = ds.extra?.timeField || '@timestamp'
  const messageField = ds.extra?.messageField || 'message'
  const [query, setQuery] = useState(initial)
  const [draft, setDraft] = useState('')
  const [quick, setQuick] = useState(15)
  const [restore, setRestore] = useState<{ bounds: TimeBounds; quick: number }>()
  const [refresh, setRefresh] = useState(0)
  const [filterOpen, setFilterOpen] = useState(false)
  // A refresh already in flight can finish while the drawer is open.
  const [detail, setDetail] = useState<{ rows: ESLog[]; position: number }>()
  const [wrap, setWrap] = useState(true)
  const pending = draft.trim() !== query.keyword
  const live = refresh && quick && !query.offset && !filterOpen && !detail && !pending ? refresh : 0

  // Capture absolute bounds on every successful request. Page changes reuse those bounds.
  const result = useRemote(JSON.stringify([ds.id, query]), async signal => {
    const bounds = live ? recent(quick) : { start: query.start, end: query.end }
    const response = await esApi.search(ds.id, { ...query, ...bounds }, signal)
    return { ...response, bounds }
  }, live)
  const { data, loading, error } = result
  const items = data?.items || []
  const bounds = data?.bounds || { start: query.start, end: query.end }
  const fields = useMemo(() => availableFields(items, timeField, messageField), [items, timeField, messageField])
  const searchFields = useMemo(() => {
    const options = [
      { label: `消息字段（${messageField}）`, value: '' },
      { label: '全部字段（多字段）', value: '*' },
    ]
    for (const field of presentFields(items, timeField)) {
      if (field !== messageField) options.push({ label: field, value: field })
    }
    if (query.field && query.field !== '*' && !options.some(option => option.value === query.field)) {
      options.push({ label: query.field, value: query.field })
    }
    return options
  }, [items, timeField, messageField, query.field])
  const searchLabel = query.field === '*' ? '全部字段' : (query.field || messageField)
  const pattern = useMemo(() => highlightPattern(query.keyword, query.mode), [query.keyword, query.mode])

  const run = (changes: Partial<ESSearchRequest> = {}, range = quick) => {
    const next = { ...query, ...(range ? recent(range) : bounds), keyword: draft.trim(), offset: 0, ...changes }
    setDetail(undefined)
    setQuick(range)
    if (JSON.stringify(next) === JSON.stringify(query)) void result.reload()
    else setQuery(next)
  }
  const add = (value: ESFilter) => {
    const remaining = query.filters.filter(f => f.field !== value.field || f.value !== value.value)
    if (remaining.length >= 12) return message.warning('最多可添加 12 条筛选条件')
    run({ filters: [...remaining, value] })
  }
  const changeTime = (next: TimeBounds) => {
    setRestore(undefined)
    setRefresh(0)
    run(next, 0)
  }
  const zoom = (next: TimeBounds) => {
    setRestore(restore || { quick, bounds })
    setRefresh(0)
    run(next, 0)
  }
  const reset = () => {
    setQuery(initial())
    setRestore(undefined)
    setQuick(15)
    setRefresh(0)
    setDraft('')
    setDetail(undefined)
  }

  return (
    <div className="es-workbench">
      <div className="page-card es-controls">
        <div className="es-head">
          <div className="es-index"><DatabaseOutlined /> <b>{index}</b><span>{timeField}</span></div>
          <div className="es-time">
            <Select aria-label="时间范围" value={quick || undefined} placeholder="固定时间" options={ranges}
              onChange={minutes => { setRestore(undefined); run({}, minutes) }} />
            <CustomRange bounds={bounds} onChange={changeTime} active={!quick} />
            <Select aria-label="自动刷新" value={refresh} options={refreshOptions} disabled={!quick}
              onChange={seconds => { setRefresh(seconds); if (seconds) run() }} />
          </div>
        </div>
        <div className="es-search">
          <div className="es-input">
            <Select aria-label="搜索字段" className="es-field-select" value={query.field} options={searchFields}
              popupMatchSelectWidth={false} title="选择关键词搜索的字段；全部字段会同时检索所有映射字段"
              onChange={field => run({ field })} />
            <Select aria-label="匹配方式" value={query.mode} options={modes}
              onChange={mode => run({ mode })} />
            <Input aria-label="日志关键词" value={draft} allowClear autoComplete="off" maxLength={256}
              placeholder={`搜索 ${searchLabel}，留空查询全部日志`}
              onChange={e => setDraft(e.target.value)} onPressEnter={() => run()} />
          </div>
          <AddFilter onAdd={add} fields={fields} open={filterOpen} onOpen={setFilterOpen} />
          <Button type="primary" icon={<SearchOutlined />} onClick={() => run()}>查询日志</Button>
          <Button icon={<ReloadOutlined />} onClick={reset}>重置</Button>
        </div>
        {!!query.filters.length && <div className="es-chips">
          {query.filters.map(({ field, value, exclude }, i) =>
            <Tag key={JSON.stringify([field, value, exclude])} color={exclude ? 'volcano' : 'blue'} closable
              onClose={e => { e.preventDefault(); run({ filters: query.filters.filter((_, j) => i !== j) }) }}>
              <span title={value}>{field} {exclude ? '排除' : '包含'} {value}</span>
            </Tag>)}
        </div>}
        {pending && <div className="updated">关键词尚未应用，按 Enter 查询。</div>}
        {!!refresh && !live && <div className="updated">已暂停自动刷新{query.offset > 0 && '，回到第一页后恢复'}。</div>}
      </div>

      <LoadError {...result} />
      {error && !data && query.size > 20 && <div>
        <Button size="small" onClick={() => run({ size: 20 })}>每页 20 条重试</Button>
      </div>}
      {data?.warnings?.map((warning, i) => <Alert type="warning" showIcon message={warning} key={i} />)}
      {data && <div className="page-card es-chart-card">
        <div className="es-head">
          <div className="es-result-count">
            <strong>日志分布</strong>
            <b>{data.relation === 'gte' && '≥ '}{data.total.toLocaleString()}</b> 条
            <span className="updated">ES 耗时 {data.took.toLocaleString()} ms</span>
          </div>
          <div className="es-scope">
            <span>{dayjs(bounds.start).format('YYYY-MM-DD HH:mm:ss')} – {dayjs(bounds.end).format('YYYY-MM-DD HH:mm:ss')}</span>
            {restore && <Button size="small" type="link" icon={<RollbackOutlined />} onClick={() => {
              run(restore.bounds, restore.quick)
              setRestore(undefined)
            }}>还原时间</Button>}
          </div>
        </div>
        <EsHistogram data={data} bounds={bounds} onZoom={zoom} />
      </div>}

      {loading && !data && <div className="page-card query-spin"><Spin /> 正在查询日志…</div>}
      {data && <div className="page-card es-results">
        <div className="es-head">
          <strong>日志明细</strong>
          <div className="es-tools">
            <FieldSummary fields={fields} items={items} onAdd={add} />
            <Button size="small" onClick={() => setWrap(v => !v)}>{wrap ? '单行显示' : '自动换行'}</Button>
            <Button size="small" icon={<DownloadOutlined />} disabled={!items.length || loading || !!error}
              title="导出当前页完整日志为 JSONL" onClick={() => download(items)}>导出本页</Button>
          </div>
        </div>
        <div className={`es-scroll ${wrap ? '' : 'es-nowrap'}`}>
          <div className="es-row-header">
            <button title="切换时间排序" onClick={() => run({ ...bounds, order: query.order === 'desc' ? 'asc' : 'desc' })}>
              时间 · {query.order === 'desc' ? <>最新在前 <SortDescendingOutlined /></> : <>最早在前 <SortAscendingOutlined /></>}
            </button>
            <span>主机 / 来源</span>
            <span>日志内容</span>
          </div>
          {!items.length && <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="该时间段内没有匹配的日志，可调整时间范围或筛选条件。" />}
          {items.map((item, i) => <LogRow key={`${item.index}/${item.id}`} item={item} messageField={messageField}
            pattern={pattern} onAdd={add} onOpen={() => setDetail({ rows: items, position: i })} />)}
        </div>
        <div className="es-footer">
          <span className="updated">
            {items.length ? `本页 ${query.offset + 1} – ${query.offset + items.length} 条` : '本页 0 条'}
            {(data.total > 10000 || data.relation === 'gte') && ' · 仅支持前 10,000 条，请缩小时间范围'}
          </span>
          <Pagination size="small" current={1 + query.offset / query.size} pageSize={query.size}
            total={Math.min(data.total, 10000)} showSizeChanger pageSizeOptions={[20, 50, 100, 200]}
            showLessItems responsive onChange={(page, size) => {
              setQuery({ ...query, ...bounds, size, offset: query.size === size ? (page - 1) * size : 0 })
            }} />
        </div>
      </div>}
      {detail && <LogDetail dsId={ds.id} item={detail.rows[detail.position]} count={detail.rows.length} position={detail.position} messageField={messageField}
        pattern={pattern} onPosition={position => setDetail(position < 0 ? undefined : { ...detail, position })} onAdd={add}
        onZoom={time => zoom({ start: Math.max(0, time - 60000), end: Math.min(253402300800000, time + 60000) })} />}
    </div>
  )
}
