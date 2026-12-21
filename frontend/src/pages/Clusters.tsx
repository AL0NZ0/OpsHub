import { useRef, useState } from 'react'
import { Link, useNavigate } from 'react-router-dom'
import { Button, Dropdown, Empty, Form, Input, Modal, Select, Spin, Upload, message, type MenuProps } from 'antd'
import { ArrowRightOutlined, CheckCircleOutlined, ClusterOutlined, CloudServerOutlined, DeleteOutlined, ExclamationCircleOutlined, SearchOutlined, EditOutlined, MoreOutlined, NotificationOutlined, PlusOutlined, ReloadOutlined, SafetyCertificateOutlined, SyncOutlined, UploadOutlined } from '@ant-design/icons'
import { clusterApi } from '../api'
import { automation } from '../api/ansible'
import type { Cluster } from '../api/types'
import { fmtTime } from '../utils'
import { useRemote } from '../hooks'
import LoadError from '../components/LoadError'
import JumpPicker from './ansible/JumpPicker'
import { can, canAccessCluster } from '../auth'

const states = [
  { value: '', label: '全部' },
  { value: 'online', label: '运行中' },
  { value: 'offline', label: '离线' },
  { value: 'unknown', label: '未知' },
]
const statusOf = (c: Cluster) => c.status === 'online' || c.status === 'offline' ? c.status : 'unknown'
const priority = { offline: 0, unknown: 1, online: 2 }
type ClusterInput = Parameters<typeof clusterApi.create>[0]

