import { useRemote } from '../hooks'
import LoadError from '../components/LoadError'
import { useEffect, useState } from 'react'
import { useNavigate, useSearchParams } from 'react-router-dom'
import { Alert, Button, Checkbox, Collapse, Empty, Form, Input, InputNumber, Modal, Select, Spin, Switch, Tag, Tooltip, message } from 'antd'
import { DeleteOutlined, EditOutlined, LineChartOutlined, PlusOutlined, ReloadOutlined, SearchOutlined, ThunderboltOutlined } from '@ant-design/icons'
import { DATASOURCES_EVENT, datasourceApi, type DataSource } from '../api'
import { DS_TYPE_META, dsTypeMeta } from '../dsMeta'
import { can } from '../auth'

const esDefaults = { indexPattern: 'dw_syslog_*', timeField: '@timestamp', messageField: 'message' }
const formColumns = { display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(min(215px, 100%), 1fr))', gap: '0 16px' }
const fieldName = /^[a-zA-Z0-9_@][a-zA-Z0-9_@-]*(?:\.[a-zA-Z0-9_@-]+)*$/

function validatePublicHeaders(value: string) {
  for (const line of (value || '').split('\n')) {
    if (!line.trim()) continue
    const name = line.split(':', 1)[0].trim()
    if (!line.includes(':') || !name) throw new Error('请按每行一个 Key: Value 的格式填写')
    if (/authorization|cookie|token|apikey|secret|password|credential/i.test(name.replace(/[-_]/g, ''))) {
      throw new Error('自定义请求头会明文保存，请改用认证方式填写凭据')
    }
  }
}

function parseHeaders(text: string): Record<string, string> {
  const out: Record<string, string> = {}
  for (const raw of (text || '').split('\n')) {
    const line = raw.trim()
    if (!line) continue
    const idx = line.indexOf(':')
    if (idx <= 0) continue
    const k = line.slice(0, idx).trim()
    const v = line.slice(idx + 1).trim()
    if (k) out[k] = v
  }
  return out
}

function headersToText(extra?: Record<string, any>): string {
  const h = extra?.headers
  if (!h || typeof h !== 'object') return ''
  return Object.entries(h)
    .map(([k, v]) => `${k}: ${v}`)
    .join('\n')
}

interface ModalProps {
  open: boolean
  editing: DataSource | null
  initialType: string
  hasAny: boolean
  onClose: () => void
  onSaved: (ds: DataSource) => void
}

