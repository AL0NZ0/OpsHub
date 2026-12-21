import { useRef, useState } from 'react'
import { Link } from 'react-router-dom'
import { Alert, Button, Checkbox, Collapse, Form, Input, InputNumber, Modal, Radio, Select, Spin, Steps, Table, Tag, Tooltip, message } from 'antd'
import { automation, type Host, type Catalog, type Options, type Runtime, type Spec } from '../../api/ansible'
import { ApiError } from '../../api/client'

export interface Preset extends Partial<Options> {
  hosts?: string[]
  playbook?: string
  credential?: string
  replay?: boolean
}

interface Props {
  preset: Preset
  catalog?: Catalog
  runtime?: Runtime
  close: () => void
  submitted: (job: number) => void
}

const required = [{ required: true, message: '请先选择' }]
const pick = { showSearch: true, optionFilterProp: 'label' }

/**
 * 跳板标记：执行页不提供跳板选项（走不走跳板是主机的属性，在主机清单里配一次即可），
 * 但必须显示出来，否则用户看不出这台机器到底是直连还是经跳板。
 */
function JumpTag({ host, hosts }: { host: Host; hosts: Host[] }) {
  if (!host.jumpHostId) return <span className="updated">直连</span>
  const via = hosts.find(h => h.id === host.jumpHostId)?.name || '跳板机'
  // 跳板机名可能很长，窄列里允许换行而不是裁掉——名字被截断比多占一行更难读。
  return <Tooltip title={`平台 → ${via} → ${host.name}`}>
    <Tag color="geekblue" style={{ marginInlineEnd: 0, whiteSpace: 'normal', lineHeight: 1.4 }}>经 {via}</Tag>
  </Tooltip>
}

