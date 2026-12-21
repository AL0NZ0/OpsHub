import { useEffect, useMemo, useRef, useState } from 'react'
import { Alert, Button, Drawer, Empty, Grid, Input, Popconfirm, Select, Spin, Switch, Table, Tabs, Tag, message } from 'antd'
import { CheckCircleOutlined, ClockCircleOutlined, CloseCircleOutlined, CopyOutlined, HistoryOutlined, LoadingOutlined, PlayCircleOutlined, ReloadOutlined, StopOutlined } from '@ant-design/icons'
import dayjs from 'dayjs'
import { Link } from 'react-router-dom'
import { automation, type Catalog, type Event, type Job, type State, type Summary } from '../../api/ansible'
import { useRemote } from '../../hooks'
import LoadError from '../../components/LoadError'
import type { Preset } from './Run'
import { can } from '../../auth'

const states = {
  queued: { name: '排队中', color: 'default', icon: <ClockCircleOutlined /> },
  running: { name: '执行中', color: 'processing', icon: <LoadingOutlined /> },
  success: { name: '成功', color: 'success', icon: <CheckCircleOutlined /> },
  failed: { name: '失败', color: 'error', icon: <CloseCircleOutlined /> },
  timeout: { name: '超时', color: 'warning', icon: <ClockCircleOutlined /> },
  cancelled: { name: '已取消', color: 'default', icon: <StopOutlined /> },
}
const active = (state: State) => state === 'queued' || state === 'running'
const date = (s: string) => dayjs(s).format('YYYY-MM-DD HH:mm:ss')
function Badge({ state, cancelRequested }: Pick<Job, 'state' | 'cancelRequested'>) {
  if (cancelRequested && state === 'running') return <Tag color="warning" icon={<LoadingOutlined />}>停止中</Tag>
  const s = states[state]
  return <Tag color={s.color} icon={s.icon}>{s.name}</Tag>
}
function elapsed(job: Summary) {
  if (!job.startedAt) return '—'
  const n = Math.max(0, dayjs(job.finishedAt ?? undefined).diff(dayjs(job.startedAt), 'second'))
  return n >= 60 ? Math.floor(n / 60) + ' 分 ' + n % 60 + ' 秒' : n + ' 秒'
}

interface JobsProps {
  catalog?: Catalog
  refresh: number
  open: (id: number) => void
}