export default function Clusters() {
  const nav = useNavigate()
  const manage = can('clusters:manage')
  const canK8s = can('k8s:view')
  const canJump = can('ansible:view')
  const result = useRemote('clusters', clusterApi.list, 60)
  const { loading, reload: load } = result
  const list = (result.data || []).filter(c => canAccessCluster(c.id))
  const [keyword, setKeyword] = useState('')
  const [status, setStatus] = useState('')
  const [order, setOrder] = useState('default')
  const online = list.filter(c => c.status === 'online').length
  const offline = list.filter(c => c.status === 'offline').length
  const nodes = list.reduce((total, c) => total + c.nodeCount, 0)
  const [modalOpen, setModalOpen] = useState(false)
  const [editing, setEditing] = useState<Cluster | null>(null)
  const [saving, setSaving] = useState(false)
  const [checking, setChecking] = useState<string>('')
  const [form] = Form.useForm<ClusterInput>()
  const upload = useRef<File>()
  // 首页只在需要解析跳板名称时取主机清单。凭据仅供导入、编辑弹窗使用。
  const hosts = useRemote(canJump && (modalOpen || list.some(c => c.jumpHostId)) ? 'hosts' : null, automation.hosts.list)
  const credentials = useRemote(canJump && modalOpen ? 'credentials' : null, automation.credentials.list)
  const jumpNames = new Map(hosts.data?.map(h => [h.id, h.name]))
  const terms = keyword.trim().toLowerCase().split(/\s+/)
  const filtered = list.filter(c => {
    if (status && statusOf(c) !== status) return false
    if (!terms[0]) return true
    const fields = [c.name, c.server, c.note, c.currentContext, c.version, jumpNames.get(c.jumpHostId || '')].join(' ').toLowerCase()
    return terms.every(term => fields.includes(term))
  })
  if (order === 'issues') filtered.sort((a, b) => priority[statusOf(a)] - priority[statusOf(b)])
  if (order === 'nodes') filtered.sort((a, b) => b.nodeCount - a.nodeCount)
  if (order === 'name') filtered.sort((a, b) => a.name.localeCompare(b.name, 'zh-CN', { numeric: true }))
  const counts: Record<string, number> = { '': list.length, online, offline, unknown: list.length - online - offline }
  const clearFilters = () => { setKeyword(''); setStatus('') }

  const openCreate = () => {
    setEditing(null)
    form.resetFields()
    setModalOpen(true)
  }

  const openEdit = (c: Cluster) => {
    setEditing(c)
    form.resetFields()
    form.setFieldsValue({
      name: c.name, note: c.note, kubeconfig: '', context: '',
      jumpHostId: c.jumpHostId || undefined, jumpCredentialId: c.jumpCredentialId || undefined,
    })
    setModalOpen(true)
  }

  const submit = async () => {
    if (saving) return
    setSaving(true)
    try {
      const v = await form.validateFields()
      // 无清单权限或清单暂不可用时，更新名称、备注不能清掉已配置的跳板。
      const jump = canJump && hosts.data && credentials.data ? v : editing
      const payload = {
        ...v, kubeconfig: v.kubeconfig || '', note: v.note || '',
        jumpHostId: jump?.jumpHostId || '',
        jumpCredentialId: jump?.jumpHostId ? jump.jumpCredentialId || '' : '',
      }
      if (editing) {
        await clusterApi.update(editing.id, payload)
        message.success('集群已更新')
        setModalOpen(false)
        load()
      } else {
        const c = await clusterApi.create(payload)
        message.success('集群接入成功')
        setModalOpen(false)
        if (canK8s && canAccessCluster(c.id)) nav(`/clusters/${c.id}/overview`)
        else load()
      }
    } catch {
      /* 已提示 */
    } finally {
      setSaving(false)
    }
  }

  const check = async (c: Cluster) => {
    setChecking(c.id)
    try {
      const next = await clusterApi.check(c.id)
      if (next.status === 'online') message.success(`连接正常 · ${next.version}`)
      else message.warning('集群当前不可达')
      load()
    } catch {
      /* 已提示 */
    } finally {
      setChecking('')
    }
  }

  const actions: MenuProps['items'] = []
  if (canK8s) actions.push(
    { key: 'nodes', icon: <CloudServerOutlined />, label: '节点管理' },
    { key: 'events', icon: <NotificationOutlined />, label: '事件中心' },
    { key: 'diagnose', icon: <SafetyCertificateOutlined />, label: '巡检诊断' },
  )
  if (canK8s && manage) actions.push({ type: 'divider' })
  if (manage) actions.push(
    { key: 'edit', icon: <EditOutlined />, label: '编辑 / 更新 kubeconfig' },
    { key: 'del', icon: <DeleteOutlined />, label: '删除集群', danger: true },
  )
  const act = (c: Cluster, key: string) => {
    if (key === 'edit') return openEdit(c)
    if (key !== 'del') return nav('/clusters/' + c.id + '/' + key)
    Modal.confirm({
      title: `删除集群「${c.name}」？`,
      content: '仅删除平台内的集群接入记录与凭据，不会影响真实集群。',
      okButtonProps: { danger: true },
      onOk: async () => {
        await clusterApi.remove(c.id)
        message.success('已删除')
        load()
      },
    })
  }

  return (
    <div className="fleet">
      <div className="page-head">
        <div>
          <h2 className="page-title">集群管理</h2>
          <div className="page-desc">每分钟刷新{result.updated && ' · 最近更新 ' + result.updated.toLocaleTimeString('zh-CN', { hour12: false })}</div>
        </div>
        <div className="toolbar">
          <Button icon={<ReloadOutlined />} onClick={load} loading={loading}>刷新</Button>
          {manage && <Button type="primary" icon={<PlusOutlined />} onClick={openCreate}>导入集群</Button>}
        </div>
      </div>
      <LoadError {...result} />
      {loading && !result.data ? <div className="page-loading"><Spin /></div>
        : result.error && !result.data ? null
        : !list.length ? (
          <div className="page-card fleet-empty">
            <Empty description="还没有接入集群">
              <p>{manage ? '上传或粘贴 kubeconfig，验证连接后即可进入集群控制台。' : '当前角色没有接入集群的权限，请联系管理员。'}</p>
              {manage && <Button type="primary" icon={<PlusOutlined />} onClick={openCreate}>导入第一个集群</Button>}
            </Empty>
          </div>
        ) : (
          <>
            <div className="fleet-summary">
              {[
                { title: '接入集群', count: list.length, icon: <ClusterOutlined />, tone: 'blue' },
                { title: '运行中', count: online, icon: <CheckCircleOutlined />, tone: 'green' },
                { title: '离线', count: offline, icon: <ExclamationCircleOutlined />, tone: offline ? 'red' : 'gray' },
                { title: '节点总数', count: nodes, icon: <CloudServerOutlined />, tone: 'violet' },
              ].map(m => (
                <div key={m.title} className="fleet-metric">
                  <span className={'metric-icon ' + m.tone}>{m.icon}</span>
                  <div><span>{m.title}</span><strong>{m.count.toLocaleString()}</strong></div>
                </div>
              ))}
            </div>
            <section className="page-card fleet-list" data-actions={!!actions.length} aria-label="集群列表">
              <div className="fleet-tools">
                <div className="status-filter" role="group" aria-label="集群状态">
                  {states.filter(item => item.value !== 'unknown' || counts.unknown || status === item.value).map(item =>
                    <button key={item.value} type="button" aria-pressed={status === item.value} onClick={() => setStatus(item.value)}>
                      {item.label}<span>{counts[item.value]}</span>
                    </button>
                  )}
                </div>
                <div className="fleet-query">
                  <Input prefix={<SearchOutlined />} placeholder="名称、地址、版本或备注，空格组合" aria-label="搜索集群" allowClear value={keyword} onChange={e => setKeyword(e.target.value)} />
                  <Select aria-label="集群排序" value={order} onChange={setOrder} options={[
                    { value: 'default', label: '默认排序' }, { value: 'issues', label: '异常优先' },
                    { value: 'nodes', label: '节点数降序' }, { value: 'name', label: '名称升序' },
                  ]} />
                </div>
              </div>
              <div className="cluster-row cluster-labels">
                <span>集群名称 / 备注</span><span>状态</span><span>版本 / 节点</span>
                <span>API Server</span><span>最近在线时间</span><span>操作</span>
              </div>
              {filtered.map(c => (
                <article className="cluster-row cluster-card" data-status={statusOf(c)} key={c.id}>
                  <div className="cluster-identity">
                    <ClusterOutlined />
                    <div>
                      {canK8s
                        ? <Link className="cluster-card-name" to={'/clusters/' + c.id + '/overview'} title={c.name}>{c.name}</Link>
                        : <b className="cluster-card-name" title={c.name}>{c.name}</b>}
                      <span title={c.note || c.currentContext}>{c.note || c.currentContext || '暂无备注'}</span>
                    </div>
                  </div>
                  <span className="cluster-state" data-status={statusOf(c)}>
                    <i className="signal" />{states.find(item => item.value === statusOf(c))?.label}
                  </span>
                  <div className="cluster-version"><b>{c.version || '–'}</b><span>{c.nodeCount} 个节点</span></div>
                  <span className="cluster-server mono" title={c.server}>{c.server || '–'}
                    {c.jumpHostId && (
                      <span className="updated" style={{ display: 'block' }}>
                        {jumpNames.get(c.jumpHostId) ? '经跳板 ' + jumpNames.get(c.jumpHostId) : '已配置跳板'}
                      </span>
                    )}
                  </span>
                  <span className="cluster-time">{fmtTime(c.lastSeenAt, '暂无记录')}</span>
                  <div className="cluster-card-foot">
                    {canK8s && <Link to={'/clusters/' + c.id + '/overview'}>进入控制台 <ArrowRightOutlined /></Link>}
                    {manage && <Button type="link" loading={checking === c.id} disabled={!!checking && checking !== c.id}
                      icon={<SyncOutlined />} onClick={() => check(c)}>检测</Button>}
                    {(canK8s || manage) && (
                      <Dropdown trigger={['click']} menu={{ items: actions, onClick: ({ key }) => act(c, key) }}>
                        <Button type="text" aria-label={c.name + ' 更多操作'} icon={<MoreOutlined />} />
                      </Dropdown>
                    )}
                  </div>
                </article>
              ))}
              {!filtered.length && <Empty description="没有匹配的集群">
                <Button onClick={clearFilters}>清除筛选</Button>
              </Empty>}
              <footer className="fleet-footer">
                <span role="status">显示 {filtered.length} / {list.length} 个集群</span>
                {!!filtered.length && (keyword || status) && <Button type="link" size="small" onClick={clearFilters}>清除筛选</Button>}
              </footer>
            </section>
          </>
        )}

      <Modal
        title={editing ? '编辑集群' : '导入 Kubernetes 集群'}
        open={modalOpen}
        onOk={submit}
        onCancel={() => !saving && setModalOpen(false)}
        confirmLoading={saving}
        afterClose={() => { upload.current = undefined; form.resetFields() }}
        okText={editing ? '保存' : '校验并导入'}
        width={640}
        forceRender
      >
        <Form form={form} layout="vertical" style={{ marginTop: 8 }} disabled={saving}>
          <Form.Item name="name" label="集群名称" rules={[{ required: true, whitespace: true, message: '请输入集群名称' }]}>
            <Input placeholder="例如：prod-east / staging" maxLength={60} />
          </Form.Item>
          <Form.Item label="kubeconfig" required={!editing} extra={editing ? '留空表示不更换 kubeconfig' : '支持直接粘贴，或点击下方按钮上传 kubeconfig 文件（导入时会校验连通性）'}>
            <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
              <Form.Item name="kubeconfig" noStyle rules={editing ? [] : [{ required: true, whitespace: true, message: '请粘贴或上传 kubeconfig' }]}>
                <Input.TextArea rows={10} placeholder="apiVersion: v1&#10;kind: Config&#10;clusters: ..." style={{ fontFamily: 'Menlo, Consolas, monospace', fontSize: 12 }} spellCheck={false} autoComplete="off" />
              </Form.Item>
              <Upload
                accept=".yaml,.yml,.conf,.config,.txt,*"
                showUploadList={false}
                beforeUpload={(file) => {
                  upload.current = file
                  file.text().then(text => {
                    if (upload.current === file) form.setFieldValue('kubeconfig', text)
                  }).catch(() => {
                    if (upload.current === file) message.error('读取 kubeconfig 文件失败')
                  })
                  return false
                }}
              >
                <Button size="small" icon={<UploadOutlined />}>
                  从文件读取 kubeconfig
                </Button>
              </Upload>
            </div>
          </Form.Item>
          <Form.Item name="context" label="Context（可选）" extra="留空即自动使用 kubeconfig 的 current-context（推荐）；只有含多个 context 且要指定非默认项时才填写，且必须是 kubeconfig 里已有的 context 名">
            <Input placeholder="留空自动使用 current-context" autoComplete="off" />
          </Form.Item>
          <Form.Item name="note" label="备注">
            <Input placeholder="例如：北京生产集群 / 用途说明" maxLength={200} />
          </Form.Item>
          {canJump && <>
            <LoadError {...hosts} />
            <LoadError {...credentials} />
            {(hosts.loading || credentials.loading) && <Spin size="small" />}
            {hosts.data && credentials.data && <JumpPicker hosts={hosts.data} credentials={credentials.data} />}
          </>}
          {editing?.jumpHostId && (!hosts.data || !credentials.data) &&
            <p className="page-desc">将保留当前跳板机和登录凭据。</p>}
        </Form>
      </Modal>
    </div>
  )
}
