import { Alert, Button, Drawer, Form, Input, Select, Space, Switch } from 'antd'
import { MinusCircleOutlined, PlusOutlined } from '@ant-design/icons'
import type { AlertRoute, Receiver } from '../../api/alertRouting'
import { firstRoute, groupNames, receiverKind } from './routing'

export interface RouteEdit {
  current?: AlertRoute
  parent?: typeof firstRoute
  apply: (route: AlertRoute) => void
}

interface Matcher {
  label: string
  operator: string
  value?: string
  raw?: string
}

const operators = ['=', '!=', '=~', '!~'].map(value => ({ value }))
const labelPattern = /^[a-zA-Z_][a-zA-Z_0-9.:-]*$/
const labelNames = ['alertname', 'severity', 'source', 'status', 'cluster', 'namespace', 'job', 'instance', 'team', 'service']
const durations = [
  ['group_wait', '首次等待'], ['group_interval', '变更间隔'], ['repeat_interval', '重复间隔'],
] as const

// 兼容服务端接受的其他转义、组合表达式，未识别时保留原串供直接编辑。
function unpack(raw: string) {
  const parts = raw.match(/^\s*("[a-zA-Z_][\w.:-]*"|[a-zA-Z_][\w.:-]*)\s*(=~|!~|!=|=)\s*("(?:[^"\\]|\\.)*"|[^\s,"{}\\]*)\s*$/)
  if (parts) {
    try {
      const [, label, operator, value] = parts
      return { label: label.replace(/"/g, ''), operator, value: value.startsWith('"') ? JSON.parse(value) : value }
    } catch { /* 保留原串 */ }
  }
  return { raw }
}

function pack(item: Matcher) {
  return item.raw !== undefined ? item.raw : item.label + item.operator + JSON.stringify(item.value ?? '')
}

interface RouteFields extends Omit<AlertRoute, 'matchers'> {
  matchers?: Matcher[]
  grouping: 'inherit' | 'custom' | 'all' | 'one'
}

function initialGrouping(fields: string[] | undefined) {
  if (!fields) return 'inherit'
  return !fields.length ? 'one' : fields[0] === '...' ? 'all' : 'custom'
}

export default function RouteEditor({ edit, receivers, onClose }: {
  edit: RouteEdit; receivers: Receiver[]; onClose: () => void
}) {
  const [form] = Form.useForm<RouteFields>()
  const mode = Form.useWatch('grouping', form)
  const { parent, current = {} } = edit
  const inherited = parent || firstRoute
  const grouping = initialGrouping(current.group_by)
  const submit = (values: RouteFields) => {
    const route: AlertRoute = {
      receiver: values.receiver,
      routes: current.routes,
      group_by: values.grouping === 'one' ? [] : values.grouping === 'all' ? ['...']
        : values.grouping === 'custom' ? values.group_by : undefined,
    }
    durations.forEach(([key]) => { route[key] = values[key]?.trim() || undefined })
    if (parent) {
      route.matchers = values.matchers?.map(pack)
      route.continue = values.continue
    }
    edit.apply(route)
    onClose()
  }
  return (
    <Drawer open width={600} title={!parent ? '编辑默认路由' : edit.current ? '编辑子路由' : '新增子路由'}
      onClose={onClose} maskClosable={false} rootClassName="ar-drawer"
      extra={<Space><Button onClick={onClose}>取消</Button><Button type="primary" onClick={() => form.submit()}>应用到草稿</Button></Space>}>
      <Form name="routing_route" form={form} layout="vertical" onFinish={submit} className="ar-form" scrollToFirstError
        initialValues={{ ...current, grouping, group_by: grouping === 'custom' ? current.group_by : [],
          receiver: current.receiver || undefined, matchers: current.matchers?.map(unpack) }}>
        {parent && (
          <>
            <Form.Item label="匹配条件" extra="同时满足所有条件才命中。空条件匹配全部，正则按完整标签值匹配。">
              <Form.List name="matchers">
                {(fields, { add, remove }) => (
                  <>
                    {fields.map(({ name, key }) => (
                      <div className="ar-matcher" key={key}>
                        {form.getFieldValue(['matchers', name, 'raw']) !== undefined ?
                          <Form.Item style={{ gridColumn: 'span 3' }} name={[name, 'raw']} rules={[{ required: true, message: '请填写匹配条件' }]}>
                            <Input aria-label="原始匹配器" className="mono" />
                          </Form.Item> :
                          <>
                            <Form.Item name={[name, 'label']} rules={[
                              { required: true, message: '请填写标签名' },
                              { pattern: labelPattern, message: '标签名格式有误' },
                            ]}>
                              <Input aria-label="匹配标签" placeholder="severity" list="ar-labels" autoComplete="off" />
                            </Form.Item>
                            <Form.Item name={[name, 'operator']}>
                              <Select aria-label="比较方式" options={operators} />
                            </Form.Item>
                            <Form.Item name={[name, 'value']}>
                              <Input aria-label="匹配值" placeholder="critical" spellCheck={false} />
                            </Form.Item>
                          </>}
                        <Button aria-label="移除条件" type="text" danger icon={<MinusCircleOutlined />} onClick={() => remove(name)} />
                      </div>
                    ))}
                    <datalist id="ar-labels">{labelNames.map(name => <option key={name} value={name} />)}</datalist>
                    <Button icon={<PlusOutlined />} type="dashed" block disabled={fields.length >= 32} onClick={() => add({ operator: '=' })}>添加条件</Button>
                  </>
                )}
              </Form.List>
            </Form.Item>
            <Form.Item label="继续匹配后续同级路由" name="continue" valuePropName="checked">
              <Switch />
            </Form.Item>
          </>
        )}
        <Form.Item name="receiver" label="通知对象" rules={[{ required: !parent, message: '请选择默认通知对象' }]}
          extra="子路由都未命中时，使用此处的通知对象。">
          <Select allowClear={!!parent} showSearch optionFilterProp="label"
            placeholder={'继承上级 · ' + inherited.receiver}
            options={receivers.map(r => ({ value: r.name, label: r.name + ' · ' + receiverKind(r) }))} />
        </Form.Item>
        <Form.Item name="grouping" label="合并方式">
          <Select options={[
            { value: 'inherit', label: (parent ? '继承上级 · ' : '默认 · ') + groupNames(inherited.group_by) },
            { value: 'custom', label: '按指定标签分组' },
            { value: 'all', label: '按全部标签分组（...）' },
            { value: 'one', label: '合并为一组（[]）' },
          ]} />
        </Form.Item>
        {mode === 'custom' && <Form.Item name="group_by" label="分组标签" rules={[
          { required: true, type: 'array', min: 1, message: '请添加分组标签' },
          { validator: (_, fields?: string[]) => fields?.some(f => !f.trim() || f === '...') ?
            Promise.reject(new Error('标签名不能为空，使用 ... 请选择按全部标签分组')) : Promise.resolve() },
        ]}>
          <Select mode="tags" options={labelNames.map(value => ({ value }))} tokenSeparators={[',', ' ']} placeholder="选择或输入标签名" />
        </Form.Item>}
        <div className="ar-durations">
          {durations.map(([name, label]) => (
            <Form.Item key={name} name={name} label={label} rules={[{
              pattern: /^(?:0|(?:\d+(?:ms|[ywdhms]))+)$/, message: '请输入时长，如 5m',
            }, {
              validator: (_, value: string) => name !== 'group_wait' && value && !/[1-9]/.test(value) ?
                Promise.reject(new Error('至少 1s')) : Promise.resolve(),
            }]}>
              <Input placeholder={inherited[name]} spellCheck={false} />
            </Form.Item>
          ))}
        </div>
        <Alert type="info" showIcon message={'时间留空使用' + (parent ? '上级值' : '默认值') + '，可填 30s、5m 或 4h。只有首次等待可设为 0s。'} />
      </Form>
    </Drawer>
  )
}
