import { useMemo, useState } from 'react'
import { Alert, Button, Drawer, Empty, Select, Spin, Table, Tooltip } from 'antd'
import {
  AuditOutlined, CheckCircleFilled, ClockCircleOutlined, DownloadOutlined, ExclamationCircleFilled,
  InfoCircleFilled, ReloadOutlined, SafetyCertificateOutlined, WarningFilled,
} from '@ant-design/icons'
import { k8sApi } from '../../api'
import type { Diagnosis, DiagIssue } from '../../api/types'
import LoadError from '../../components/LoadError'
import ResourceSearch from '../../components/ResourceSearch'
import { useRemote, useClusterCtx } from '../../hooks'
import { emptySearch, filterRows, hasActiveSearch } from '../../search'
import { fmtTime } from '../../utils'
import IssueDrawer, { SeverityTag } from './IssueDrawer'
import DiagnosisChanges from './DiagnosisChanges'
import './diagnose.css'

const levels = [
  { key: 'total', label: '全部发现', icon: AuditOutlined },
  { key: 'critical', label: '严重', icon: ExclamationCircleFilled },
  { key: 'warning', label: '警告', icon: WarningFilled },
  { key: 'info', label: '提示', icon: InfoCircleFilled },
] as const

const categories = [
  { value: '', label: '全部分类' }, { value: 'Node', label: '节点' }, { value: 'Pod', label: 'Pod' },
  { value: 'Workload', label: '工作负载' }, { value: 'Storage', label: '存储' }, { value: 'Event', label: '独立事件' },
]
const fields = [
  { value: 'all', label: '全部字段' }, { value: 'resource', label: '资源' }, { value: 'namespace', label: '命名空间' },
  { value: 'node', label: '所在节点' }, { value: 'message', label: '问题' }, { value: 'evidence', label: '证据' },
  { value: 'events', label: '关联事件' }, { value: 'suggestion', label: '处理建议' },
]

function Coverage({ report, onClose }: { report: Diagnosis; onClose: () => void }) {
  return (
    <Drawer open width={550} title="检查范围" onClose={onClose}>
      <div className="diag-coverage">
        <strong>{report.namespace ? `命名空间 · ${report.namespace}` : '全集群'}</strong>
        <p>{report.namespace ? '只读取本命名空间的资源，不检查 Node 和 PV。' : '检查集群资源和所有命名空间的工作负载、存储及事件。'}</p>
        <Table size="small" rowKey="kind" dataSource={report.checks} pagination={false} columns={[
          { title: '资源', dataIndex: 'kind' },
          { title: '已读取', dataIndex: 'scanned', align: 'right' },
          { title: '发现', dataIndex: 'issues', align: 'right' },
          { title: '读取状态', render: (_, row) => row.error
            ? <span className="diag-warn">{row.error}</span>
            : <span className="diag-ok"><CheckCircleFilled /> 完成</span> },
        ]} />
        <h4>统计口径</h4>
        <p>同一资源可能有多项发现。读取中断时保留已读部分，未读取的资源无法判断。</p>
        <p>Event 只读取 Warning，按最近发生时间取近 1 小时的记录。已关联的事件随资源展示，独立事件按对象汇总为提示。</p>
        <p>Pod 等待启动或持续未就绪满 5 分钟才提醒。明确的调度、拉取、容器异常即时展示。累计重启达 5 次仅作提示。</p>
      </div>
    </Drawer>
  )
}

