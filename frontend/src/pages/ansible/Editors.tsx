import { useRef, useState } from 'react'
import { Alert, AutoComplete, Button, Form, Input, InputNumber, Modal, Radio, Select, Switch, message } from 'antd'
import { CheckCircleOutlined, DownloadOutlined, DownOutlined, UploadOutlined } from '@ant-design/icons'
import { automation, type Credential, type Host, type Playbook } from '../../api/ansible'
import { downloadHosts, importLimitKB, importLimitRows, parseHosts } from './hostCsv'
import JumpPicker from './JumpPicker'

interface Props {
  done: () => void
  close: () => void
}
const required = [{ required: true, message: '请填写此项' }]

function ReadFile({ label, accept, max, update }: {label: string; accept?: string; max: number; update: (s: string, name: string) => void}) {
  const input = useRef<HTMLInputElement>(null)
  return <>
    <input style={{ display: 'none' }} type="file" accept={accept} ref={input} onChange={async e => {
      const file = e.target.files?.[0]
      e.target.value = ''
      if (!file) return
      if (file.size > max * 1024) return void message.warning('文件不能超过 ' + max + ' KB')
      try { update(await file.text(), file.name) } catch { message.error('读取文件失败') }
    }} />
    <Button size="small" icon={<UploadOutlined />} onClick={() => input.current?.click()}>{label}</Button>
  </>
}

function useSave(done: () => void) {
  const [busy, setBusy] = useState(false)
  return { busy, save: async (fn: () => Promise<unknown>) => {
    setBusy(true)
    try {
      await fn()
      message.success('已保存')
      done()
    } catch { /* req 提示错误 */ } finally { setBusy(false) }
  } }
}

export function CredentialEditor({ value, done, close }: Props & {value?: Credential}) {
  const [form] = Form.useForm()
  const kind = Form.useWatch('kind', form) || value?.kind || 'key'
  const { busy, save } = useSave(done)
  const key = kind === 'key'
  return <Modal width={570} open title={value ? '编辑凭据' : '导入凭据'} onCancel={close} onOk={form.submit} okText="保存凭据" confirmLoading={busy}>
    <Form form={form} layout="vertical" className="auto-form" initialValues={value || { kind: 'key' }} autoComplete="off"
      onFinish={fields => save(() => automation.credentials.save({ ...value, ...fields }))}>
      <Alert type="info" showIcon message="登录用户在主机上设置。同一份凭据可用于不同主机，保存后无法查看原文。" />
      <Form.Item label="凭据名称" name="name" rules={required}><Input maxLength={80} placeholder="例如 华东运维账号" /></Form.Item>
      <Form.Item name="kind" label="认证方式">
        <Radio.Group disabled={!!value} onChange={() => form.setFieldsValue({ secret: '', passphrase: '' })}
          options={[{ label: 'SSH 私钥', value: 'key' }, { label: '登录密码', value: 'password' }]} />
      </Form.Item>
      {key && <ReadFile max={64} label="从本机选择私钥" update={s => form.setFieldValue('secret', s)} />}
      <Form.Item name="secret" label={(key ? '私钥内容' : 'SSH 密码') + (value ? '（留空保留原凭据）' : '')} rules={value ? [] : required}>
        {key ? <Input.TextArea rows={6} className="mono" spellCheck={false} placeholder="粘贴完整 OpenSSH 或 PEM 格式私钥" />
          : <Input.Password autoComplete="new-password" placeholder="请输入 SSH 登录密码" />}
      </Form.Item>
      {key && <Form.Item label="私钥口令" name="passphrase" preserve={false}>
        <Input.Password autoComplete="new-password" placeholder="仅导入受口令保护的私钥时填写" />
      </Form.Item>}
    </Form>
  </Modal>
}

interface GroupProps {
  groups: string[]
  defaultGroup: string
  /** 主机清单与凭据库，供跳板机选择使用 */
  hosts?: Host[]
  credentials?: Credential[]
}

function groupPicker(groups: string[]) {
  const existing = new Set([...groups, 'default'])
  const options = [...existing].map(value => ({ value }))
  return {
    options,
    allowClear: true,
    suffixIcon: <DownOutlined style={{ pointerEvents: 'none' }} />,
    getPopupContainer: (trigger: HTMLElement) => trigger.parentElement || document.body,
    placeholder: '选择已有分组或输入新组名',
    filterOption: (input: string, option?: { value: string }) =>
      existing.has(input) || !!option?.value.toLowerCase().includes(input.trim().toLowerCase()),
  }
}

