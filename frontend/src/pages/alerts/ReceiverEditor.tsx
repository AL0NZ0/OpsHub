import { useState } from 'react'
import { Alert, Button, Form, Input, Modal, Segmented, Select, Switch } from 'antd'
import { MinusCircleOutlined, PlusOutlined } from '@ant-design/icons'
import type { Receiver, RoutingSnapshot } from '../../api/alertRouting'
import { receiverKind } from './routing'

export type ReceiverEdit = { existing?: Receiver; kind: ReturnType<typeof receiverKind> }

export default function ReceiverEditor({ edit, users, receivers, onApply, onClose }: ReceiverEditProps) {
  const [form] = Form.useForm<Receiver>()
  const [kind, setKind] = useState(edit.kind)
  const [error, setError] = useState('')
  const existing = edit.existing
  const personal = receivers.filter(r => r.name !== existing?.name && receiverKind(r) === '个人')
  const inGroup = !!existing && receivers.some(r => r.members?.includes(existing.name))
  const webhooks = Form.useWatch('webhook_configs', form)
  const account = Form.useWatch('user_id', form)
  const apply = (values: Receiver) => {
    const next: Receiver = { name: values.name.trim() }
    if (kind === '通知组') next.members = values.members
    if (kind === '个人') {
      if (!values.user_id && !values.webhook_configs?.length) {
        setError('请绑定平台账号或添加 Webhook。')
        return
      }
      if (values.user_id) {
        if (!users.some(user => user.id === values.user_id)) {
          setError('绑定的账号已不可用，请重新选择。')
          return
        }
        next.user_id = values.user_id
        next.send_resolved = values.send_resolved !== false
      }
      next.webhook_configs = values.webhook_configs?.map(hook => ({ ...hook, url: hook.url.trim() }))
    }
    onApply(next)
  }

  return (
    <Modal open title={existing ? '编辑通知对象' : '新增通知对象'} onCancel={onClose} width={600}
      okText="应用到草稿" onOk={() => form.submit()} maskClosable={false}>
      <Form name="routing_receiver" layout="vertical" form={form} className="ar-form" onFinish={apply}
        initialValues={{ send_resolved: true, ...existing, webhook_configs: existing?.webhook_configs?.map(hook => ({
          send_resolved: true, ...hook,
        })) }} onValuesChange={() => setError('')}>
        <Form.Item label="类型" extra={inGroup ? '该对象属于通知组。移出所有组后才可更换类型。' : undefined}>
          <Segmented value={kind} options={['个人', '通知组', '静默']} disabled={inGroup}
            onChange={value => { setKind(value as typeof kind); setError('') }} />
        </Form.Item>
        <Form.Item name="name" label="名称" rules={[
          { required: true, whitespace: true, message: '请输入名称' },
          { validator: (_, value: string) => receivers.some(r => r.name !== existing?.name && r.name === value?.trim())
            ? Promise.reject(new Error('该名称已存在')) : Promise.resolve() },
        ]}>
          <Input placeholder={kind === '通知组' ? '例如 生产值班组' : kind === '个人' ? '例如 王明' : '例如 仅记录'} />
        </Form.Item>
        {kind === '通知组' && (
          <Form.Item name="members" label="组成员" rules={[{ required: true, type: 'array', min: 1, message: '请至少选择一位成员' }]}
            extra={personal.length ? '匹配时通知全部成员。个人与组可在同一策略中使用。' : '请先在通知对象中添加个人。'}>
            <Select mode="multiple" placeholder="按名称搜索成员" options={personal.map(r => ({ value: r.name }))} />
          </Form.Item>
        )}
        {kind === '静默' && <Alert showIcon type="warning" message="仅记录告警，命中此通知对象时不发送消息。" />}
        {kind === '个人' && (
          <>
            <div className="ar-pair">
              <Form.Item name="user_id" label="平台账号" extra="站内通知发送到该账号，可同时配置 Webhook。">
                <Select placeholder="选择账号" allowClear showSearch optionFilterProp="label"
                  options={users.map(u => ({ label: u.username, value: u.id }))} />
              </Form.Item>
              <Form.Item name="send_resolved" label="恢复时通知" valuePropName="checked">
                <Switch disabled={!account} />
              </Form.Item>
            </div>
            <Form.List name="webhook_configs">
              {(fields, { add, remove }) => (
                <>
                  {fields.map((field, index) => {
                    const saved = webhooks?.[index]?.url?.startsWith('secret://')
                    return (
                      <div key={field.key} className="ar-pair">
                        <div>
                          <Form.Item name={[field.name, 'url']} label={'Webhook ' + (index + 1)} hidden={saved}
                            rules={[{ required: true, whitespace: true, message: '请填写 Webhook 地址' },
                              { pattern: /^(?:https?:\/\/|secret:\/\/)\S+$/, message: '请输入 HTTP 或 HTTPS 地址' }]}>
                            <Input.Password placeholder="https://example.com/webhook" autoComplete="new-password" />
                          </Form.Item>
                          {saved && <Form.Item label={'Webhook ' + (index + 1)}>
                            <span className="ar-sub">地址已加密保存</span>
                            <Button size="small" type="link" onClick={() => form.setFieldValue(['webhook_configs', index, 'url'], '')}>更换地址</Button>
                          </Form.Item>}
                        </div>
                        <div className="ar-hook">
                          <Form.Item label="恢复时通知" name={[field.name, 'send_resolved']} valuePropName="checked">
                            <Switch />
                          </Form.Item>
                          <Button type="text" danger aria-label="移除 Webhook" icon={<MinusCircleOutlined />} onClick={() => remove(field.name)} />
                        </div>
                      </div>
                    )
                  })}
                  <Button block type="dashed" disabled={fields.length >= 8} icon={<PlusOutlined />} onClick={() => add({ url: '', send_resolved: true })}>
                    添加 Webhook
                  </Button>
                </>
              )}
            </Form.List>
          </>
        )}
        <div className="ar-sub ar-hint">
          关闭策略后恢复直发。移除成员或渠道会取消对应的待发消息，已发出的消息无法撤回。
        </div>
        {error && <Alert type="error" showIcon message={error} />}
      </Form>
    </Modal>
  )
}

interface ReceiverEditProps {
  edit: ReceiverEdit
  users: RoutingSnapshot['users']
  receivers: Receiver[]
  onApply: (next: Receiver) => void
  onClose: () => void
}