export default function Diagnose() {
  const { clusterId, cluster } = useClusterCtx()
  const [ns, setNs] = useState('')
  const [nsSearch, setNsSearch] = useState('')
  const [severity, setSeverity] = useState<'total' | DiagIssue['severity']>('total')
  const [category, setCategory] = useState('')
  const [search, setSearch] = useState(() => emptySearch('all'))
  const [issue, setIssue] = useState<DiagIssue>()
  const [coverage, setCoverage] = useState(false)
  const [previous, setPrevious] = useState<Diagnosis>()
  const spaces = useRemote(clusterId, signal => k8sApi.namespaces(clusterId, signal))
  const result = useRemote([clusterId, ns].join('/'), signal => k8sApi.diagnose(clusterId, signal, ns))
  const { data, loading, error, reload } = result
  const recheck = () => {
    setPrevious(data)
    return reload()
  }
  const skipped = data?.skipped || []
  const checks = data?.checks || []
  const emptyScope = !!ns && checks.length > 0 && checks.every(check => check.scanned === 0)
  const truncated = !!data && data.summary.total > data.items.length
  const filtering = hasActiveSearch(search) || severity !== 'total' || !!category
  const filtered = useMemo(() => filterRows(data?.items || [], search).filter(row =>
    (severity === 'total' || row.severity === severity) && (!category || row.category === category)
  ), [data, search, category, severity])
  const namespaces = new Set<string>(spaces.data?.items.map(row => row.name))
  for (const row of data?.items || []) if (row.namespace) namespaces.add(row.namespace)
  if (ns) namespaces.add(ns)
  // A namespaced role can list resources without being allowed to list namespaces.
  if (spaces.error && nsSearch.length <= 63 && /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/.test(nsSearch)) namespaces.add(nsSearch)
  const reset = () => {
    setSeverity('total')
    setCategory('')
    setSearch(emptySearch('all'))
  }

  function exportReport() {
    if (!data || loading || error) return
    const report = {
      ...data, cluster: cluster.name, namespace: ns, truncated, returnedCount: data.items.length,
      filters: { severity, category, field: search.field, keyword: search.keyword }, items: filtered,
    }
    const a = document.createElement('a')
    a.href = URL.createObjectURL(new Blob([JSON.stringify(report, null, 2)], { type: 'application/json' }))
    a.download = `diagnosis-${clusterId}-${ns || 'all'}-${data.generatedAt.replace(/:/g, '-')}.json`
    a.click()
    window.setTimeout(() => URL.revokeObjectURL(a.href), 1000)
  }

  return (
    <div className="diag">
      <div className="page-head">
        <div>
          <h2 className="page-title">巡检诊断</h2>
          <div className="page-desc">{cluster.name} · 只读巡检
            {data?.generatedAt && ` · ${fmtTime(data.generatedAt)}`}
            {data?.durationMs != null && ` · 耗时 ${(data.durationMs / 1000).toFixed(2)} 秒`}
          </div>
        </div>
        <div className="toolbar">
          <Select className="diag-scope" aria-label="巡检范围" showSearch optionFilterProp="label" value={ns}
            loading={spaces.loading} onSearch={setNsSearch} onBlur={() => setNsSearch('')}
            onChange={value => { reset(); setPrevious(undefined); setNsSearch(''); setNs(value) }}
            options={[{ label: '全集群', value: '' }, ...Array.from(namespaces).sort().map(n => ({ label: n, value: n }))]} />
          <Tooltip title="导出当前筛选结果及完整巡检统计（JSON）">
            <Button icon={<DownloadOutlined />} disabled={!data || loading || !!error} onClick={exportReport}>导出报告</Button>
          </Tooltip>
          <Button type="primary" icon={<ReloadOutlined />} loading={loading} onClick={recheck}>重新巡检</Button>
        </div>
      </div>
      <LoadError {...result} reload={recheck} />
      {spaces.error && <Alert className="load-error" type="warning" showIcon message="命名空间列表读取失败，可在巡检范围中输入完整名称并选择"
        action={<Button size="small" onClick={spaces.reload}>重试</Button>} />}
      {skipped.length > 0 && <Alert className="load-error" type="warning" showIcon message="巡检未完成"
        description={`${skipped.join('、')} 读取不完整。仅统计已读数据。${checks.length ? '请在检查范围中核对原因。' : ''}`} />}
      {truncated && data && <Alert className="load-error" type="info" showIcon
        message={`共发现 ${data.summary.total} 项，按严重程度返回前 ${data.items.length} 项。筛选和导出明细仅覆盖已返回项，可缩小巡检范围后重查。`} />}
      {!data && loading && <div className="page-card page-loading"><Spin />正在读取资源与事件…</div>}
      {data && <>
        <div className="stat-grid">
          {levels.map(({ key, label, icon: Icon }) => (
            <button type="button" key={key} aria-pressed={key === severity}
              className={`stat-card clickable diag-level ${key} ${key === severity ? 'active' : ''}`}
              onClick={() => setSeverity(key === severity ? 'total' : key)}>
              <span className="stat-label"><span className="metric-icon"><Icon /></span>{label}</span>
              <span className="stat-value">{data.summary[key] || 0}</span>
            </button>
          ))}
        </div>
        <div className="page-card">
          <div className="diag-line">
            <strong>巡检结果</strong>
            {checks.length > 0 && <span className={skipped.length ? 'diag-warn' : ''}>
              <SafetyCertificateOutlined /> 已完成 {checks.length - skipped.length} / {checks.length} 项检查
            </span>}
            {data.recentWarnings != null && <span><ClockCircleOutlined /> 近 1 小时 Warning {data.recentWarnings} 条{skipped.includes('Event') && '（不完整）'}</span>}
            {!!checks.length && <Button type="link" onClick={() => setCoverage(true)}>检查范围</Button>}
          </div>
          {previous && !loading && !error && <DiagnosisChanges previous={previous} current={data} />}
          {data.items.length === 0 ? (
            !loading && !error && !skipped.length && !data.summary.total
              ? <Alert type={emptyScope ? 'info' : 'success'} showIcon message={emptyScope ? '当前范围没有可检查的资源' : '巡检通过'}
                description={emptyScope ? '请核对命名空间名称及其中的资源。' : '本次检查范围内未发现异常或提示。'} />
              : <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={loading ? '正在巡检…' : '已读取的资源中暂无发现'} />
          ) : <>
            <ResourceSearch fields={fields} value={search} onChange={setSearch} showLabelFilter={false}
              placeholder="搜索资源、证据、事件或建议"
              left={<Select aria-label="问题分类" value={category} onChange={setCategory} options={categories} style={{ width: 124 }} />}
              right={<><span className="updated">{filtered.length} 项</span>{filtering && <Button onClick={reset}>清除筛选</Button>}</>} />
            <Table<DiagIssue> size="small" loading={loading} dataSource={filtered}
              rowKey={row => [row.category, row.objectUID || row.resource, row.container, row.message, row.events?.[0]?.lastSeen].join('|')}
              locale={{ emptyText: '没有匹配当前筛选条件的发现项' }}
              pagination={{ defaultPageSize: 20, showSizeChanger: true, showTotal: count => `共 ${count} 项` }}
              columns={[
                { title: '级别', width: 78, render: (_, row) => <SeverityTag level={row.severity} /> },
                { title: '资源', width: '28%', render: (_, row) => <>
                  <div className="diag-name">{row.name || row.resource}</div>
                  <div className="diag-meta">{[row.kind, row.namespace].filter(Boolean).join(' · ')}</div>
                </> },
                { title: '问题与证据', render: (_, row) => <>
                  <div className="diag-name">{row.message}</div>
                  <div className="diag-meta">{row.evidence || row.suggestion}</div>
                </> },
                { title: '最近 Warning', width: '21%', responsive: ['xl'], render: (_, row) => {
                  const last = row.events?.[0]
                  return last ? <><div className="diag-name">{last.reason} × {last.count}</div>
                    <div className="diag-meta">{fmtTime(last.lastSeen)}</div></> : <span className="updated">—</span>
                } },
                { title: '操作', align: 'right', width: 90, render: (_, row) =>
                  <Button type="link" className="diag-detail-btn" onClick={() => setIssue(row)}>诊断详情</Button> },
              ]} />
          </>}
        </div>
        {coverage && <Coverage report={data} onClose={() => setCoverage(false)} />}
        {issue && <IssueDrawer issue={issue} clusterId={clusterId} incomplete={skipped.includes('Event')} onClose={() => setIssue(undefined)} />}
      </>}
    </div>
  )
}
