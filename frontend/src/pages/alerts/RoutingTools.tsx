import { useRef, useState } from 'react'
import {
  Alert, Button, Drawer, Form, Input, Popconfirm, Radio, Space, Spin, Tag,
} from 'antd'
import { DownloadOutlined, MinusCircleOutlined, PlusOutlined, UploadOutlined } from '@ant-design/icons'
import { routingApi } from '../../api/alertRouting'
import type { RoutingConfig, RoutingPreview } from '../../api/alertRouting'
import { useRemote } from '../../hooks'
import { errorText, groupNames } from './routing'

const example = `route:
  receiver: 'silent'
  group_by: [alertname, cluster]
  group_wait: 30s
  group_interval: 5m
  repeat_interval: 4h
  routes:
    - receiver: oncall
      matchers:
        - severity="critical"
receivers:
  - name: 'silent'
  - name: oncall
    webhook_configs:
      - url: https://example.invalid/webhook
        send_resolved: true
`

function download(yaml: string) {
  const link = document.createElement('a')
  link.href = URL.createObjectURL(new Blob([yaml], { type: 'text/yaml;charset=utf-8' }))
  link.download = 'opshub-alertmanager.yml'
  link.click()
  window.setTimeout(() => URL.revokeObjectURL(link.href), 1000)
}

interface ToolProps {
  config: RoutingConfig
  onClose: () => void
}

export function RoutingYAML({ config, onClose, onApply }: ToolProps & { onApply: (value: RoutingConfig) => void }) {
  const file = useRef<HTMLInputElement>(null)
  const current = useRemote('routing-export', () => routingApi.export(config))
  const [draft, setDraft] = useState<string>()
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [parsed, setParsed] = useState<RoutingConfig>()
  const yaml = draft ?? current.data?.yaml ?? ''
  const update = (value: string) => { setDraft(value); setParsed(undefined); setError('') }
  const load = async (value: File) => {
    if (value.size > 256 * 1024) return setError('配置文件不能超过 256 KiB。')
    setBusy(true)
    try { update(await value.text()) } catch { setError('读取失败，请重新选择文件。') }
    finally { setBusy(false) }
  }
  const validate = async () => {
    setBusy(true)
    setError('')
    try { setParsed(await routingApi.parse(yaml)) } catch (err) { setError(errorText(err)) }
    finally { setBusy(false) }
  }
  return (
    <Drawer title="Alertmanager YAML" open onClose={onClose} width={760} maskClosable={false} rootClassName="ar-drawer"
      footer={<div className="ar-row ar-between">
        <span className="ar-sub">{parsed ? '校验通过 · ' + parsed.receivers.length + ' 个通知对象' : '应用到草稿后，仍需保存策略。'}</span>
        <Space>
          <Button onClick={onClose}>取消</Button>
          {parsed ? <Popconfirm title="用这份 YAML 替换全部路由与通知对象？" description="未保存的草稿将被覆盖。" okText="替换草稿"
            onConfirm={() => { onApply(parsed); onClose() }}>
            <Button type="primary">应用到草稿</Button>
          </Popconfirm> :
            <Button type="primary" loading={busy} disabled={!yaml.trim()} onClick={validate}>校验配置</Button>}
        </Space>
      </div>}>
      <Alert type="info" showIcon message="支持 route 与 receivers，可粘贴配置或选择文件（最大 256 KiB）。"
        description="Webhook 引用只对当前保存版本有效。版本更新或迁移时请改用实际地址。未保存的新地址会以明文导出。" />
      <div className="ar-row ar-tool-actions">
        <input type="file" ref={file} hidden accept=".yaml,.yml" onChange={e => {
          const selected = e.target.files?.[0]
          if (selected) void load(selected)
          e.target.value = ''
        }} />
        <Button icon={<UploadOutlined />} disabled={busy} onClick={() => file.current?.click()}>导入文件</Button>
        {/https?:\/\//i.test(yaml)
          ? <Popconfirm title="配置可能包含明文 Webhook 地址，请妥善保管。" okText="确认下载" onConfirm={() => download(yaml)}>
            <Button icon={<DownloadOutlined />} disabled={busy}>下载 YAML</Button>
          </Popconfirm>
          : <Button icon={<DownloadOutlined />} disabled={busy || !yaml.trim()} onClick={() => download(yaml)}>下载 YAML</Button>}
        <Popconfirm title="将编辑区替换为示例？" onConfirm={() => update(example)}>
          <Button type="link" disabled={busy}>载入示例</Button>
        </Popconfirm>
        <Button type="link" disabled={busy || !current.data} onClick={() => update(current.data?.yaml || '')}>还原草稿</Button>
      </div>
      {current.error && !draft && <Alert type="warning" showIcon message="无法生成当前 YAML，可导入其他文件" description={current.error} />}
      <Spin spinning={current.loading && draft === undefined}>
        <Input.TextArea aria-label="发送策略 YAML" className="yaml-editor ar-code" value={yaml} disabled={busy}
          onChange={e => update(e.target.value)} spellCheck={false} wrap="off" />
      </Spin>
      {error && <Alert type="error" showIcon message={error} />}
    </Drawer>
  )
}

