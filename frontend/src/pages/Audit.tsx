import { useMemo, useState } from 'react'
import { Button, DatePicker, Input, Select, Table, Tag, message } from 'antd'
import { DownloadOutlined, ReloadOutlined, SearchOutlined } from '@ant-design/icons'
import type { Dayjs } from 'dayjs'
import { auditApi, type AuditLog, type AuditParams } from '../api/admin'
import { useRemote } from '../hooks'
import LoadError from '../components/LoadError'
import { fmtTime } from '../utils'
import './audit/style.css'

const MODULES: { value: string; label: string }[] = [
  { value: 'clusters', label: '集群管理' },
  { value: 'k8s', label: '集群控制台' },
  { value: 'ansible', label: 'Ansible 自动化' },
  { value: 'alerts', label: '告警中心' },
  { value: 'dashboards', label: '可视化大盘' },
  { value: 'datasources', label: '数据源' },
  { value: 'system', label: '系统管理' },
]
const MODULE_LABEL: Record<string, string> = Object.fromEntries(MODULES.map((m) => [m.value, m.label]))

const RESULT_OPTIONS = [
  { value: 'success', label: '成功' },
  { value: 'failed', label: '失败' },
  { value: 'denied', label: '权限拒绝' },
]

const ACTION_CN: Record<string, string> = {
  'permission.denied': '权限拒绝',
  'auth.login': '登录',
  'auth.logout': '退出登录',
  'auth.change_password': '修改密码',
  'clusters.create': '接入集群',
  'clusters.update': '编辑集群',
  'clusters.delete': '删除集群',
  'clusters.check': '检测集群',
  'k8s.pods.exec': '容器终端',
  'ssh.terminal': 'SSH 终端', 'ssh.list': '浏览目录', 'ssh.download': '下载文件', 'ssh.upload': '上传文件',
  'ssh.mkdir': '新建目录', 'ssh.rename': '重命名', 'ssh.remove': '删除文件或空目录',
  'ansible.job.run': '执行剧本',
  'ansible.job.cancel': '取消任务',
  'ansible.host.create': '新增主机',
  'ansible.host.update': '编辑主机',
  'ansible.host.delete': '删除主机',
  'ansible.host.import': '批量导入主机',
  'ansible.playbook.create': '新建剧本',
  'ansible.playbook.update': '编辑剧本',
  'ansible.playbook.delete': '删除剧本',
  'ansible.playbook.syntax': '校验剧本语法',
  'ansible.credential.create': '新增凭据',
  'ansible.credential.update': '编辑凭据',
  'ansible.credential.delete': '删除凭据',
  'alerts.target.create': '新增转发目标',
  'alerts.target.update': '编辑转发目标',
  'alerts.target.delete': '删除转发目标',
  'alerts.target.test': '测试转发目标',
  'datasources.create': '新增数据源',
  'datasources.update': '编辑数据源',
  'datasources.delete': '删除数据源',
  'datasources.test': '测试数据源',
  'dashboards.import': '导入大盘',
  'dashboards.update': '编辑大盘',
  'dashboards.delete': '删除大盘',
  'grafana.create': '新增 Grafana 实例',
  'grafana.update': '编辑 Grafana 实例',
  'grafana.delete': '删除 Grafana 实例',
  'grafana.test': '测试 Grafana 实例',
  'users.create': '新建用户',
  'users.update': '编辑用户',
  'users.delete': '删除用户',
  'roles.create': '新建角色',
  'roles.update': '编辑角色',
  'roles.delete': '删除角色',
  'audit.export': '导出审计日志',
}

const RESOURCE_CN: Record<string, string> = {
  pods: '容器组', deployments: '无状态负载', statefulsets: '有状态负载', daemonsets: '守护进程集',
  replicasets: '副本集', jobs: '任务', cronjobs: '定时任务', services: '服务', ingresses: '路由',
  networkpolicies: '网络策略', configmaps: '配置项', secrets: '保密字典', serviceaccounts: '服务账号',
  pvcs: '存储声明', pvs: '存储卷', storageclasses: '存储类', nodes: '节点', namespaces: '命名空间',
  crds: '自定义资源定义', custom: '自定义资源', resources: '资源创建', hpas: '弹性伸缩',
}
const K8S_OP_CN: Record<string, string> = {
  create: '创建', update: '编辑', delete: '删除', scale: '伸缩', restart: '重启', image: '更新镜像',
  labels: '标签变更', cordon: '禁止调度', uncordon: '恢复调度', exec: '终端',
}

export function actionLabel(action: string): string {
  if (ACTION_CN[action]) return ACTION_CN[action]
  const m = action.match(/^k8s\.([^.]+)\.(.+)$/)
  if (m) return (RESOURCE_CN[m[1]] || m[1]) + (K8S_OP_CN[m[2]] || m[2])
  return action
}

