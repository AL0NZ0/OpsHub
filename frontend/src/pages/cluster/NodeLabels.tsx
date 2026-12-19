import { useState } from 'react'
import { Alert, Button, Drawer, Form, Input, Modal, Space, Table, Tag, message } from 'antd'
import { PlusOutlined, SearchOutlined } from '@ant-design/icons'
import { k8sApi } from '../../api'
import { ApiError } from '../../api/client'
import { useClusterCtx } from '../../hooks'

type Label = { key: string; value: string }
type Change = Label & { action: 'add' | 'remove' }
interface Props {
  node: { name: string; uid: string; labels?: Record<string, string> | null }
  close: () => void
  refresh: () => Promise<void>
}

const labelPart = /^[a-zA-Z0-9](?:[a-zA-Z0-9_.-]{0,61}[a-zA-Z0-9])?$/
const prefixPart = /^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$/

export default function NodeLabels({ node, close, refresh }: Props) {
  const { clusterId, cluster } = useClusterCtx()
  const [form] = Form.useForm<Label>()
  const [query, setQuery] = useState('')
  const [change, setChange] = useState<Change>()
  const [busy, setBusy] = useState(false)
  const labels = node.labels || {}
  const entries = Object.keys(labels).sort().map(key => ({ key, value: labels[key] }))
  const matches = entries.filter(row => (row.key + '=' + row.value).toLowerCase().includes(query.trim().toLowerCase()))
  const removing = change?.action === 'remove'
  const verb = removing ? '删除' : '添加'

  async function validateKey(_: unknown, key: string) {
    if (!key) return
    const parts = key.split('/')
    if (parts.length > 2 || !labelPart.test(parts[parts.length - 1]) ||
      (parts.length === 2 && (parts[0].length > 253 || !parts[0].split('.').every(p => prefixPart.test(p))))) {
      throw Error('请输入合法标签键，例如 ops.example.com/pool')
    }
    if (Object.prototype.hasOwnProperty.call(labels, key)) throw Error('该键已存在，不能重复添加')
  }

  async function submit() {
    if (!change || busy) return
    setBusy(true)
    try {
      await k8sApi.changeNodeLabel(clusterId, node.name, { uid: node.uid, ...change })
      message.success('已' + verb + '标签 ' + change.key)
      if (!removing) { form.resetFields(); setQuery('') }
      await refresh()
    } catch (err) {
      if (err instanceof ApiError && [404, 409].includes(err.status)) await refresh()
    } finally {
      setBusy(false)
      setChange(undefined)
    }
  }

  return <Drawer open width={620} title="管理节点标签" onClose={close} closable={!busy} maskClosable={!busy} keyboard={!busy}>
    <div style={{ overflowWrap: 'anywhere', marginBottom: 16 }}>{cluster.name} / <strong>{node.name}</strong></div>
    <Form form={form} layout="vertical" initialValues={{ value: '' }} onFinish={data => setChange({ ...data, action: 'add' })}>
      <div style={{ display: 'flex', gap: 12, flexWrap: 'wrap', alignItems: 'flex-start' }}>
        <Form.Item style={{ flex: '2 1 190px' }} label="标签键" name="key" rules={[{ required: true, message: '请输入标签键' }, { validator: validateKey }]}>
          <Input placeholder="ops.example.com/pool" maxLength={317} />
        </Form.Item>
        <Form.Item style={{ flex: '1 1 125px' }} label="标签值" name="value" rules={[{ pattern: labelPart, message: '首尾需为字母或数字，中间可用 . _ -' }]}>
          <Input placeholder="可留空" maxLength={63} />
        </Form.Item>
        <Button type="primary" htmlType="submit" style={{ marginTop: 30 }} icon={<PlusOutlined />} disabled={busy}>添加标签</Button>
      </div>
    </Form>
    <Space style={{ marginBottom: 12, width: '100%', justifyContent: 'space-between' }} wrap>
      <strong>已有标签 · {entries.length}</strong>
      <Input prefix={<SearchOutlined />} placeholder="搜索键或值" allowClear value={query} onChange={e => setQuery(e.target.value)} />
    </Space>
    <Table<Label> size="small" pagination={false} tableLayout="fixed" rowKey="key" dataSource={matches}
      locale={{ emptyText: query ? '没有匹配的标签' : '暂无标签' }}
      columns={[
        { title: '键', dataIndex: 'key', render: s => <code style={{ overflowWrap: 'anywhere' }}>{s}</code> },
        { title: '值', dataIndex: 'value', width: '30%', render: s => s ? <code style={{ overflowWrap: 'anywhere' }}>{s}</code> : <Tag>空值</Tag> },
        { title: '操作', width: 64, render: (_, row) => <Button danger type="link" size="small" disabled={busy} onClick={() => setChange({ ...row, action: 'remove' })}>删除</Button> },
      ]} />
    {change && <Modal open title={verb + '节点标签？'} onCancel={() => setChange(undefined)} onOk={submit}
      okText={'确认' + verb} okButtonProps={{ danger: removing }} confirmLoading={busy} cancelButtonProps={{ disabled: busy }}
      closable={!busy} maskClosable={!busy} keyboard={!busy}>
      <p style={{ overflowWrap: 'anywhere' }}>{cluster.name} / {node.name}</p>
      <p><code style={{ overflowWrap: 'anywhere' }}>{change.key}={change.value}</code></p>
      <Alert showIcon type="warning" message="标签变化可能影响 Pod 调度和 DaemonSet 在该节点上的运行。" />
    </Modal>}
  </Drawer>
}