function parseVariables(input: string): Record<string, unknown> {
  let raw = input.trim().replace(/^-e\s+/, '')
  if (/^(["'])[\s\S]*\1$/.test(raw)) raw = raw.slice(1, -1).trim()
  if (raw.startsWith('{')) return JSON.parse(raw)
  const vars: Record<string, unknown> = Object.create(null)
  for (const token of raw.split(/\s+/)) {
    const match = /^([A-Za-z_]\w*)=([^\s"']+)$/.exec(token)
    if (!match || match[1] in vars) throw Error()
    const [, key, value] = match
    vars[key] = key === 'ansible_become' && /^(true|false)$/.test(value) ? value === 'true' : value
  }
  return vars
}

function HostPicker({ targets, all, value = [], onChange }: { targets: Host[]; all: Host[]; value?: string[]; onChange?: (ids: string[]) => void }) {
  const [search, setSearch] = useState('')
  const [onlySelected, setOnlySelected] = useState(false)
  const selected = new Set(value)
  const query = search.trim().toLowerCase()
  const rows = targets.filter(h => (!onlySelected || selected.has(h.id)) && [h.name, h.address, h.group, h.username].join(' ').toLowerCase().includes(query))
  const hidden = selected.size - rows.filter(h => selected.has(h.id)).length
  return <>
    <div className="toolbar" style={{ marginBottom: 10 }}>
      <Input.Search style={{ flex: 1, minWidth: 190 }} allowClear placeholder="搜索别名、地址、分组或登录用户，可跨组勾选" value={search} onChange={e => setSearch(e.target.value)} />
      <Checkbox checked={onlySelected} onChange={e => { setOnlySelected(e.target.checked); setSearch('') }}>只看已选</Checkbox>
    </div>
    {hidden > 0 && <Alert type="warning" showIcon message={`还有 ${hidden} 台已选主机未显示，仍在执行范围内`} action={<Button size="small" onClick={() => setSearch('')}>清除搜索</Button>} />}
    <Table<Host> size="small" rowKey="id" pagination={false} scroll={{ y: 168, x: 490 }} dataSource={rows}
      rowSelection={{ preserveSelectedRowKeys: true, selectedRowKeys: value, onChange: keys => onChange?.(keys.map(String)) }}
      columns={[{ title: '主机', dataIndex: 'name' }, { title: '地址', dataIndex: 'address' },
        { title: '登录用户', dataIndex: 'username', render: s => s || '待设置' },
        { title: '连接', width: 130, render: (_, h) => <JumpTag host={h} hosts={all} /> },
        { title: '分组', dataIndex: 'group' }]} />
  </>
}

export default function Run({ preset, catalog, runtime, close, submitted }: Props) {
  const [form] = Form.useForm()
  const [review, setReview] = useState<Spec>()
  const [busy, setBusy] = useState(false)
  const submitting = useRef(false)
  const [confirmed, setConfirmed] = useState(false)
  const [uncertain, setUncertain] = useState(false)
  const selected: string[] = Form.useWatch('hosts', form) || []
  const checking = Form.useWatch('check', form)
  const targets = catalog?.hosts.filter(h => h.enabled) || []
  const groups = [...new Set(targets.map(h => h.group))]
  const missing = catalog && (!targets.length || !catalog.playbooks.length || !catalog.credentials.length)
  const initial = {
    check: preset.check ?? true, timeout: preset.timeout ?? 600, forks: preset.forks ?? 5,
    tags: preset.tags || '', variables: preset.vars ? JSON.stringify(preset.vars, null, 2) : '',
    hosts: targets.filter(h => preset.hosts?.includes(h.id)).map(h => h.id),
    playbook: catalog?.playbooks.find(p => p.id === preset.playbook)?.id,
    credential: catalog?.credentials.find(c => c.id === preset.credential)?.id,
  }
  function confirm() {
    const v = form.getFieldsValue(true)
    const playbook = catalog?.playbooks.find(p => p.id === v.playbook)
    const credential = catalog?.credentials.find(c => c.id === v.credential)
    const hosts = targets.filter(h => v.hosts.includes(h.id))
    if (!playbook || !credential || !hosts.length || hosts.length !== v.hosts.length) return void message.error('请重新选择剧本、主机和凭据')
    if (hosts.length > 200) return void message.error('单批次最多 200 台主机')
    let vars
    if (v.variables?.trim()) {
      try {
        vars = parseVariables(v.variables)
      } catch { return void message.error('请填写 key=value，含空格的值请用 JSON 对象') }
    }
    if (!vars?.ansible_user && hosts.some(h => !h.username)) return void message.error('请先设置主机登录用户或提供 ansible_user')
    setConfirmed(false)
    setReview({ playbook, credential, hosts, count: hosts.length, tags: v.tags.trim(), forks: v.forks, timeout: v.timeout, check: v.check, vars })
  }
  async function submit() {
    if (!review || submitting.current || uncertain || (!review.check && !confirmed)) return
    submitting.current = true
    setBusy(true)
    try {
      const result = await automation.submit(review)
      if (result.reused) message.info(`相同任务 #${result.id} 已在排队或执行，已为你打开，未重复创建`)
      submitted(result.id)
    } catch (e) {
      // HTTP 响应丢失时任务可能已入队，必须先核对执行记录。
      if (!(e instanceof ApiError) || !e.status || e.status === 408 || e.status >= 500) setUncertain(true)
    } finally {
      submitting.current = false
      setBusy(false)
    }
  }
  return <Modal open title="新建执行" onCancel={close} maskClosable={false} keyboard={!busy} closable={!busy} width={730} style={{ top: 28 }}
    footer={<div className="auto-footer">
      {uncertain ? <Link to="/ansible" onClick={close}>查看执行历史</Link> : <>
        <Button disabled={busy} onClick={review ? () => setReview(undefined) : close}>{review ? '上一步' : '取消'}</Button>
        <Button danger={!!review && !review.check} type="primary" disabled={!runtime?.available || missing || !catalog || (!!review && !review.check && !confirmed)} loading={busy}
          onClick={review ? submit : form.submit}>{review ? (review.check ? '开始预演' : '确认正式执行') : '核对执行范围'}</Button>
      </>}
    </div>}>
    <Steps className="auto-steps" size="small" responsive={false} current={review ? 1 : 0} items={[{ title: '配置任务' }, { title: '确认范围' }]} />
    {runtime && !runtime.available && <Alert showIcon type="error" message="请在后端安装 ansible-core 或配置 OPSHUB_ANSIBLE_PLAYBOOK 后重启服务。" />}
    {missing && <Alert type="info" showIcon message="执行前请先完成以下准备" description={<div className="toolbar">
      {!targets.length && <Link to="/ansible/hosts" onClick={close}>添加并启用主机</Link>}
      {!catalog.playbooks.length && <Link to="/ansible/playbooks" onClick={close}>新建剧本</Link>}
      {!catalog.credentials.length && <Link to="/ansible/credentials" onClick={close}>导入凭据</Link>}
    </div>} />}
    {!catalog ? <Spin /> : <Form className="auto-form" form={form} initialValues={initial} layout="vertical" onFinish={confirm} style={{ display: review ? 'none' : undefined }}>
      {preset.replay && <Alert type="info" showIcon message="已按当前配置重新填写，删除或停用的主机已排除。请核对剧本版本、凭据和范围。" />}
      <div className="auto-fields">
        <Form.Item name="playbook" label="剧本" rules={required}>
          <Select {...pick} placeholder="选择已保存剧本" options={catalog.playbooks.map(p => ({ value: p.id, label: p.name + ' · v' + p.version }))} />
        </Form.Item>
        <Form.Item name="credential" label="平台凭据" rules={required}>
          <Select {...pick} placeholder="选择私钥或密码" options={catalog.credentials.map(c => ({ value: c.id, label: c.name + (c.kind === 'key' ? ' · 私钥' : ' · 密码') }))} />
        </Form.Item>
      </div>
      <Form.Item label={'目标主机 · 已选 ' + selected.length + ' 台'} required>
        <div className="toolbar auto-select-tools">
          <Select size="small" {...pick} placeholder="按组添加" value={null} style={{ width: 190 }}
            onChange={(g: string) => form.setFieldValue('hosts', [...new Set([...selected, ...targets.filter(h => h.group === g).map(h => h.id)])])}
            options={groups.map(g => ({ value: g, label: g + ' (' + targets.filter(h => h.group === g).length + ')' }))} />
          <Button type="link" size="small" onClick={() => form.setFieldValue('hosts', targets.map(h => h.id))}>全部启用主机</Button>
          <Button type="link" size="small" onClick={() => form.setFieldValue('hosts', [])}>清空</Button>
        </div>
        <Form.Item name="hosts" rules={required} noStyle>
          <HostPicker targets={targets} all={catalog.hosts} />
        </Form.Item>
        {/* 走跳板的主机最容易漏的是跳板凭据：缺了要等执行到一半才报错，这里提前点出来。 */}
        {selected.some(id => {
          const h = targets.find(t => t.id === id)
          return h?.jumpHostId && !h.jumpCredentialId
        }) && <Alert type="warning" showIcon style={{ marginTop: 8 }}
          message="所选主机里有走跳板的，但没有设置跳板机登录凭据"
          description={<span>到 <Link to="/ansible/hosts" onClick={close}>主机清单</Link> 编辑该主机补上，否则执行时会连不上跳板机。</span>} />}
      </Form.Item>
      <Form.Item name="check" label="执行模式" extra={checking === false ? '剧本可能会修改目标主机，下一步须再次确认。' : '使用 --check 预测变更。部分模块会跳过，剧本也可以覆盖检查模式。'}>
        <Radio.Group optionType="button" buttonStyle="solid" options={[{ label: '预演', value: true }, { label: '正式执行', value: false }]} />
      </Form.Item>
      <Form.Item name="variables" label="额外变量（-e 或 JSON）" extra="ansible_user 覆盖本次登录用户。指定提权用户不会自动提权，需剧本启用或加 ansible_become=true。变量会留存，请勿填密码。">
        <Input.TextArea className="mono" autoSize={{ minRows: 1, maxRows: 5 }} placeholder='-e "ansible_user=kylin ansible_become_user=root"' />
      </Form.Item>
      <Collapse size="small" items={[{ key: 'options', forceRender: true, label: '高级参数 · 并发、超时、标签', children: <>
        <div className="auto-fields">
          <Form.Item label="并发数" name="forks" rules={required}><InputNumber min={1} max={20} precision={0} /></Form.Item>
          <Form.Item label="超时（秒）" name="timeout" rules={required}><InputNumber min={10} max={7200} precision={0} /></Form.Item>
        </div>
        <Form.Item name="tags" label="指定标签"><Input placeholder="用英文逗号分隔，留空执行全部默认任务" /></Form.Item>
      </> }]} />
    </Form>}
    {review && <div className="auto-review">
      {uncertain ? <Alert showIcon type="warning" message="提交结果未确认，任务可能已创建。请先查看执行历史，避免重复执行。" />
        : <Alert showIcon type={review.check ? 'info' : 'warning'} message={review.check ? '即将预演，请确认剧本可信且支持检查模式' : '即将正式执行，可能对目标主机产生实际变更'} />}
      {runtime && !runtime.knownHosts && review.hosts.some(h => !h.hostKey) && <Alert showIcon type="warning" message="部分主机暂无公钥。需要远程连接时，请先打开一次 SSH 终端或文件管理自动登记，也可在主机清单预填公钥。" />}
      {(() => {
        // 连接方式在主机清单里配置，这里只做核对提示：混合了直连与跳板时最容易看漏。
        const viaJump = review.hosts.filter(h => h.jumpHostId)
        if (!viaJump.length) return null
        const names = [...new Set(viaJump.map(h => (catalog?.hosts || []).find(j => j.id === h.jumpHostId)?.name || '跳板机'))]
        return <Alert showIcon type="info" message={`${viaJump.length} 台主机经跳板机连接：${names.join('、')}`}
          description={viaJump.length < review.hosts.length
            ? `其余 ${review.hosts.length - viaJump.length} 台直连。连接方式跟随主机清单，不在本次执行里单独设置。`
            : '连接方式跟随主机清单，不在本次执行里单独设置。'} />
      })()}
      <dl className="auto-meta">
        <dt>剧本</dt><dd>{review.playbook.name} · v{review.playbook.version}</dd>
        <dt>凭据</dt><dd>{review.credential.name} · v{review.credential.version}（{review.credential.kind === 'key' ? 'SSH 私钥' : '登录密码'}）</dd>
        <dt>运行参数</dt><dd>并发 {review.forks} · 超时 {review.timeout} 秒 · {review.tags || '默认标签'}</dd>
        {review.vars && <><dt>额外变量</dt><dd><code>{JSON.stringify(review.vars)}</code></dd></>}
      </dl>
      <div className="panel-title">执行范围 · {review.count} 台 <span>实际匹配范围还受剧本 hosts 限制</span></div>
      <Table rowKey="id" size="small" pagination={false} dataSource={review.hosts} scroll={{ y: 235, x: 560 }}
        columns={[{ title: '别名', dataIndex: 'name' }, { title: '主机地址', dataIndex: 'address' }, { title: '登录用户', render: (_, h) => String(review.vars?.ansible_user || h.username) }, { title: '端口', dataIndex: 'port', width: 70 },
          { title: '连接', width: 130, render: (_, h) => <JumpTag host={h} hosts={catalog?.hosts || []} /> },
          { title: '分组', dataIndex: 'group', render: s => <Tag>{s}</Tag> }]} />
      {!review.check && !uncertain && <Checkbox style={{ marginTop: 16 }} checked={confirmed} onChange={e => setConfirmed(e.target.checked)}>
        已核对 {review.count} 台目标主机和执行参数，确认允许实际变更
      </Checkbox>}
    </div>}
  </Modal>
}
