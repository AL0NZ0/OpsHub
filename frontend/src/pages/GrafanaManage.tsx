import { useEffect, useState } from 'react'
import { Button, Form, Input, Modal, Switch, Table, Tag, message } from 'antd'
import { PlusOutlined, ReloadOutlined } from '@ant-design/icons'
import { GRAFANA_INSTANCES_EVENT, grafanaApi } from '../api'
import type { GrafanaInstance } from '../api/types'

interface ManagerProps {
  /** 挂载后直接弹出「新增 Grafana 实例」表单（无实例空态引导用） */
  autoCreate?: boolean
  /** 新增 / 编辑 / 删除成功后的回调（供可视化大盘刷新实例列表） */
  onChanged?: () => void
}

/** Grafana 实例管理：嵌入「可视化大盘」的 Grafana 实例抽屉（供从 Grafana 实例导入看板） */
export function GrafanaManager({ autoCreate = false, onChanged }: ManagerProps) {
  const [rows, setRows] = useState<GrafanaInstance[]>([])
  const [loading, setLoading] = useState(false)
  const [modalOpen, setModalOpen] = useState(false)
  const [editing, setEditing] = useState<GrafanaInstance | null>(null)
  const [saving, setSaving] = useState(false)
  const [testing, setTesting] = useState('')
  const [form] = Form.useForm()

  const load = async () => {
    setLoading(true)
    try {
      setRows(await grafanaApi.list())
    } catch {
      /* 已提示 */
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => {
    load()
  }, [])

  const openCreate = () => {
    setEditing(null)
    form.resetFields()
    form.setFieldsValue({ isDefault: rows.length === 0, insecureTls: false })
    setModalOpen(true)
  }

  // 空态直接引导添加：挂载即打开新增表单
  useEffect(() => {
    if (autoCreate) openCreate()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  const changed = () => {
    window.dispatchEvent(new Event(GRAFANA_INSTANCES_EVENT))
    onChanged?.()
  }

  const openEdit = (g: GrafanaInstance) => {
    setEditing(g)
    form.setFieldsValue({ name: g.name, baseUrl: g.baseUrl, apiToken: '', isDefault: g.isDefault, insecureTls: g.insecureTls, note: g.note })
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
      const data: Record<string, any> = { name: v.name, baseUrl: v.baseUrl, isDefault: !!v.isDefault, insecureTls: !!v.insecureTls, note: v.note || '' }
      if (v.apiToken) data.apiToken = v.apiToken
      if (editing) {
        await grafanaApi.update(editing.id, data)
        message.success('Grafana 实例已更新')
      } else {
        await grafanaApi.create(data)
        message.success('Grafana 实例已添加')
      }
      setModalOpen(false)
      await load()
      changed()
    } finally {
      setSaving(false)
    }
  }

  const test = async (g: GrafanaInstance) => {
    setTesting(g.id)
    try {
      const res = await grafanaApi.test(g.id)
      message.success(`连接成功 · Grafana ${res.health?.version || ''}`)
    } catch {
      /* 已提示 */
    } finally {
      setTesting('')
    }
  }

  return (
    <>
      <div className="list-toolbar">
        <div className="list-toolbar-left" />
        <div className="list-toolbar-right">
          <Button icon={<ReloadOutlined />} onClick={load} loading={loading}>
            刷新
          </Button>
          <Button type="primary" icon={<PlusOutlined />} onClick={openCreate}>
            新增 Grafana 实例
          </Button>
        </div>
      </div>

      <Table
        rowKey="id"
        size="small"
        loading={loading}
        dataSource={rows}
        pagination={false}
        locale={{ emptyText: '还没有配置 Grafana 实例' }}
        columns={[
          {
            title: '名称',
            dataIndex: 'name',
            width: 200,
            render: (v: string, r: GrafanaInstance) => (
              <span>
                {v} {r.isDefault && <Tag color="blue">默认</Tag>}
              </span>
            ),
          },
          { title: '地址', dataIndex: 'baseUrl', ellipsis: true, render: (v: string) => <span className="mono">{v}</span> },
          { title: 'API Token', dataIndex: 'hasToken', width: 110, render: (v: boolean) => (v ? <Tag color="success">已配置</Tag> : <Tag>未配置</Tag>) },
          { title: '跳过 TLS 校验', dataIndex: 'insecureTls', width: 130, render: (v: boolean) => (v ? '是' : '否') },
          { title: '备注', dataIndex: 'note', ellipsis: true },
          {
            title: '操作',
            width: 250,
            render: (_: any, r: GrafanaInstance) => (
              <>
                <Button type="link" size="small" style={{ padding: 0, marginRight: 12 }} loading={testing === r.id} onClick={() => test(r)}>
                  测试连接
                </Button>
                <Button type="link" size="small" style={{ padding: 0, marginRight: 12 }} onClick={() => openEdit(r)}>
                  编辑
                </Button>
                <Button
                  type="link"
                  size="small"
                  danger
                  style={{ padding: 0 }}
                  onClick={() =>
                    Modal.confirm({
                      title: `删除 Grafana 实例「${r.name}」？`,
                      content: '删除后将无法再从该 Grafana 实例导入看板（不影响已导入本平台的看板）。',
                      okButtonProps: { danger: true },
                      onOk: async () => {
                        await grafanaApi.remove(r.id)
                        message.success('已删除')
                        await load()
                        changed()
                      },
                    })
                  }
                >
                  删除
                </Button>
              </>
            ),
          },
        ] as any}
      />

      <Modal title={editing ? '编辑 Grafana 实例' : '新增 Grafana 实例'} open={modalOpen} onOk={submit} onCancel={() => setModalOpen(false)} confirmLoading={saving} width={560} forceRender destroyOnHidden>
        <Form form={form} layout="vertical" style={{ marginTop: 12 }}>
          <Form.Item name="name" label="名称" rules={[{ required: true, message: '请输入名称' }]}>
            <Input placeholder="例如：生产监控 Grafana" />
          </Form.Item>
          <Form.Item name="baseUrl" label="Grafana 地址" rules={[{ required: true, message: '请输入地址' }]} extra="例如 http://grafana.monitoring.svc:3000 或 https://grafana.example.com">
            <Input placeholder="http://127.0.0.1:3000" className="mono" />
          </Form.Item>
          <Form.Item name="apiToken" label="API Token（Service Account Token，可选）" extra={editing?.hasToken ? '已配置 token；留空保持不变，填写则覆盖' : '用于服务端代理访问 Grafana API 与看板，强烈建议配置'}>
            <Input.Password placeholder="glsa_xxx" autoComplete="off" />
          </Form.Item>
          <Form.Item name="note" label="备注">
            <Input placeholder="例如：对应生产集群监控" />
          </Form.Item>
          <div style={{ display: 'flex', gap: 32 }}>
            <Form.Item name="isDefault" label="设为默认实例" valuePropName="checked">
              <Switch />
            </Form.Item>
            <Form.Item name="insecureTls" label="跳过 TLS 证书校验" valuePropName="checked" tooltip="Grafana 使用自签证书时开启">
              <Switch />
            </Form.Item>
          </div>
        </Form>
      </Modal>
    </>
  )
}
