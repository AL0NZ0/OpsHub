import { useEffect, useState } from 'react'
import { Link, useNavigate } from 'react-router-dom'
import { Button, Dropdown, Empty, Form, Input, Modal, Spin, Upload, message } from 'antd'
import { ArrowRightOutlined, CheckCircleOutlined, ClusterOutlined, CloudServerOutlined, DeleteOutlined, ExclamationCircleOutlined, SearchOutlined, EditOutlined, MoreOutlined, PlusOutlined, ReloadOutlined, SyncOutlined, UploadOutlined } from '@ant-design/icons'
import { clusterApi } from '../api'
import { automation, type Credential, type Host } from '../api/ansible'
import type { Cluster } from '../api/types'
import { fmtTime } from '../utils'
import { useRemote } from '../hooks'
import LoadError from '../components/LoadError'
import JumpPicker from './ansible/JumpPicker'
import { can } from '../auth'

const states = [
  { value: '', label: '全部' },
  { value: 'online', label: '运行中' },
  { value: 'offline', label: '离线' },
  { value: 'unknown', label: '未知' },
]
const statusOf = (c: Cluster) => c.status === 'online' || c.status === 'offline' ? c.status : 'unknown'


export default function Clusters() {
  const nav = useNavigate()
  const manage = can('clusters:manage')
  const canK8s = can('k8s:view')
  const result = useRemote('clusters', clusterApi.list, 60)
  const { loading, reload: load } = result
  const list = result.data || []
  const [keyword, setKeyword] = useState('')
  const [status, setStatus] = useState('')
  const query = keyword.trim().toLowerCase()
  const filtered = list.filter(c => (!status || statusOf(c) === status) &&
    [c.name, c.server, c.note, c.currentContext, c.version].some(v => v?.toLowerCase().includes(query)))
  const online = list.filter(c => c.status === 'online').length
  const offline = list.filter(c => c.status === 'offline').length
  const nodes = list.reduce((total, c) => total + c.nodeCount, 0)
  const [modalOpen, setModalOpen] = useState(false)
  const [editing, setEditing] = useState<Cluster | null>(null)
  const [saving, setSaving] = useState(false)
  const [checking, setChecking] = useState<string>('')
  const [form] = Form.useForm()
  // 跳板机与凭据来自主机清单：集群本身不单独维护一套跳板资源。
  const [jumpHosts, setJumpHosts] = useState<Host[]>([])
  const [jumpCreds, setJumpCreds] = useState<Credential[]>([])

  const loadJumpOptions = async () => {
    try {
      const catalog = await automation.catalog(new AbortController().signal)
      setJumpHosts(catalog.hosts)
      setJumpCreds(catalog.credentials)
    } catch {
      // 拿不到主机清单时，跳板选择留空即可直连，不阻塞导入。
      setJumpHosts([])
      setJumpCreds([])
    }
  }

  // 列表要显示「经哪台跳板」，所以进页面就加载一次，而不是等打开弹窗。
  // 没有 ansible:view 权限时接口会拒绝，此时不显示跳板名称即可。
  useEffect(() => { void loadJumpOptions() }, [])

  const openCreate = () => {
    setEditing(null)
    form.resetFields()
    setModalOpen(true)
  }

  const openEdit = (c: Cluster) => {
    setEditing(c)
    form.setFieldsValue({
      name: c.name, note: c.note, kubeconfig: '', context: '',
      jumpHostId: c.jumpHostId || undefined, jumpCredentialId: c.jumpCredentialId || undefined,
    })
    setModalOpen(true)
  }

  const submit = async () => {
    let v: any
    try {
      v = await form.validateFields()
    } catch {
      return
    }
    setSaving(true)
    try {
      if (editing) {
        await clusterApi.update(editing.id, {
          name: v.name, note: v.note || '', kubeconfig: v.kubeconfig || '', context: v.context || '',
          jumpHostId: v.jumpHostId || '', jumpCredentialId: v.jumpCredentialId || '',
        })
        message.success('集群已更新')
        setModalOpen(false)
        load()
      } else {
        const c = await clusterApi.create({
          name: v.name, kubeconfig: v.kubeconfig, context: v.context, note: v.note,
          jumpHostId: v.jumpHostId || '', jumpCredentialId: v.jumpCredentialId || '',
        })
        message.success('集群接入成功')
        setModalOpen(false)
        nav(`/clusters/${c.id}/overview`)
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

  return (
    <div className="fleet">
      <div className="page-head">
        <div>
          <h2 className="page-title">集群管理</h2>
          <div className="page-desc">集中查看 Kubernetes 集群的连接状态与节点规模。</div>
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
            <section className="page-card fleet-list" aria-label="集群列表">
              <div className="fleet-tools">
                <div className="status-filter">
                  {states.filter(item => item.value !== 'unknown' || list.length > online + offline || status === item.value).map(item =>
                    <button key={item.value} type="button" aria-pressed={status === item.value} onClick={() => setStatus(item.value)}>{item.label}</button>
                  )}
                </div>
                <Input prefix={<SearchOutlined />} placeholder="搜索名称、地址、版本或备注" aria-label="搜索集群" allowClear value={keyword} onChange={e => setKeyword(e.target.value)} />
              </div>
              <div className="cluster-row cluster-labels">
                <span>集群名称 / 备注</span><span>状态</span><span>版本 / 节点</span>
                <span>API Server</span><span>最近在线时间</span><span>操作</span>
              </div>
              {filtered.map(c => (
                <article className="cluster-row cluster-card" key={c.id}>
                  <div className="cluster-identity">
                    <ClusterOutlined />
                    <div>
                      <Link className="cluster-card-name" to={'/clusters/' + c.id + '/overview'} title={c.name}>{c.name}</Link>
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
                        经跳板 {jumpHosts.find(h => h.id === c.jumpHostId)?.name || '已配置'}
                      </span>
                    )}
                  </span>
                  <span className="cluster-time">{fmtTime(c.lastSeenAt, '暂无记录')}</span>
                  <div className="cluster-card-foot">
                    {canK8s && <Link to={'/clusters/' + c.id + '/overview'}>进入控制台 <ArrowRightOutlined /></Link>}
                    {manage && (
                      <>
                        <Button type="link" loading={checking === c.id} disabled={!!checking && checking !== c.id}
                          icon={<SyncOutlined />} onClick={() => check(c)}>检测</Button>
                        <Dropdown trigger={['click']}
                          menu={{
                            items: [
                              { key: 'edit', icon: <EditOutlined />, label: '编辑 / 更新 kubeconfig' },
                              { key: 'del', icon: <DeleteOutlined />, label: '删除集群', danger: true },
                            ],
                            onClick: ({ key }) => {
                              if (key === 'edit') openEdit(c)
                              if (key === 'del') {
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
                            },
                          }}
                        >
                          <Button type="text" aria-label={c.name + ' 更多操作'} icon={<MoreOutlined />} />
                        </Dropdown>
                      </>
                    )}
                  </div>
                </article>
              ))}
              {!filtered.length && <Empty description="没有匹配的集群">
                <Button onClick={() => { setKeyword(''); setStatus('') }}>清除筛选</Button>
              </Empty>}
              <footer className="fleet-footer">
                <span>共 {filtered.length} 个集群</span>
                <span>每分钟自动刷新{result.updated && ' · 更新于 ' + result.updated.toLocaleTimeString('zh-CN', { hour12: false })}</span>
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
        okText={editing ? '保存' : '校验并导入'}
        width={640}
        forceRender
      >
        <Form form={form} layout="vertical" style={{ marginTop: 8 }}>
          <Form.Item name="name" label="集群名称" rules={[{ required: true, whitespace: true, message: '请输入集群名称' }]}>
            <Input placeholder="例如：prod-east / staging" maxLength={60} />
          </Form.Item>
          <Form.Item label="kubeconfig" required={!editing} extra={editing ? '留空表示不更换 kubeconfig' : '支持直接粘贴，或点击右侧按钮上传 kubeconfig 文件（导入时会校验连通性）'}>
            <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
              <Form.Item name="kubeconfig" noStyle rules={editing ? [] : [{ required: true, message: '请粘贴或上传 kubeconfig' }]}>
                <Input.TextArea rows={10} placeholder="apiVersion: v1&#10;kind: Config&#10;clusters: ..." style={{ fontFamily: 'Menlo, Consolas, monospace', fontSize: 12 }} spellCheck={false} autoComplete="off" />
              </Form.Item>
              <Upload
                accept=".yaml,.yml,.conf,.config,.txt,*"
                showUploadList={false}
                beforeUpload={(file) => {
                  file.text().then((t) => form.setFieldValue('kubeconfig', t))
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
          <JumpPicker hosts={jumpHosts} credentials={jumpCreds} />
        </Form>
      </Modal>
    </div>
  )
}