export function HostEditor({ value, groups, defaultGroup, hosts = [], credentials = [], done, close }: Props & GroupProps & {value?: Host}) {
  const [form] = Form.useForm()
  const { busy, save } = useSave(done)
  return <Modal open title={value ? '编辑主机' : '添加主机'} onCancel={close} onOk={form.submit} okText="保存主机" confirmLoading={busy}>
    <Form form={form} className="auto-form" layout="vertical" initialValues={value || { port: 22, enabled: true, group: defaultGroup }}
      onFinish={fields => save(() => automation.hosts.save({ ...value, ...fields, previousHostKey: value?.hostKey }))}>
      <Form.Item name="name" label="主机别名" rules={required} extra="作为 inventory_hostname 使用，建议使用英文和数字。">
        <Input placeholder="web-01" maxLength={63} />
      </Form.Item>
      <div className="auto-fields" style={{ gridTemplateColumns: '1fr 104px' }}>
        <Form.Item name="address" label="IP 或域名" rules={required}><Input placeholder="web-01.example.com" /></Form.Item>
        <Form.Item name="port" label="SSH 端口" rules={required}><InputNumber min={1} max={65535} precision={0} /></Form.Item>
      </div>
      <Form.Item label="SSH 登录用户" name="username" rules={required} extra="SSH、SFTP 与 Ansible 默认使用此用户，连接时另选凭据。"><Input placeholder="例如 kylin" maxLength={63} /></Form.Item>
      <Form.Item label="主机分组" name="group" rules={required} extra="点击选择已有分组，也可以输入新组名。组名用字母、数字、下划线，不能以数字开头。">
        <AutoComplete {...groupPicker(groups)} />
      </Form.Item>
      <Form.Item name="hostKey" label="SSH 主机公钥（选填）" extra="留空即可。首次 SSH 或文件连接会优先核对 known_hosts，未知主机自动记住公钥。重要机器建议预填已核实的公钥。">
        <Input.TextArea rows={2} className="mono" maxLength={8192} placeholder="ssh-ed25519 AAAA…" spellCheck={false} />
      </Form.Item>
      <JumpPicker hosts={hosts} credentials={credentials} selfId={value?.id} />
      <Form.Item name="enabled" label="允许作为执行目标" valuePropName="checked"><Switch /></Form.Item>
    </Form>
  </Modal>
}

const templates = [
  { label: '清单预览', value: `---
- name: 预览本次选中的主机
  hosts: all
  gather_facts: false
  tasks:
    - name: 显示主机和分组（仅控制端执行）
      ansible.builtin.debug:
        msg: "{{ inventory_hostname }} · {{ group_names | join(', ') }}"
` },
  { label: '连接检查', value: `---
- name: 检查 SSH 与 Python 环境
  hosts: all
  gather_facts: false
  tasks:
    - name: 验证受管主机响应
      ansible.builtin.ping:
` },
  { label: '系统信息', value: `---
- name: 采集系统基本信息
  hosts: all
  gather_facts: true
  tasks:
    - name: 输出操作系统与内存
      ansible.builtin.debug:
        msg: "{{ ansible_facts['distribution'] }} {{ ansible_facts['distribution_version'] }} · {{ ansible_facts['memtotal_mb'] }} MB"
` },
  { label: '目录管理', value: `---
- name: 确保用户目录存在
  hosts: all
  gather_facts: true
  tasks:
    - name: 创建应用工作目录
      ansible.builtin.file:
        path: "{{ ansible_facts['env']['HOME'] }}/opshub-work"
        state: directory
        mode: "0750"
      tags: [directory]
` },
]