function DataSourceModal({ open, editing, initialType, hasAny, onClose, onSaved }: ModalProps) {
  const [form] = Form.useForm()
  const [saving, setSaving] = useState(false)
  const authType = Form.useWatch('authType', form)
  const url: string = Form.useWatch('url', form) || ''
  const typeVal = Form.useWatch('type', form) || 'prometheus'
  const typeMeta = dsTypeMeta(typeVal)
  const isES = typeVal === 'elasticsearch'
  const isLoki = typeVal === 'loki'
  const isLog = isES || isLoki
  const [advancedOpen, setAdvancedOpen] = useState(false)

  useEffect(() => {
    if (!open) return
    setAdvancedOpen(!!editing?.extra?.requiresReview)
    form.resetFields()
    if (editing) {
      form.setFieldsValue({
        name: editing.name,
        type: editing.type,
        url: editing.url,
        authType: editing.authType || 'none',
        username: editing.username || '',
        secret: '',
        note: editing.note || '',
        isDefault: editing.isDefault,
        insecureTls: editing.insecureTls,
        timeoutSeconds: Number(editing.extra?.timeoutSeconds) || 30,
        headersText: headersToText(editing.extra),
        indexPattern: editing.extra?.indexPattern || esDefaults.indexPattern,
        timeField: editing.extra?.timeField || esDefaults.timeField,
        messageField: editing.extra?.messageField || esDefaults.messageField,
      })
    } else {
      form.setFieldsValue({
        name: '',
        type: initialType,
        ...esDefaults,
        url: '',
        authType: 'none',
        username: '',
        secret: '',
        note: '',
        isDefault: !hasAny,
        insecureTls: false,
        timeoutSeconds: 30,
        headersText: '',
      })
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, editing, initialType])

  const username: string = Form.useWatch('username', form) || ''
  const root = url.trim().replace(/\/+$/, '')
  const baseURL = isES ? root : root.replace(isLoki ? /\/loki\/api\/v1$/i : /\/api\/v1$/i, '')
  const urlChanged = editing?.hasSecret && editing.authType === authType &&
    editing.url !== (/^https?:\/\//.test(baseURL) ? baseURL : `http://${baseURL}`)
  const userChanged = editing && authType === 'basic' && editing.username !== username.trim()
  const secretRequired = !editing || editing.authType !== authType || !editing.hasSecret || !!urlChanged || !!userChanged
  const secretHint = urlChanged ? '服务地址已变化，请重新填写凭据。' : userChanged ? '用户名已变化，请重新填写密码。' : !secretRequired ? '已配置凭据，留空保持不变' : undefined

  const submit = async () => {
    if (saving) return
    let v: any
    try {
      v = await form.validateFields()
    } catch {
      if (form.getFieldError('headersText').length || form.getFieldError('timeoutSeconds').length) setAdvancedOpen(true)
      return
    }
    setSaving(true)
    try {
      const headers = parseHeaders(v.headersText || '')
      const extra: Record<string, any> = { timeoutSeconds: Number(v.timeoutSeconds) || 30 }
      if (Object.keys(headers).length) extra.headers = headers
      if (v.type === 'elasticsearch') {
        extra.indexPattern = v.indexPattern.trim()
        extra.timeField = v.timeField.trim()
        extra.messageField = v.messageField.trim()
      }
      const data: Record<string, any> = {
        updatedAt: editing?.updatedAt,
        confirmReplaceHidden: v.confirmReplaceHidden || undefined,
        name: v.name.trim(),
        type: v.type,
        url: v.url.trim(),
        authType: v.authType,
        username: v.authType === 'basic' ? (v.username || '').trim() : '',
        insecureTls: !!v.insecureTls,
        isDefault: !!v.isDefault,
        note: (v.note || '').trim(),
        extra,
      }
      if (v.authType !== 'none' && v.secret) data.secret = v.authType === 'basic' ? v.secret : v.secret.trim()
      const saved = editing ? await datasourceApi.update(editing.id, data) : await datasourceApi.create(data)
      message.success(editing ? '数据源已更新' : '数据源已添加')
      onSaved(saved)
    } catch {
      /* 已提示 */
    } finally {
      setSaving(false)
    }
  }

  return (
    <Modal
      title={editing ? '编辑数据源' : '新增数据源'}
      open={open}
      onOk={submit}
      onCancel={() => { if (!saving) onClose() }}
      cancelButtonProps={{ disabled: saving }}
      afterClose={() => form.resetFields(['secret'])}
      confirmLoading={saving}
      width={640}
      styles={{ body: { maxHeight: 'calc(100dvh - 200px)', overflow: 'auto', paddingInline: 3 } }}
      centered
      okText={editing ? '保存' : '添加'}
      destroyOnHidden
      forceRender
    >
      <Form form={form} disabled={saving} layout="vertical" style={{ marginTop: 12 }}
        onValuesChange={fields => {
          if ('type' in fields) form.setFieldsValue({ url: '', authType: 'none', username: '', secret: '', headersText: '' })
          if ('authType' in fields) form.setFieldsValue({ username: '', secret: '' })
        }}>
        {editing?.extra?.requiresReview && <>
          <Alert showIcon type="warning" message="旧配置含已隐藏的地址或请求头。请重新填写所需的认证和请求头，留空会清除原请求头。" />
          <Form.Item name="confirmReplaceHidden" valuePropName="checked" rules={[{ validator: (_, v) => v ? Promise.resolve() : Promise.reject(new Error('请先确认覆盖已隐藏的配置')) }]}>
            <Checkbox>确认用本次填写的配置替换已隐藏的内容</Checkbox>
          </Form.Item>
        </>}
        <Form.Item name="type" label="数据源类型" rules={[{ required: true, message: '请选择类型' }]} extra={typeMeta.desc}>
          <Select
            disabled={!!editing}
            options={Object.entries(DS_TYPE_META).map(([k, m]) => ({
              value: k,
              label: m.label,
              disabled: !m.enabled,
            }))}
          />
        </Form.Item>
        <div style={formColumns}>
          <Form.Item name="name" label="名称" rules={[{ required: true, whitespace: true, message: '请输入名称' }]}>
            <Input placeholder={isLog ? '生产日志' : '生产 Prometheus'} />
          </Form.Item>
          <Form.Item name="authType" label="认证方式">
            <Select
              options={[
                { value: 'none', label: '无认证' },
                { value: 'basic', label: '基本认证（Basic Auth）' },
                { value: 'bearer', label: 'Bearer Token' },
                ...(isES ? [{ value: 'apikey', label: 'API Key' }] : []),
              ]}
            />
          </Form.Item>
        </div>
        <Form.Item
          name="url"
          label="服务地址"
          rules={[{ required: true, whitespace: true, message: '请输入服务地址' }]}
          extra={isES ? '填写 Elasticsearch 根地址或反向代理前缀，索引和认证信息请分开填写。'
            : isLoki ? '填写 Loki 根地址或反向代理前缀，无需添加 /loki/api/v1。认证信息请分开填写。'
              : '填写数据源根地址，无需添加 /api/v1。'}
        >
          <Input placeholder={typeMeta.urlPlaceholder} className="mono" />
        </Form.Item>
        {authType === 'basic' && (
          <div style={formColumns}>
            <Form.Item name="username" label="用户名" rules={[{ required: true, message: '请输入用户名' }]}>
              <Input placeholder="username" autoComplete="off" />
            </Form.Item>
            <Form.Item
              name="secret"
              label="密码"
              rules={[{ required: secretRequired, message: '请输入密码' }]}
              extra={secretHint}
            >
              <Input.Password placeholder={!secretRequired ? '••••••••' : '请输入密码'} autoComplete="new-password" />
            </Form.Item>
          </div>
        )}
        {(authType === 'bearer' || authType === 'apikey') && (
          <Form.Item
            name="secret"
            label={authType === 'apikey' ? 'API Key（encoded）' : 'Bearer Token'}
            rules={[
              { required: secretRequired, whitespace: true, message: authType === 'apikey' ? '请输入 API Key' : '请输入 Token' },
              { pattern: /^\S+$/, message: '仅填写凭据值，无需添加认证前缀或空格' },
            ]}
            extra={secretHint || (authType === 'apikey' ? '填写 API Key 创建结果中的 encoded 值。' : '填写 Token 值，无需 Bearer 前缀。')}
          >
            <Input.Password placeholder={!secretRequired ? '••••••••' : authType === 'apikey' ? 'encoded' : 'token'} autoComplete="new-password" />
          </Form.Item>
        )}
        {isES && <>
          <Form.Item name="indexPattern" label="索引模式" extra="填写一个索引、别名或通配符模式。日志查询将限定在该范围。"
            rules={[
              { required: true, message: '请填写索引模式' },
              { pattern: /^[a-z0-9][a-z0-9_.*-]*$/, max: 255, message: '用小写字母或数字开头，可包含 _ . - *，最多 255 个字符' },
            ]}>
            <Input className="mono" placeholder={esDefaults.indexPattern} spellCheck={false} />
          </Form.Item>
          <div style={formColumns}>
            {(['timeField', 'messageField'] as const).map(key => (
              <Form.Item key={key} name={key} label={key === 'timeField' ? '时间字段' : '消息字段'}
                tooltip={key === 'timeField' ? '用于排序、时间范围和分布统计，请使用日期类型字段' : '用作关键字查询和列表正文，支持用点号指定嵌套字段'}
                rules={[
                  { required: true, message: '请输入字段名' },
                  { pattern: fieldName, max: 128, message: '字段名无效，请检查字符和点号，长度不超过 128' },
                ]}>
                <Input className="mono" placeholder={esDefaults[key]} spellCheck={false} />
              </Form.Item>
            ))}
          </div>
        </>}
        <Collapse
          ghost
          size="small"
          activeKey={advancedOpen ? ['adv'] : []}
          onChange={keys => setAdvancedOpen(keys.includes('adv'))}
          style={{ marginBottom: 8 }}
          items={[
            {
              key: 'adv',
              forceRender: true,
              label: '高级选项（超时、自定义请求头、TLS）',
              children: (
                <>
                  <div style={formColumns}>
                    <Form.Item name="timeoutSeconds" label="请求超时（秒）" tooltip="单次查询请求的超时时间，1-300 秒，默认 30 秒">
                      <InputNumber min={1} max={300} precision={0} style={{ width: '100%' }} addonAfter="秒" />
                    </Form.Item>
                    <Form.Item name="insecureTls" label="跳过 TLS 证书校验" valuePropName="checked" tooltip="数据源使用自签证书时开启">
                      <Switch />
                    </Form.Item>
                  </div>
                  <Form.Item
                    name="headersText"
                    label="自定义请求头（可选）"
                    extra="每行一个 Key: Value。请求头会明文保存，仅填写可公开的内容。"
                    rules={[{ validator: async (_, value) => validatePublicHeaders(value) }]}
                  >
                    <Input.TextArea rows={2} className="mono" placeholder={'X-Scope-OrgID: tenant-a'} spellCheck={false} />
                  </Form.Item>
                </>
              ),
            },
          ]}
        />
        <div style={formColumns}>
          <Form.Item name="note" label="备注">
            <Input placeholder={isLog ? '生产系统日志，保留 7 天' : '生产集群指标，保留 15 天'} />
          </Form.Item>
          <Form.Item name="isDefault" label="设为默认数据源" valuePropName="checked" tooltip="数据查询默认选中此数据源。全平台只有一个默认数据源。">
            <Switch />
          </Form.Item>
        </div>
      </Form>
    </Modal>
  )
}

interface ManagerProps {
  autoCreate?: boolean
  initialType?: string
  onChanged?: () => void
}

/** 数据源管理主体：可独立成页，也可嵌入其他页面 */
export function DataSourceManager({ autoCreate = false, initialType = 'prometheus', onChanged }: ManagerProps) {
  const nav = useNavigate()
  const canManage = can('datasources:manage')
  const canQuery = can('query:view')
  const sources = useRemote('datasources', datasourceApi.list)
  const { loading, reload: load } = sources
  const rows = sources.data || []
  const [modalOpen, setModalOpen] = useState(false)
  const [editing, setEditing] = useState<DataSource | null>(null)
  const [testing, setTesting] = useState('')
  const [createOnLoad, setCreateOnLoad] = useState(autoCreate)

  useEffect(() => {
    if (createOnLoad && canManage && !loading) {
      setCreateOnLoad(false)
      setModalOpen(true)
    }
  }, [createOnLoad, canManage, loading])

  const changed = () => {
    window.dispatchEvent(new Event(DATASOURCES_EVENT))
    onChanged?.()
  }

  const openCreate = () => {
    setEditing(null)
    setModalOpen(true)
  }

  const openEdit = (ds: DataSource) => {
    setEditing(ds)
    setModalOpen(true)
  }

  const test = async (ds: DataSource) => {
    setTesting(ds.id)
    try {
      const res = await datasourceApi.test(ds.id)
      const meta = dsTypeMeta(ds.type)
      message.success([`连接成功 · ${meta.label}${res.version ? ' ' + res.version : ''}`, res.message].filter(Boolean).join(' · '))
    } catch {
      /* 已提示 */
    } finally {
      setTesting('')
    }
  }

  const remove = (ds: DataSource) => {
    Modal.confirm({
      title: `删除数据源「${ds.name}」？`,
      content: '删除后基于该数据源的查询与历史记录将无法继续使用，操作不可撤销。',
      okText: '确认删除',
      okButtonProps: { danger: true },
      onOk: async () => {
        await datasourceApi.remove(ds.id)
        message.success('已删除')
        await load()
        changed()
      },
    })
  }

  return (
    <>
      <div className="list-toolbar">
        <div className="ds-toolbar-hint">
          共 <b>{rows.length}</b> 个数据源
        </div>
        <div className="list-toolbar-right">
          <Button icon={<ReloadOutlined />} onClick={() => load()} loading={loading}>
            刷新
          </Button>
          {canManage && (
            <Button type="primary" icon={<PlusOutlined />} onClick={openCreate}>
              新增数据源
            </Button>
          )}
        </div>
      </div>

      <LoadError {...sources} />
      {sources.error && !sources.data ? null : loading && rows.length === 0 ? (
        <div style={{ textAlign: 'center', padding: 64 }}>
          <Spin />
        </div>
      ) : !rows.length && !canManage ? (
        <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="暂无数据源，请联系管理员添加" />
      ) : (
        <div className="ds-grid">
          {rows.map((ds) => {
            const tm = dsTypeMeta(ds.type)
            const headers = Object.keys(ds.extra?.headers || {})
            return (
              <div className="ds-card" key={ds.id} data-ds-name={ds.name}>
                <div className="ds-card-head">
                  <div className="ds-card-icon" style={{ color: tm.color, background: tm.bg }}>
                    {tm.icon}
                  </div>
                  <div style={{ minWidth: 0, flex: 1 }}>
                    <div className="ds-card-name">
                      <span className="ds-card-name-txt">{ds.name}</span>
                      {ds.isDefault && (
                        <Tag color="blue" style={{ margin: 0 }}>
                          默认
                        </Tag>
                      )}
                    </div>
                    <Tooltip title={ds.url}>
                      <div className="ds-card-url mono">{ds.url}</div>
                    </Tooltip>
                  </div>
                  <Tag className="ds-type-tag" style={{ color: tm.color, borderColor: tm.color + '66', background: tm.bg }}>
                    {tm.label}
                  </Tag>
                </div>
                <div className="ds-card-meta">
                  <div className="ds-meta-row">
                    <span className="ds-meta-label">认证</span>
                    <span>
                      {ds.authType === 'basic' && `基本认证 · ${ds.username}`}
                      {ds.authType === 'bearer' && 'Bearer Token'}
                      {ds.authType === 'apikey' && 'API Key'}
                      {(!ds.authType || ds.authType === 'none') && '无认证'}
                      {headers.length > 0 && ` · 自定义请求头 ${headers.length} 个`}
                    </span>
                  </div>
                  {ds.type === 'elasticsearch' && (
                    <>
                      <div className="ds-meta-row">
                        <span className="ds-meta-label">索引</span>
                        <span className="ds-meta-note mono">{ds.extra?.indexPattern || esDefaults.indexPattern}</span>
                      </div>
                      <div className="ds-meta-row">
                        <span className="ds-meta-label">字段</span>
                        <span className="ds-meta-note mono">{ds.extra?.timeField || esDefaults.timeField} · {ds.extra?.messageField || esDefaults.messageField}</span>
                      </div>
                    </>
                  )}
                  {ds.type === 'loki' && (
                    <div className="ds-meta-row">
                      <span className="ds-meta-label">查询</span>
                      <span className="ds-meta-note">LogQL · 标签过滤与关键词检索</span>
                    </div>
                  )}
                  {ds.note && (
                    <div className="ds-meta-row">
                      <span className="ds-meta-label">备注</span>
                      <span className="ds-meta-note">{ds.note}</span>
                    </div>
                  )}
                </div>
                <div className="ds-card-actions">
                  {tm.enabled && canQuery && (
                    <Button size="small" type="primary" icon={ds.type === 'prometheus' ? <LineChartOutlined /> : <SearchOutlined />} onClick={() => nav('/query?ds=' + ds.id)}>
                      {ds.type === 'prometheus' ? '指标查询' : '日志查询'}
                    </Button>
                  )}
                  {canManage && (
                    <>
                      <Button size="small" icon={<ThunderboltOutlined />} loading={testing === ds.id} onClick={() => test(ds)}>
                        测试连接
                      </Button>
                      <Button size="small" icon={<EditOutlined />} onClick={() => openEdit(ds)}>
                        编辑
                      </Button>
                      <Button size="small" danger icon={<DeleteOutlined />} onClick={() => remove(ds)}>
                        删除
                      </Button>
                    </>
                  )}
                </div>
              </div>
            )
          })}

          {canManage && (
            <button type="button" className="ds-card ds-card-add" onClick={openCreate}>
              <PlusOutlined style={{ fontSize: 22 }} />
              <div className="ds-add-title">新增数据源</div>
              <div className="ds-add-sub">Prometheus 指标查询 · Elasticsearch / Loki 日志检索</div>
            </button>
          )}
        </div>
      )}

      <DataSourceModal
        open={modalOpen}
        editing={editing}
        initialType={initialType}
        hasAny={!sources.data || rows.length > 0}
        onClose={() => setModalOpen(false)}
        onSaved={async () => {
          setModalOpen(false)
          await load()
          changed()
        }}
      />
    </>
  )
}

export default function DataSources() {
  const [sp] = useSearchParams()
  return (
    <div>
      <div className="page-head">
        <div>
          <h2 className="page-title">
            数据源 <span className="page-kind">Data Sources</span>
          </h2>
          <div className="page-desc">
            接入 Prometheus 指标、Elasticsearch 和 Loki 日志，测试连接并设置默认查询数据源。
          </div>
        </div>
      </div>
      <div className="page-card">
        <DataSourceManager autoCreate={sp.get('create') === '1'}
          initialType={['elasticsearch', 'loki'].includes(sp.get('type') || '') ? (sp.get('type') as string) : 'prometheus'} />
      </div>
    </div>
  )
}