export default function Jobs({ catalog, refresh, open }: JobsProps) {
  const mobile = Grid.useBreakpoint().xs
  const [state, setState] = useState('')
  const [search, setSearch] = useState('')
  const [page, setPage] = useState(1)
  const resource = useRemote(JSON.stringify([page, state, search]), signal => automation.jobs(page, state, search, signal), 5)
  const { data, reload } = resource
  useEffect(() => { if (refresh) void reload() }, [refresh]) // 刷新时保留筛选与滚动位置
  const counts = data?.counts || {}
  const total = Object.values(counts).reduce((a, b) => a + b, 0)
  const completed = (counts.success || 0) + (counts.failed || 0) + (counts.timeout || 0)
  const cards = [
    { label: '累计任务', n: total, hint: (catalog?.playbooks.length ?? '—') + ' 个剧本 · ' + (catalog?.hosts.length ?? '—') + ' 台主机', color: 'violet', icon: <HistoryOutlined />, key: '' },
    { label: '执行中', n: counts.running, hint: '等待执行 ' + (counts.queued || 0) + ' 个', color: 'blue', icon: <PlayCircleOutlined />, key: 'running' },
    { label: '执行成功', n: counts.success, hint: completed ? '完成任务成功率 ' + ((counts.success || 0) * 100 / completed).toFixed(1) + '%' : '尚无已完成任务', color: 'green', icon: <CheckCircleOutlined />, key: 'success' },
    { label: '执行失败', n: counts.failed, hint: '另有 ' + (counts.timeout || 0) + ' 个超时 · ' + (counts.cancelled || 0) + ' 个取消', color: 'red', icon: <CloseCircleOutlined />, key: 'failed' },
  ]
  function filter(v: string) { setPage(1); setState(v) }
  return <>
    <div className="stat-grid">
      {cards.map(c => <button className={'stat-card auto-stat' + (state && state === c.key ? ' chosen' : '')} key={c.key} onClick={() => filter(c.key)}>
        <div className="stat-label"><span className={'metric-icon ' + c.color}>{c.icon}</span>{c.label}</div>
        <div className="stat-value">{data ? c.n || 0 : '—'}</div>
        <div className="stat-sub">{c.hint}</div>
      </button>)}
    </div>
    <LoadError {...resource} />
    <div className="page-card">
      <div className="auto-bar toolbar">
        <strong className="auto-history">执行历史</strong>
        <span className="updated">每 5 秒刷新</span>
        <div className="toolbar auto-filters">
          <Input.Search placeholder="剧本名称或任务编号" allowClear style={{ width: 230 }} onSearch={value => { setSearch(value.trim()); setPage(1) }} />
          <Select value={state} onChange={filter} style={{ minWidth: 120 }} options={[{ value: '', label: '全部状态' },
            ...Object.entries(states).map(([value, s]) => ({ value, label: s.name }))]} />
        </div>
      </div>
      {data && total === 0 && !search ? <div className="auto-empty">
        <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="还没有执行记录，按以下步骤准备首次任务" />
        <div className="toolbar">
          <Link to="/ansible/credentials">1　导入凭据</Link><Link to="/ansible/hosts">2　添加主机</Link><Link to="/ansible/playbooks">3　创建剧本</Link>
        </div>
      </div> : <Table<Summary> className="auto-history-table" dataSource={data?.items} rowKey="id" loading={resource.loading} size="middle" scroll={mobile ? undefined : { x: 950 }}
        pagination={{ pageSize: 15, current: page, total: data?.total, showSizeChanger: false, onChange: setPage, hideOnSinglePage: true }}
        columns={mobile ? [
          { title: '任务与剧本', render: (_, j) => <>
            <button className="auto-link" onClick={() => open(j.id)}>#{j.id}　{j.spec.playbook.name}</button>
            <div className="updated">{dayjs(j.createdAt).format('MM-DD HH:mm')} · {j.spec.count} 台 · {j.spec.check ? '预演' : '正式'}</div>
          </> },
          { title: '状态', width: 98, render: (_, j) => <Badge state={j.state} cancelRequested={j.cancelRequested} /> },
        ] : [
          { title: '任务编号', width: 85, dataIndex: 'id', render: id => <code>#{id}</code> },
          { title: '剧本', width: '21%', render: (_, j) => <button className="auto-link" onClick={() => open(j.id)}>{j.spec.playbook.name} <small>v{j.spec.playbook.version}</small></button> },
          { title: '状态', width: 105, render: (_, j) => <Badge state={j.state} cancelRequested={j.cancelRequested} /> },
          { title: '模式', width: 75, render: (_, j) => j.spec.check ? <Tag color="blue">预演</Tag> : '正式' },
          { title: '目标主机', width: 83, render: (_, j) => j.spec.count + ' 台' },
          { title: '发起人', dataIndex: 'operator', ellipsis: true },
          { title: '发起时间', dataIndex: 'createdAt', width: 176, render: date },
          { title: '耗时', width: 100, render: (_, j) => elapsed(j) },
          { title: '操作', width: 84, render: (_, j) => <Button type="link" size="small" onClick={() => open(j.id)}>{active(j.state) ? '跟踪' : '详情'}</Button> },
        ]} />}
    </div>
  </>
}

function Events({ job, host, setHost }: { job: Job; host: string; setHost: (h: string) => void }) {
  const [follow, setFollow] = useState(true)
  const [errors, setErrors] = useState(false)
  const log = useRef<HTMLDivElement>(null)
  const events = (job.report.events || []).filter(e => (!host || host === e.host) && (!errors || ['failed', 'unreachable', 'ignored'].includes(e.status)))
  const last = events[events.length - 1]?.time
  useEffect(() => { if (follow && log.current) log.current.scrollTop = log.current.scrollHeight }, [last, follow, host, errors])
  const line = (e: Event) => [e.host && '[' + e.host + ']', e.task, e.message].filter(Boolean).join('  ')
  return <>
    <div className="toolbar auto-bar">
      <Select value={host} onChange={setHost} showSearch style={{ width: 170 }} size="small"
        options={[{ value: '', label: '全部主机' }, ...job.spec.hosts.map(h => ({ value: h.name, label: h.name }))]} />
      <Switch size="small" checked={errors} onChange={setErrors} />仅异常
      <Switch size="small" checked={follow} onChange={setFollow} />跟随最新
      <Button size="small" style={{ marginLeft: 'auto' }} icon={<CopyOutlined />} onClick={async () => {
        try {
          await navigator.clipboard.writeText(events.map(e => date(e.time) + ' ' + e.status + ' ' + line(e)).join('\n'))
          message.success('已复制筛选结果')
        } catch { message.warning('当前环境无法访问剪贴板') }
      }}>复制</Button>
    </div>
    <div ref={log} className="auto-log mono" role="log">
      {!!job.report.dropped && <div>已省略较早的 {job.report.dropped} 条事件</div>}
      {!events.length && (active(job.state) && !host && !errors ? '正在等待执行器事件…' : '没有匹配的事件')}
      {events.map((e, i) => <div className={'auto-event ' + e.status} key={i}>
        <time>{dayjs(e.time).format('HH:mm:ss')}</time><b>{e.status.toUpperCase()}</b><span>{line(e)}</span>
      </div>)}
    </div>
  </>
}

interface DetailProps {
  id: number
  close: () => void
  onUpdate: () => void
  run: (preset: Preset) => void
}

export function JobDetails({ id, close, onUpdate, run }: DetailProps) {
  const [poll, setPoll] = useState(true)
  const [stopping, setStopping] = useState(false)
  const [host, setHost] = useState('')
  const [tab, setTab] = useState('events')
  const result = useRemote(String(id), signal => automation.job(id, signal), poll ? 1 : 0)
  const job = result.data
  const spec = job?.spec
  const working = job && active(job.state)
  const pendingStop = working && (stopping || job.cancelRequested)
  useEffect(() => {
    if (job && !active(job.state)) {
      setPoll(false)
      onUpdate()
    }
  }, [job?.state])
  const rows = spec?.hosts.map(h => ({ ...h, stats: job?.report.hosts?.[h.name] })) || []
  const failed = rows.filter(h => h.stats?.failed || h.stats?.unreachable)
  const changed = rows.filter(h => h.stats?.changed).length
  const executed = rows.filter(h => h.stats).length
  function repeat(onlyFailed = false) {
    if (spec) run({ playbook: spec.playbook.id, credential: spec.credential.id, hosts: (onlyFailed ? failed : rows).map(h => h.id),
      forks: spec.forks, timeout: spec.timeout, vars: spec.vars, tags: spec.tags, check: true, replay: true })
  }
  return <Drawer open width={940} title={'任务详情  #' + id} onClose={close} className="auto-detail"
    extra={<Button size="small" icon={<ReloadOutlined />} onClick={() => result.reload()} aria-label="刷新任务" />}
    footer={<div className="auto-footer">
      {!can('ansible:run') ? null : pendingStop ? <Button disabled icon={<LoadingOutlined />}>等待停止</Button>
        : working ? <Popconfirm title="停止本次执行？" description="已完成的变更不会回滚，远端任务可能仍在运行。" okText="确认停止"
        onConfirm={async () => {
          if (pendingStop) return
          setStopping(true)
          try { await automation.cancel(id); message.success('已请求停止'); onUpdate() }
          catch { setStopping(false) }
          finally { void result.reload() }
        }}><Button danger icon={<StopOutlined />}>停止任务</Button></Popconfirm>
        : job && <>
          {failed.length > 0 && <Button onClick={() => repeat(true)}>仅重试异常主机 ({failed.length})</Button>}
          <Button type="primary" onClick={() => repeat()} icon={<PlayCircleOutlined />}>再次执行</Button>
        </>}
    </div>}>
    <LoadError {...result} />
    {!job && result.loading && <Spin />}
    {job && spec && <>
      <div className="toolbar auto-headline"><strong>{spec.playbook.name}</strong><Tag>v{spec.playbook.version}</Tag><Badge state={job.state} cancelRequested={job.cancelRequested} />
        <Tag color={spec.check ? 'blue' : 'default'}>{spec.check ? '预演' : '正式执行'}</Tag></div>
      <div className="page-desc">{job.operator} 于 {date(job.createdAt)} 发起　·　耗时 {elapsed(job)}　·　{working ? '每秒刷新' : '已结束'}</div>
      <div className="auto-recap">
        <span>目标 <b>{spec.count}</b></span><span>有结果 <b>{executed}</b></span>
        <span>{spec.check ? '预计变更' : '有变更'} <b>{changed}</b></span><span>异常 <b>{failed.length}</b></span>
      </div>
      {pendingStop && <Alert showIcon type="warning" message="已请求停止，正在等待执行器确认。已完成的变更不会回滚。" />}
      {job.report.message && <Alert showIcon type={job.state === 'cancelled' ? 'warning' : 'error'} message={job.report.message} />}
      <Tabs activeKey={tab} onChange={setTab} items={[
        { key: 'events', label: '执行日志', children: <Events job={job} host={host} setHost={setHost} /> },
        { key: 'tasks', label: '任务视图', children: <TaskChart job={job} /> },
        { key: 'targets', label: '主机结果', children: <Table rowKey="id" size="small" scroll={{ x: 740 }} dataSource={rows}
          pagination={{ pageSize: 12, hideOnSinglePage: true, showSizeChanger: false }} columns={[
            { title: '主机 · 点击看日志', width: 180, render: (_, h) => <>
              <button className="auto-link" onClick={() => { setHost(h.name); setTab('events') }}>{h.name}</button>
              <div className="updated">{h.address}:{h.port} · {h.group}</div></> },
            ...Object.entries({ ok: '成功', changed: '变更', failed: '失败', unreachable: '不可达', skipped: '跳过', rescued: '已恢复', ignored: '忽略' }).map(([k, title]) => ({
              title, dataIndex: ['stats', k], render: (n?: number) => <span className={n ? 'auto-n-' + k : ''}>{n ?? '—'}</span>,
            })),
          ]} /> },
        { key: 'spec', label: '执行快照', children: <>
          <dl className="auto-meta"><dt>SSH 凭据</dt><dd>{spec.credential.name} · v{spec.credential.version}（{spec.credential.kind === 'key' ? '私钥' : '密码'}）</dd>
            <dt>运行参数</dt><dd>并发 {spec.forks} · 超时 {spec.timeout} 秒 · {spec.tags || '默认标签'}</dd>
            <dt>额外变量</dt><dd><code>{JSON.stringify(spec.vars || {})}</code></dd>
          </dl>
          <pre className="auto-log mono">{spec.playbook.content}</pre>
        </> },
      ]} />
    </>}
  </Drawer>
}

const outcomes = [
  ['ok', '成功', '#0da180'], ['changed', '变更', '#e79b2b'], ['failed', '失败', '#d94a56'],
  ['unreachable', '不可达', '#a63782'], ['skipped', '跳过', '#8b9bb3'], ['ignored', '忽略', '#8565cb'],
]

interface TaskGroup {
  play: string
  name: string
  time: string
  counts: Record<string, number>
  total: number
}

function TaskChart({ job }: { job: Job }) {
  const groups = useMemo(() => {
    const rows: TaskGroup[] = []
    let play = ''
    let task: TaskGroup | undefined
    for (const e of job.report.events || []) {
      if (e.status === 'play') {
        play = e.task || ''
        task = undefined
        continue
      }
      const name = e.task || '未命名任务'
      if (e.status === 'task' || !task || task.name !== name) {
        task = { name, play, time: e.time, counts: {}, total: 0 }
        rows.push(task)
      }
      if (e.host) {
        task.counts[e.status] = (task.counts[e.status] || 0) + 1
        task.total++
      }
    }
    return rows
  }, [job.report.events])
  if (!groups.length) return <Empty description="尚未收到任务事件" />
  return <>
    {!!job.report.dropped && <Alert showIcon type="info" message="仅展示最近 500 条事件，完整统计请查看主机结果。" />}
    <div className="toolbar auto-bar">
      {outcomes.map(([key, name, color]) => <span key={key}><i className="signal" style={{ color }} /> {name}</span>)}
    </div>
    {groups.map((task, i) => <div key={i}>
      {task.play && task.play !== groups[i - 1]?.play && <div className="auto-play">{task.play}</div>}
      <div className="auto-task-row">
        <time className="updated">{dayjs(task.time).format('HH:mm:ss')}</time>
        <strong>{task.name}</strong>
        <div>
          <div className="auto-bars">
            {outcomes.map(([key, name, color]) => task.counts[key] ? <span key={key} title={name + ' ' + task.counts[key]}
              style={{ flex: task.counts[key], background: color }} /> : null)}
          </div>
          <div className="stat-sub">{outcomes.filter(([key]) => task.counts[key]).map(([key, name]) => name + ' ' + task.counts[key]).join('　') || '暂无主机结果'}</div>
        </div>
      </div>
    </div>)}
  </>
}