export function PlaybookEditor({ value, done, close }: Props & {value?: Playbook}) {
  const [form] = Form.useForm()
  const { busy, save } = useSave(done)
  const [checking, setChecking] = useState(false)
  const [verified, setVerified] = useState<string>()
  const content: string = Form.useWatch('content', form) || ''
  function replace(s: string, name?: string) {
    const write = () => {
      form.setFieldValue('content', s)
      if (name && !form.getFieldValue('name')) form.setFieldValue('name', name.replace(/\.ya?ml$/i, ''))
    }
    if (content && content !== templates[0].value) Modal.confirm({ title: '替换当前编辑器内容？', onOk: write })
    else write()
  }
  async function syntax() {
    setChecking(true)
    try {
      await automation.syntax(content)
      setVerified(content)
      message.success('Ansible 语法校验通过')
    } catch { /* req 已提示 */ } finally { setChecking(false) }
  }
  return <Modal open title={value ? '编辑剧本 · v' + value.version : '新建剧本'} width={870} style={{ top: 22 }} okText="保存剧本"
    onCancel={close} onOk={form.submit} confirmLoading={busy} maskClosable={false}>
    <Form className="auto-form" form={form} initialValues={value || { content: templates[0].value }} layout="vertical"
      onFinish={fields => save(() => automation.playbooks.save({ ...value, ...fields }))}>
      <div className="auto-fields">
        <Form.Item label="剧本名称" name="name" rules={required}><Input maxLength={80} placeholder="例如 Linux 系统巡检" /></Form.Item>
        <Form.Item label="用途说明" name="description"><Input maxLength={500} placeholder="适用场景、参数或注意事项" /></Form.Item>
      </div>
      <div className="toolbar auto-code-tools">
        <Select size="small" placeholder="插入模板" value={null} style={{ width: 130 }}
          options={templates.map((t, i) => ({ value: i, label: t.label }))} onChange={(i: number) => replace(templates[i].value)} />
        <ReadFile label="导入 YAML" accept=".yaml,.yml" max={256} update={replace} />
        <Button size="small" onClick={syntax} loading={checking} disabled={!content}
          icon={content && content === verified ? <CheckCircleOutlined style={{ color: '#059669' }} /> : undefined}>语法校验</Button>
        <span className="updated">{content.split('\n').length} 行</span>
      </div>
      <Form.Item name="content" rules={required} extra="hosts: all 仅指本次选择的主机。仅导入可信剧本，不要在 YAML 内填写密码或私钥。">
        <Input.TextArea className="yaml-editor" aria-label="剧本 YAML" spellCheck={false} style={{ height: '47vh', padding: 14 }} />
      </Form.Item>
    </Form>
  </Modal>
}

export function HostImport({ done, close, groups, defaultGroup }: Props & GroupProps) {
  const [text, setText] = useState('')
  const [login, setLogin] = useState('')
  const [group, setGroup] = useState(defaultGroup)
  const { busy, save } = useSave(done)
  const { hosts, error } = parseHosts(text, login, group)
  const disabled = hosts.filter(h => !h.enabled).length
  return <Modal open title="批量导入主机" width={700} onCancel={close} maskClosable={false}
    onOk={() => save(() => automation.importHosts(hosts))} okButtonProps={{ disabled: !hosts.length }}
    okText={'导入 ' + hosts.length + ' 台'} confirmLoading={busy}>
    <p>每行依次填写别名、地址、端口、分组、登录用户、启用状态和主机公钥。可保留模板表头，也可直接粘贴表格内容。</p>
    <div className="auto-fields">
      <label>默认分组
        <AutoComplete {...groupPicker(groups)} value={group} onChange={v => setGroup(v || '')} style={{ width: '100%', marginTop: 4 }} />
      </label>
      <label>默认 SSH 登录用户
        <Input style={{ marginTop: 4 }} value={login} onChange={e => setLogin(e.target.value)} maxLength={63} placeholder="未填第 5 列时使用" />
      </label>
    </div>
    <div className="toolbar" style={{ marginTop: 14 }}>
      <ReadFile label="选择 CSV 或文本文件" max={importLimitKB} accept=".csv,.txt,.tsv" update={setText} />
      <Button size="small" icon={<DownloadOutlined />} onClick={() => downloadHosts()}>下载模板</Button>
      <span className="updated">每批最多 {importLimitRows} 台 · 12 MiB · UTF-8</span>
    </div>
    <Input.TextArea className="mono" aria-label="主机清单内容" style={{ marginBlock: 12 }} rows={8} spellCheck={false}
      placeholder={'web-01,192.0.2.10,22,web,kylin\nweb-02,192.0.2.11,22,web,deploy,false'} value={text} onChange={e => setText(e.target.value)} />
    {error ? <Alert showIcon type="error" message={error} /> : <Alert showIcon type="info"
      message={hosts.length ? '将新增 ' + hosts.length + ' 台主机，启用 ' + (hosts.length - disabled) + ' 台，停用 ' + disabled + ' 台' : '端口默认 22，启用状态默认 true，主机公钥可留空。'}
      description="分组和登录用户留空时使用上方默认值。任何记录出错或重复，整批都不会写入。" />}
  </Modal>
}
