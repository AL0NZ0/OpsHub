import { Suspense, useState } from 'react'
import { useRemote } from '../hooks'
import LoadError from '../components/LoadError'
import { Alert as AntAlert, Button, Checkbox, Form, Input, Modal, Select, Space, Switch, Table, Tabs, Tag, Typography, message } from 'antd'
import { PlusOutlined, ReloadOutlined, SendOutlined, StopOutlined } from '@ant-design/icons'
import { alertApi } from '../api'
import type { Alert, AlertTarget } from '../api/types'
import { fmtTime, SEVERITY_COLOR } from '../utils'
import { can } from '../auth'
import IngestDialog from './alerts/IngestDialog'
import { SilenceModal } from './alerts/AlertSilences'
import { lazyWithRetry as lazy } from '../lazyWithRetry'

const AlertRules = lazy(() => import('./alerts/AlertRules'))
const AlertRouting = lazy(() => import('./alerts/AlertRouting'))
const AlertSilences = lazy(() => import('./alerts/AlertSilences'))
const { TextArea } = Input

export default function Alerts() {
  const canManage = can('alerts:manage')
  const [tab, setTab] = useState('list')
  // 告警列表
  const [page, setPage] = useState(1)
  const [pageSize, setPageSize] = useState(20)
  const [source, setSource] = useState('')
  const [status, setStatus] = useState('')
  const [severity, setSeverity] = useState('')
  const [search, setSearch] = useState('')
  const [searchInput, setSearchInput] = useState('')
  // 默认不显示被静默的告警：静默的含义是「我知道这条，先别吵我」，
  // 让它们继续占列表只会把真正要处理的新告警挤下去。
  const [showSilenced, setShowSilenced] = useState(false)
  const [detail, setDetail] = useState<Alert | null>(null)
  // 转发目标
  const [tModal, setTModal] = useState(false)
  const [editing, setEditing] = useState<AlertTarget | null>(null)
  const [saving, setSaving] = useState(false)
  const [testingId, setTestingId] = useState('')
  const [tForm] = Form.useForm()

  const clearSecret = Form.useWatch('clearSecret', tForm)
  const clearHeaders = Form.useWatch('clearHeaders', tForm)
  const replacingURL = !!Form.useWatch('url', tForm)?.trim()

  const filters = { limit: pageSize, offset: (page - 1) * pageSize, source, status, severity, search, showSilenced: showSilenced ? 1 : undefined }
  const summary = useRemote('summary', alertApi.stats)
  const alerts = useRemote(tab === 'list' ? JSON.stringify(filters) : null, signal => alertApi.list(filters, signal))
  const destinations = useRemote(tab === 'targets' ? tab : null, alertApi.targets)
  const history = useRemote(tab === 'logs' ? tab : null, signal => alertApi.logs(100, signal))
  const stats = summary.data || {}
  const { loading } = alerts
  const { items = [], total = 0, hiddenSilenced = 0 } = alerts.data || {}
  const { data: targets, loading: tLoading, reload: loadTargets } = destinations
  const { data: logs, loading: lLoading, reload: loadLogs } = history
  const [addresses, setAddresses] = useState(false)

  const openCreate = () => {
    setEditing(null)
    tForm.resetFields()
    tForm.setFieldsValue({ enabled: true, filterSeverity: [], headers: '{}' })
    setTModal(true)
  }

  const openEdit = (t: AlertTarget) => {
    setEditing(t)
    tForm.resetFields()
    tForm.setFieldsValue({
      name: t.name,
      enabled: t.enabled,
      filterSource: t.filterSource || undefined,
      filterSeverity: t.filterSeverity ? t.filterSeverity.split(',').filter(Boolean) : [],
    })
    setTModal(true)
  }

  const submitTarget = async () => {
    if (saving) return
    let v: any
    try {
      v = await tForm.validateFields()
    } catch {
      return
    }
    let headers: Record<string, string> | undefined = v.clearHeaders ? {} : undefined
    if (!v.clearHeaders && v.headers?.trim()) {
      try {
        headers = JSON.parse(v.headers)
        if (!headers || typeof headers !== 'object' || Array.isArray(headers) || Object.values(headers).some(h => typeof h !== 'string')) throw new Error('must be object')
      } catch {
        message.error('自定义 Header 需为合法 JSON 对象，例如 {"X-Token":"abc"}')
        return
      }
    }
    const payload = {
      name: v.name,
      url: v.url?.trim() || undefined,
      updatedAt: editing?.updatedAt,
      secret: v.clearSecret ? '' : v.secret || undefined,
      enabled: v.enabled !== false,
      filterSource: v.filterSource || '',
      filterSeverity: (v.filterSeverity || []).join(','),
      headers,
    }
    setSaving(true)
    try {
      if (editing) {
        await alertApi.updateTarget(editing.id, payload)
        message.success('转发目标已更新')
      } else {
        await alertApi.createTarget(payload)
        message.success('转发目标已创建')
      }
      setTModal(false)
      loadTargets()
    } catch {
      // API 已提示保存错误，保留输入供修正。
    } finally {
      setSaving(false)
    }
  }

  const testTarget = async (t: AlertTarget) => {
    setTestingId(t.id)
    try {
      const res = await alertApi.testTarget(t.id)
      message.success(`测试推送成功（HTTP ${res.httpStatus}）`)
    } catch {
      // req 已显示推送失败的原因。
    } finally {
      setTestingId('')
      if (tab === 'logs') loadLogs()
    }
  }

  return (
    <div>
      <div className="page-head">
        <div>
          <h2 className="page-title">告警中心</h2>
          <div className="page-desc">查看告警状态，配置指标规则与通知分发，追踪推送结果。</div>
        </div>
        <Button onClick={() => setAddresses(true)}>告警接入地址</Button>
      </div>
      <IngestDialog open={addresses} onClose={() => setAddresses(false)} />

      <LoadError {...summary} />
      <div className="page-card">
        <Tabs
          activeKey={tab}
          onChange={key => { setTab(key); if (key === 'list') void summary.reload() }}
          items={[
            {
              key: 'list',
              label: `告警列表${stats.total ? ` (${stats.total})` : ''}`,
              children: (
                <>
                  <div className="toolbar" style={{ marginBottom: 14 }}>
                    <div className="status-filter">
                      {[['', '全部', stats.total], ['firing', '触发中', stats.firing], ['resolved', '已恢复', stats.resolved]].map(([value, label, count]) => (
                        <button key={value} type="button" aria-pressed={status === value}
                          onClick={() => { setPage(1); setStatus(String(value)) }}>
                          {value && <i className={value === 'firing' ? 'signal bad' : 'signal ok'} />}
                          {label} {count ?? '–'}
                        </button>
                      ))}
                    </div>
                    <span style={{ flex: 1 }} />
                    {/* 开关放在筛选行末尾：它是「要不要看到已经被静音的那批」，
                        和来源/级别/搜索是同一类筛选语义，不该藏进别处。 */}
                    <Space size={4}>
                      <Switch
                        size="small"
                        checked={showSilenced}
                        onChange={(v) => { setPage(1); setShowSilenced(v) }}
                        aria-label="显示已静默的告警"
                      />
                      <Typography.Text type="secondary" style={{ whiteSpace: 'nowrap' }}>
                        显示已静默{!showSilenced && hiddenSilenced > 0 ? `（隐藏 ${hiddenSilenced} 条）` : ''}
                      </Typography.Text>
                    </Space>
                    <Select style={{ width: 160 }} value={source} onChange={(v) => { setPage(1); setSource(v) }} options={[{ value: '', label: '全部来源' }, { value: 'prometheus', label: 'Prometheus 规则' }, { value: 'alertmanager', label: 'Alertmanager' }, { value: 'nightingale', label: 'Nightingale 夜莺' }, { value: 'generic', label: 'Generic' }]} />
                    <Select style={{ width: 130 }} value={severity} onChange={(v) => { setPage(1); setSeverity(v) }} options={[{ value: '', label: '全部级别' }, { value: 'critical', label: 'critical' }, { value: 'warning', label: 'warning' }, { value: 'info', label: 'info' }]} />
                    <Input.Search placeholder="搜索标题 / 摘要" value={searchInput} onChange={e => setSearchInput(e.target.value)} allowClear style={{ width: 220 }} onSearch={(v) => { setPage(1); setSearch(v) }} />
                    <Button icon={<ReloadOutlined />} loading={loading} onClick={() => { void alerts.reload(); void summary.reload() }}>
                      刷新
                    </Button>
                  </div>
                  <LoadError {...alerts} />
                  <Table
                    size="small"
                    rowKey="id"
                    loading={loading}
                    dataSource={items}
                    scroll={{ x: 1100 }}
                    pagination={{ current: page, pageSize, total, showSizeChanger: true, showTotal: (t) => `共 ${t} 条`, onChange: (p, s) => { setPage(p); setPageSize(s) } }}
                    columns={[
                      { title: '标题', dataIndex: 'title', width: 240, ellipsis: true, render: (v: string, r: Alert) => <button type="button" className="link resource-name" title={v} onClick={() => setDetail(r)}>{v || '(无标题)'}</button> },
                      {
                        title: '状态',
                        dataIndex: 'status',
                        width: 95,
                        render: (v: string, r: Alert) => (
                          <Space size={4} wrap>
                            <Tag color={v === 'firing' ? 'error' : 'success'}>{v === 'firing' ? '触发中' : '已恢复'}</Tag>
                            {/* 静默标记放在状态旁边：值班最先要判断的就是「这条是不是被静音了」。 */}
                            {r.silence && <Tag color="default" title={`静默原因：${r.silence.comment}\n结束时间：${r.silence.permanent ? '永久有效' : fmtTime(r.silence.endsAt)}`}>已静默</Tag>}
                          </Space>
                        ),
                      },
                      { title: '级别', dataIndex: 'severity', width: 95, render: (v: string) => <Tag color={SEVERITY_COLOR[v] || 'default'}>{v}</Tag> },
                      { title: '最近发生', dataIndex: 'lastSeenAt', width: 165, render: (v: string) => fmtTime(v) },
                      { title: '来源', dataIndex: 'source', width: 120 },
                      { title: '摘要', dataIndex: 'summary', ellipsis: true },
                      { title: '接收次数', dataIndex: 'receivedCount', width: 90 },
                    ] as any}
                  />
                </>
              ),
            },
            {
              key: 'rules',
              label: '告警规则',
              children: tab === 'rules' ? <Suspense fallback="加载规则中…"><AlertRules /></Suspense> : null,
            },
            {
              // 静默列表对只读账号也开放：值班排查「为什么没收到通知」需要看到它。
              key: 'silences',
              label: '静默',
              children: tab === 'silences' ? <Suspense fallback="加载静默中…"><AlertSilences /></Suspense> : null,
            },
            ...(canManage ? [{
              key: 'routing',
              label: '发送策略',
              children: <Suspense fallback="加载发送策略中…"><AlertRouting /></Suspense>,
            }] : []),
            {
              key: 'targets',
              label: '转发目标',
              children: (
                <>
                  <div className="toolbar" style={{ marginBottom: 14 }}>
                    {canManage && (
                      <Button type="primary" icon={<PlusOutlined />} onClick={openCreate}>
                        新增转发目标
                      </Button>
                    )}
                    <Button icon={<ReloadOutlined />} onClick={loadTargets}>
                      刷新
                    </Button>
                  </div>
                  <p className="page-desc">启用发送策略后，日常告警改由策略统一分发，以下目标只可手动测试。关闭策略后恢复按来源和级别转发。</p>
                  <LoadError {...destinations} />
                  <Table
                    size="small"
                    rowKey="id"
                    loading={tLoading}
                    scroll={{ x: 1100 }}
                    dataSource={targets}
                    pagination={false}
                    columns={[
                      { title: '名称', dataIndex: 'name', width: 180 },
                      { title: '推送地址', dataIndex: 'url', ellipsis: true, render: (v: string) => <span className="mono">{v}</span> },
                      { title: '状态', dataIndex: 'enabled', width: 90, render: (v: boolean) => (v ? <Tag color="success">启用</Tag> : <Tag>停用</Tag>) },
                      { title: '来源过滤', dataIndex: 'filterSource', width: 130, render: (v: string) => v || <span style={{ color: '#86909c' }}>全部</span> },
                      { title: '级别过滤', dataIndex: 'filterSeverity', width: 150, render: (v: string) => v || <span style={{ color: '#86909c' }}>全部</span> },
                      { title: '签名密钥', dataIndex: 'hasSecret', width: 100, render: (v: boolean) => (v ? <Tag color="gold">已配置</Tag> : '-') },
                      ...(canManage ? [{
                        title: '操作',
                        width: 200,
                        render: (_: any, r: AlertTarget) => (
                          <Space size={10}>
                            <Button type="link" size="small" style={{ padding: 0 }} icon={<SendOutlined />} loading={testingId === r.id} onClick={() => testTarget(r)}>
                              测试
                            </Button>
                            <Button type="link" size="small" style={{ padding: 0 }} onClick={() => openEdit(r)}>
                              编辑
                            </Button>
                            <Button
                              type="link"
                              size="small"
                              danger
                              style={{ padding: 0 }}
                              onClick={() =>
                                Modal.confirm({
                                  title: `删除转发目标「${r.name}」？`,
                                  content: '关联的转发日志也会一并删除。',
                                  okButtonProps: { danger: true },
                                  onOk: async () => {
                                    await alertApi.deleteTarget(r.id)
                                    message.success('已删除')
                                    loadTargets()
                                  },
                                })
                              }
                            >
                              删除
                            </Button>
                          </Space>
                        ),
                      }] : []),
                    ] as any}
                  />
                </>
              ),
            },
            {
              key: 'logs',
              label: '转发日志',
              children: (
                <>
                  <div className="toolbar" style={{ marginBottom: 14 }}>
                    <Button icon={<ReloadOutlined />} onClick={loadLogs} loading={lLoading}>
                      刷新
                    </Button>
                  </div>
                  <LoadError {...history} />
                  <Table
                    size="small"
                    rowKey="id"
                    loading={lLoading}
                    scroll={{ x: 850 }}
                    dataSource={logs}
                    pagination={false}
                    columns={[
                      { title: '时间', dataIndex: 'createdAt', width: 165, render: (v: string) => fmtTime(v) },
                      { title: '目标', dataIndex: 'targetName', width: 160 },
                      { title: '事件', dataIndex: 'event', width: 80 },
                      { title: '结果', dataIndex: 'status', width: 90, render: (v: string) => <Tag color={v === 'success' ? 'success' : v === 'cancelled' ? 'default' : 'error'}>{v}</Tag> },
                      { title: 'HTTP', dataIndex: 'httpStatus', width: 70, render: (code: number) => code || '–' },
                      { title: '错误信息', dataIndex: 'error', ellipsis: true },
                    ] as any}
                  />
                </>
              ),
            },
          ]}
        />
      </div>

      <Modal title={editing ? '编辑转发目标' : '新增转发目标'} open={tModal} onOk={submitTarget} onCancel={() => { if (!saving) setTModal(false) }} cancelButtonProps={{ disabled: saving }} confirmLoading={saving} width={620} forceRender
        afterClose={() => tForm.resetFields()} styles={{ body: { maxHeight: 'calc(100dvh - 220px)', overflowY: 'auto', paddingRight: 4 } }}>
        <Form form={tForm} disabled={saving} layout="vertical" style={{ marginTop: 12 }}>
          <Form.Item name="name" label="名称" rules={[{ required: true, message: '请输入名称' }]}>
            <Input placeholder="例如：值班群机器人 / 自建告警网关" />
          </Form.Item>
          <Form.Item name="url" label="推送地址" rules={[{ required: !editing, whitespace: true, message: '请输入推送地址' }, { type: 'url', message: '需为 http(s) URL' }]}
            extra={editing ? '留空保留原地址。更换地址后，需重新填写或清除已保存的密钥和请求头。' : undefined}>
            <Input placeholder={editing?.url || 'https://example.com/hook'} className="mono" autoComplete="off" />
          </Form.Item>
          <Form.Item name="secret" label="签名密钥（可选）" extra="启用后随请求发送 X-OpsHub-Signature 签名。"
            rules={[{ required: !!editing?.hasSecret && replacingURL && !clearSecret, message: '请重新填写或清除已保存的密钥' }]}>
            <Input.Password disabled={clearSecret} autoComplete="new-password" placeholder={editing?.hasSecret ? '已配置，留空保持原密钥' : '留空不签名'} />
          </Form.Item>
          {editing?.hasSecret && <Form.Item name="clearSecret" valuePropName="checked"><Checkbox>清除已保存的密钥</Checkbox></Form.Item>}
          <Form.Item name="headers" label="自定义 Header（JSON 对象，可选）" extra="填写后将整组替换，值需为字符串。"
            rules={[{ required: !!editing?.hasHeaders && replacingURL && !clearHeaders, whitespace: true, message: '请重新填写或清除已保存的请求头' }]}>
            <TextArea rows={3} className="mono" spellCheck={false} disabled={clearHeaders} autoComplete="off" placeholder={editing?.hasHeaders ? '已配置，留空保持原请求头' : '{"X-Tenant":"ops"}'} />
          </Form.Item>
          {editing?.hasHeaders && <Form.Item name="clearHeaders" valuePropName="checked"><Checkbox>清除已保存的请求头</Checkbox></Form.Item>}
          <div style={{ display: 'flex', gap: 16 }}>
            <Form.Item name="filterSource" label="按来源过滤（留空全部）" style={{ flex: 1 }}>
              <Select allowClear options={[{ value: 'prometheus', label: 'Prometheus 规则' }, { value: 'alertmanager', label: 'Alertmanager' }, { value: 'nightingale', label: 'Nightingale 夜莺' }, { value: 'generic', label: 'Generic' }]} />
            </Form.Item>
            <Form.Item name="filterSeverity" label="按级别过滤（留空全部）" style={{ flex: 1 }}>
              <Select mode="multiple" allowClear options={[{ value: 'critical', label: 'critical' }, { value: 'warning', label: 'warning' }, { value: 'info', label: 'info' }]} />
            </Form.Item>
            <Form.Item name="enabled" label="启用" valuePropName="checked">
              <Switch />
            </Form.Item>
          </div>
        </Form>
      </Modal>

      <AlertDrawer alert={detail} canManage={canManage} onClose={() => setDetail(null)} />
    </div>
  )
}