interface Simulation {
  status: 'firing' | 'resolved'
  pairs: { key: string; value?: string }[]
}

export function RoutingPreviewDrawer({ config, onClose }: ToolProps) {
  const [result, setResult] = useState<RoutingPreview>()
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const simulate = async ({ pairs, status }: Simulation) => {
    const labels = Object.fromEntries(pairs.map(({ key, value }) => [key.trim(), value || '']))
    if (Object.keys(labels).length !== pairs.length) return setError('请删除重复标签名。')
    if (Object.hasOwnProperty.call(labels, 'status')) return setError('请通过上方状态选项设置 status。')
    setError('')
    setBusy(true)
    setResult(undefined)
    try { setResult(await routingApi.preview(config, labels, status)) }
    catch (err) { setError(errorText(err)) }
    finally { setBusy(false) }
  }
  return (
    <Drawer title="模拟发送" open onClose={onClose} width={590} rootClassName="ar-drawer">
      <Alert type="info" showIcon message="按当前草稿匹配标签，仅预览接收人和时间策略，不会发送消息。" />
      <Form name="routing_preview" className="ar-form" layout="vertical" disabled={busy}
        initialValues={{ status: 'firing', pairs: [
          { key: 'alertname', value: 'InstanceDown' }, { key: 'severity', value: 'critical' }, { key: 'source', value: 'prometheus' },
        ] }}
        onValuesChange={() => { setResult(undefined); setError('') }} onFinish={simulate}>
        <Form.Item name="status" label="告警状态">
          <Radio.Group>
            <Radio.Button value="firing">触发中</Radio.Button>
            <Radio.Button value="resolved">已恢复</Radio.Button>
          </Radio.Group>
        </Form.Item>
        <Form.List name="pairs">
          {(fields, { add, remove }) => (
            <>
              {fields.map(({ name, key }) => (
                <div key={key} className="ar-label">
                  <Form.Item name={[name, 'key']} rules={[{ required: true, whitespace: true, message: '请填写标签名' }]}>
                    <Input aria-label="模拟标签名" placeholder="标签名" />
                  </Form.Item>
                  <span>=</span>
                  <Form.Item name={[name, 'value']}>
                    <Input aria-label="模拟标签值" placeholder="标签值" />
                  </Form.Item>
                  <Button type="text" danger aria-label="移除模拟标签" icon={<MinusCircleOutlined />} onClick={() => remove(name)} />
                </div>
              ))}
              <div className="ar-row ar-between">
                <Button icon={<PlusOutlined />} onClick={() => add({})}>添加标签</Button>
                <Button type="primary" htmlType="submit" loading={busy}>预览结果</Button>
              </div>
            </>
          )}
        </Form.List>
      </Form>
      {error && <Alert type="error" showIcon message={error} />}
      {result && (
        <div className="ar-preview" aria-live="polite">
          <h4>预计通知 {result.recipients?.length || 0} 人</h4>
          <div className="ar-row">
            {result.recipients?.length ? result.recipients.map(name => <Tag color="blue" key={name}>{name}</Tag>)
              : <span className="ar-sub">没有收件人，请核对静默对象和恢复通知开关。</span>}
          </div>
          {result.matches?.map((match, index) => (
            <div key={index} className="ar-match">
              <strong>{match.receiver}</strong> → {match.recipients?.join('、') || '不发送'}
              <p className="ar-sub">分组 · {groupNames(match.groupBy)}</p>
              <div className="ar-sub">首次等待 {match.groupWait}　变更间隔 {match.groupInterval}　重复间隔 {match.repeatInterval}</div>
            </div>
          ))}
        </div>
      )}
    </Drawer>
  )
}