function resultTag(r: string) {
  if (r === 'success') return <Tag color="success">成功</Tag>
  if (r === 'denied') return <Tag color="warning">拒绝</Tag>
  if (r === 'failed') return <Tag color="error">失败</Tag>
  return <Tag>{r}</Tag>
}

export default function Audit() {
  const [page, setPage] = useState(1)
  const [pageSize, setPageSize] = useState(20)
  const [module, setModule] = useState<string>('')
  const [result, setResult] = useState<string>('')
  const [range, setRange] = useState<[Dayjs, Dayjs] | null>(null)
  const [actorDraft, setActorDraft] = useState('')
  const [keywordDraft, setKeywordDraft] = useState('')
  const [actor, setActor] = useState('')
  const [keyword, setKeyword] = useState('')
  const [exporting, setExporting] = useState(false)

  const query: AuditParams = useMemo(
    () => ({
      page,
      pageSize,
      module: module || undefined,
      result: result || undefined,
      actor: actor || undefined,
      keyword: keyword || undefined,
      from: range ? range[0].format('YYYY-MM-DD') : undefined,
      to: range ? range[1].format('YYYY-MM-DD') : undefined,
    }),
    [page, pageSize, module, result, actor, keyword, range],
  )
  const key = JSON.stringify(query)
  const logs = useRemote(key, () => auditApi.logs(query))
  const summary = useRemote('audit-summary', () => auditApi.summary(), 30)

  const applySearch = () => {
    setActor(actorDraft.trim())
    setKeyword(keywordDraft.trim())
    setPage(1)
  }

  const resetFilters = () => {
    setModule('')
    setResult('')
    setRange(null)
    setActorDraft('')
    setKeywordDraft('')
    setActor('')
    setKeyword('')
    setPage(1)
  }

  const doExport = async () => {
    setExporting(true)
    try {
      await auditApi.exportCsv({ ...query, page: undefined, pageSize: undefined })
      message.success('已导出当前筛选条件的结果（最多 500 条）')
    } catch (e: any) {
      message.error(e?.message || '导出失败')
    } finally {
      setExporting(false)
    }
  }

  const maxTrend = Math.max(1, ...(summary.data?.trend || []).map((p) => p.count))
  const maxActor = Math.max(1, ...(summary.data?.actors || []).map((p) => p.count))

  const targetText = (a: AuditLog) => {
    const parts: string[] = []
    if (a.targetType) parts.push(a.targetType)
    const name = a.targetName || a.targetId
    if (name) parts.push(name)
    const ns = a.detail?.namespace
    if (ns) parts.push(`ns=${ns}`)
    return parts.join(' · ') || '—'
  }

  const columns = [
    {
      title: '时间',
      dataIndex: 'createdAt',
      width: 170,
      render: (v: string) => <span className="audit-time">{fmtTime(v)}</span>,
    },
    {
      title: '操作人',
      dataIndex: 'actorName',
      width: 150,
      render: (v: string, a: AuditLog) => (
        <div className="audit-actor">
          <strong>{v || '—'}</strong>
          {a.actorRole && <span>{a.actorRole}</span>}
        </div>
      ),
    },
    {
      title: '模块',
      dataIndex: 'module',
      width: 110,
      render: (v: string) => <Tag className="audit-module-tag">{MODULE_LABEL[v] || v || '—'}</Tag>,
    },
    {
      title: '动作',
      dataIndex: 'action',
      width: 230,
      render: (v: string) => (
        <div className="audit-action">
          <span>{actionLabel(v)}</span>
          <code>{v}</code>
        </div>
      ),
    },
    { title: '对象', key: 'target', render: (_: any, a: AuditLog) => <span className="audit-target">{targetText(a)}</span> },
    { title: '结果', dataIndex: 'result', width: 84, render: (v: string) => resultTag(v) },
    {
      title: '状态 / 耗时',
      key: 'status',
      width: 110,
      render: (_: any, a: AuditLog) => (
        <span className="audit-status">
          {a.statusCode}
          <small>{a.durationMs} ms</small>
        </span>
      ),
    },
    { title: 'IP', dataIndex: 'ip', width: 130, render: (v: string) => <span className="audit-ip">{v || '—'}</span> },
  ]

  return (
    <div className="audit-page">
      <div className="page-head">
        <div>
          <h2 className="page-title">审计日志</h2>
          <div className="page-desc">记录平台上的登录、权限拒绝、集群变更、Ansible 执行与配置修改；保留最近 180 天。</div>
        </div>
        <div className="toolbar">
          <Button icon={<ReloadOutlined />} onClick={() => { void logs.reload(); void summary.reload() }}>刷新</Button>
          <Button icon={<DownloadOutlined />} loading={exporting} onClick={doExport}>导出 CSV</Button>
        </div>
      </div>

      <LoadError {...summary} />
      <div className="audit-overview">
        <div className="audit-stats">
          {[
            { label: '今日操作', value: summary.data?.today, tone: 'blue', hint: '今日 00:00 起的全部记录' },
            { label: '今日失败', value: summary.data?.todayFailed, tone: 'red', hint: '今日返回错误（非权限拒绝）' },
            { label: '今日拒绝', value: summary.data?.todayDenied, tone: 'orange', hint: '今日因权限不足被拦截' },
            { label: '累计记录', value: summary.data?.total, tone: 'green', hint: '当前保留的全部审计记录' },
          ].map((s) => (
            <div className="page-card audit-stat" key={s.label} title={s.hint}>
              <span>{s.label}</span>
              <strong className={s.tone}>{s.value ?? '—'}</strong>
              <small>{s.hint}</small>
            </div>
          ))}
        </div>
        <div className="page-card audit-trend-card">
          <div className="audit-card-title">近 7 天趋势<span>操作次数（红色为失败/拒绝）</span></div>
          <div className="audit-trend-bars" role="img" aria-label="近 7 天审计事件趋势">
            {(summary.data?.trend || []).map((p) => (
              <div className="audit-trend-col" key={p.date} title={`${p.date}：${p.count} 次，异常 ${p.failed} 次`}>
                <div className="audit-trend-stack">
                  <div className="audit-trend-fail" style={{ height: `${(p.failed / maxTrend) * 100}%` }} />
                  <div className="audit-trend-ok" style={{ height: `${((p.count - p.failed) / maxTrend) * 100}%` }} />
                </div>
                <span>{p.count}</span>
                <small>{p.label}</small>
              </div>
            ))}
            {!summary.data?.trend?.length && <span className="audit-empty-hint">暂无数据</span>}
          </div>
        </div>
        <div className="page-card audit-actor-card">
          <div className="audit-card-title">活跃操作人<span>近 30 天</span></div>
          <div className="audit-actor-list">
            {(summary.data?.actors || []).slice(0, 6).map((a) => (
              <div className="audit-actor-row" key={a.name}>
                <span className="audit-actor-name" title={a.name}>{a.name}</span>
                <div className="audit-actor-bar"><i style={{ width: `${(a.count / maxActor) * 100}%` }} /></div>
                <b>{a.count}</b>
              </div>
            ))}
            {!summary.data?.actors?.length && <span className="audit-empty-hint">暂无数据</span>}
          </div>
        </div>
      </div>

      <div className="page-card audit-list">
        <div className="audit-filters">
          <Select className="audit-f-module" placeholder="全部模块" allowClear value={module || undefined} onChange={(v) => { setModule(v || ''); setPage(1) }} options={MODULES} />
          <Select className="audit-f-result" placeholder="全部结果" allowClear value={result || undefined} onChange={(v) => { setResult(v || ''); setPage(1) }} options={RESULT_OPTIONS} />
          <DatePicker.RangePicker className="audit-f-range" value={range} onChange={(v) => { setRange(v && v[0] && v[1] ? [v[0], v[1]] : null); setPage(1) }} allowClear placeholder={['开始日期', '结束日期']} />
          <Input className="audit-f-actor" placeholder="操作人" allowClear value={actorDraft} onChange={(e) => setActorDraft(e.target.value)} onPressEnter={applySearch} />
          <Input className="audit-f-keyword" placeholder="关键字：动作 / 对象 / IP / 详情" allowClear value={keywordDraft} onChange={(e) => setKeywordDraft(e.target.value)} onPressEnter={applySearch} prefix={<SearchOutlined />} />
          <Button type="primary" onClick={applySearch}>查询</Button>
          <Button onClick={resetFilters}>重置</Button>
        </div>
        <LoadError {...logs} />
        <Table
          rowKey="id"
          size="middle"
          loading={logs.loading && !logs.data}
          columns={columns as any}
          dataSource={logs.data?.items || []}
          locale={{ emptyText: '没有符合条件的审计记录' }}
          expandable={{
            expandedRowRender: (a: AuditLog) => (
              <div className="audit-detail">
                <div className="audit-detail-kv">
                  <span>请求</span><code>{a.method} {a.path}</code>
                  <span>对象类型 / ID</span><code>{a.targetType || '—'} / {a.targetId || '—'}</code>
                  <span>User-Agent</span><code className="wrap">{a.userAgent || '—'}</code>
                  <span>详情</span><pre>{JSON.stringify(a.detail || {}, null, 2)}</pre>
                </div>
              </div>
            ),
            expandRowByClick: false,
          }}
          pagination={{
            current: page,
            pageSize,
            total: logs.data?.total || 0,
            showSizeChanger: true,
            pageSizeOptions: ['20', '50', '100'],
            showTotal: (t) => `共 ${t} 条`,
            onChange: (p, ps) => {
              setPage(p)
              if (ps !== pageSize) setPageSize(ps)
            },
          }}
        />
      </div>
    </div>
  )
}