function AlertDrawer({ alert: initial, onClose, canManage }: { alert: Alert | null; onClose: () => void; canManage: boolean }) {
  const result = useRemote(initial?.id || null, signal => alertApi.get(initial!.id, signal))
  const alert = result.data || initial
  const [silencing, setSilencing] = useState(false)
  return (
    <Modal
      open={!!alert}
      onCancel={onClose}
      width={760}
      destroyOnClose
      title={alert ? `告警详情 · ${alert.title || alert.fingerprint}` : '告警详情'}
      footer={alert && canManage ? (
        <Button icon={<StopOutlined />} onClick={() => setSilencing(true)}>静默此告警</Button>
      ) : null}
    >
      {alert && (
        <>
          {/* 命中静默时必须显式说明，否则用户会以为是投递坏了。 */}
          {alert.silence && (
            <AntAlert
              type="warning"
              showIcon
              style={{ marginBottom: 12 }}
              message="这条告警当前已被静默，不会发送通知"
              description={`原因：${alert.silence.comment || '未填写'}；静默结束时间：${alert.silence.permanent ? '永久有效（在本页「静默」里可随时结束）' : fmtTime(alert.silence.endsAt)}`}
            />
          )}
          <div className="kv-grid" style={{ marginBottom: 8 }}>
            <span className="k">状态</span>
            <span className="v">
              <Tag color={alert.status === 'firing' ? 'error' : 'success'}>{alert.status}</Tag>
            </span>
            <span className="k">级别</span>
            <span className="v">
              <Tag color={SEVERITY_COLOR[alert.severity] || 'default'}>{alert.severity}</Tag>
            </span>
            <span className="k">来源</span>
            <span className="v">{alert.source}</span>
            <span className="k">摘要</span>
            <span className="v">{alert.summary || '-'}</span>
            <span className="k">触发时间</span>
            <span className="v">{fmtTime(alert.startsAt)}</span>
            <span className="k">恢复时间</span>
            <span className="v">{fmtTime(alert.endsAt, '-')}</span>
            <span className="k">最近发生</span>
            <span className="v">{fmtTime(alert.lastSeenAt)}（共接收 {alert.receivedCount} 次）</span>
            <span className="k">指纹</span>
            <span className="v mono">{alert.fingerprint}</span>
          </div>
          <div className="section-title">Labels</div>
          <div style={{ display: 'flex', flexWrap: 'wrap', gap: 6 }}>
            {Object.entries(alert.labels || {}).map(([k, v]) => (
              <Tag key={k} style={{ whiteSpace: 'normal', wordBreak: 'break-all' }}>
                {k}={String(v)}
              </Tag>
            ))}
            {Object.keys(alert.labels || {}).length === 0 && <span style={{ color: '#86909c' }}>-</span>}
          </div>
          <div className="section-title">Annotations</div>
          {Object.keys(alert.annotations || {}).length === 0 ? (
            <span style={{ color: '#86909c' }}>-</span>
          ) : (
            <div className="kv-grid">
              {Object.entries(alert.annotations || {}).map(([k, v]) => (
                <div key={k} style={{ display: 'contents' }}>
                  <span className="k">{k}</span>
                  <span className="v">{String(v)}</span>
                </div>
              ))}
            </div>
          )}
          <div className="section-title">原始报文</div>
          <LoadError {...result} />
          <Typography.Paragraph>
            <pre className="mono" style={{ background: '#f7f8fa', padding: 12, borderRadius: 6, maxHeight: 280, overflow: 'auto', margin: 0 }}>
              {result.loading ? '正在读取报文…' : JSON.stringify(alert.raw, null, 2)}
            </pre>
          </Typography.Paragraph>
          <SilenceModal
            open={silencing}
            prefill={alert.silenceHints}
            onClose={() => setSilencing(false)}
            onSaved={() => void result.reload()}
          />
        </>
      )}
    </Modal>
  )
}
