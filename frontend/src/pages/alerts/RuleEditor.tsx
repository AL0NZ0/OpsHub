import { useEffect, useRef, useState } from 'react'
import { Alert, App, Button, ConfigProvider, Drawer, Input, Modal, Segmented, Select, Switch, Tag } from 'antd'
import { CheckCircleOutlined, ExperimentOutlined, UploadOutlined } from '@ant-design/icons'
import { datasourceApi } from '../../api'
import { alertRulesApi, type RuleFile, type RuleResult } from '../../api/alertRules'
import { routingApi } from '../../api/alertRouting'
import { can } from '../../auth'
import LoadError from '../../components/LoadError'
import { useRemote } from '../../hooks'
import { exampleFile, fromGroups, newGroup, toGroups } from './alertRuleForm'
import RuleBuilder from './RuleBuilder'

export type Editor = { file?: RuleFile; mode: 'form' | 'yaml' }
type Action = 'convert' | 'preview' | 'save' | 'check' | 'read'

function Recipients({ labels }: { labels: Record<string, string> }) {
  const [status, setStatus] = useState<'firing' | 'resolved'>()
  const allowed = can('alerts:manage') && can('query:view')
  const result = useRemote(allowed && status ? status : null, async signal => {
    const policy = await routingApi.get(signal)
    if (!policy.enabled) return null
    // 与服务端 notificationLabels 一致，告警来源由系统确定。
    return routingApi.preview(policy.config, {
      ...labels, source: 'prometheus', severity: labels.severity || 'warning',
    }, status!)
  })
  if (!allowed) return null
  return <>
    <div className="prule-line">
      {status ? <>
        <span>已保存的发送策略</span>
        <Segmented<'firing' | 'resolved'> size="small" value={status} onChange={setStatus}
          options={[{ value: 'firing', label: '触发' }, { value: 'resolved', label: '恢复' }]} />
      </> : <Button size="small" onClick={() => setStatus('firing')}>模拟收件人</Button>}
      {result.loading && <span>匹配中…</span>}
      {result.data === null && <span>发送策略已停用，沿用转发目标的过滤设置。</span>}
      {result.data && <span>预计通知 {result.data.recipients.join('、') || '0 人'}</span>}
    </div>
    <LoadError {...result} />
    {result.data?.matches.map((match, i) => <div key={i} className="prule-note">
      {match.receiver} · 首次等待 {match.groupWait} · 变更间隔 {match.groupInterval} · 重复间隔 {match.repeatInterval}
    </div>)}
  </>
}

function Results({ results }: { results: RuleResult[] }) {
  return <>
    <div className="prule-note">仅查询当前指标，不计持续时长或延迟恢复，不保存规则或发送通知。每条规则最多展示 5 个样本。</div>
    {results.map(item => <section key={JSON.stringify([item.group, item.alert])} className="prule-result">
      <div className="prule-line">
        <strong>{item.group} / {item.alert}</strong>
        {item.error ? <Tag color="error">评估失败</Tag> : <Tag color={item.total ? 'orange' : 'green'}>命中 {item.total} 条</Tag>}
      </div>
      {item.error && <Alert type="error" message={item.error} />}
      {item.samples?.map((sample, i) => <div key={i} className="prule-sample">
        <b className="mono">{sample.value}</b>
        {Object.entries(sample.labels || {}).map(([k, v]) => <Tag key={k}>{k}={v}</Tag>)}
        {Object.entries(sample.annotations || {}).map(([k, v]) => <div key={k}>{k} · {v}</div>)}
        <Recipients labels={sample.labels} />
      </div>)}
    </section>)}
  </>
}

const blank = [newGroup()]
const maxYaml = 256 * 1024

export default function RuleEditor({ file, mode: initialMode, close, saved }: Editor & { close: () => void; saved: () => void }) {
  const { modal, message } = App.useApp()
  const [mode, setMode] = useState(initialMode)
  const [name, setName] = useState(file?.name || '')
  const [source, setSource] = useState(file?.datasourceId)
  const [enabled, setEnabled] = useState(file?.enabled || false)
  const [form, setForm] = useState(() => file ? fromGroups(file.groups) : blank)
  const [yaml, setYaml] = useState('')
  const [busy, setBusy] = useState<Action>()
  const [error, setError] = useState('')
  const [preview, setPreview] = useState<RuleResult[]>()
  const [dirty, setDirty] = useState(false)
  const upload = useRef<HTMLInputElement>(null)
  const current = useRef<AbortController>()
  const ds = useRemote('rule-datasources', datasourceApi.list)
  const sources = ds.data?.filter(d => d.type === 'prometheus') || []
  const dsId = source ?? (sources.find(d => d.isDefault) || sources[0])?.id
  const validSource = sources.some(d => d.id === dsId)
  const modified = () => { setError(''); setDirty(true) }
  useEffect(() => () => current.current?.abort(), [])

  const run = async (action: Action, fn: (signal: AbortSignal) => Promise<void>) => {
    if (current.current) return
    const controller = new AbortController()
    current.current = controller
    setBusy(action)
    setError('')
    try {
      await fn(controller.signal)
    } catch (err) {
      if (!controller.signal.aborted) setError(err instanceof Error ? err.message : '操作失败，请稍后重试')
    } finally {
      current.current = undefined
      setBusy(undefined)
    }
  }

  const readYaml = async () => {
    if (!yaml.trim()) throw new Error('请先上传文件或粘贴规则 YAML')
    if (new Blob([yaml]).size > maxYaml) throw new Error('YAML 大小不能超过 256 KiB')
    return (await alertRulesApi.convert({ yaml }, current.current?.signal)).groups
  }

  const switchMode = () => run('convert', async signal => {
    if (mode === 'form') {
      setYaml(form === blank ? '' : (await alertRulesApi.convert({ groups: toGroups(form) }, signal)).yaml)
      setMode('yaml')
    } else {
      setForm(!yaml.trim() && !file ? blank : fromGroups(await readYaml()))
      setMode('form')
    }
  })

  const importYaml = (f?: File) => {
    if (!f) return
    void run('read', async () => {
      if (f.size > maxYaml) throw new Error('请选择不超过 256 KiB 的 YAML 文件')
      const text = await f.text()
      modified()
      setYaml(text)
      if (!name.trim()) setName(f.name.replace(/\.ya?ml$/i, ''))
    })
  }

  const submit = (action: 'check' | 'preview' | 'save') => run(action, async signal => {
    if (action === 'save' && !name.trim()) throw new Error('请填写规则文件名')
    if (action !== 'check' && (!dsId || !validSource)) throw new Error('请选择可用的 Prometheus 数据源')
    const groups = mode === 'yaml' ? await readYaml() : toGroups(form)
    if (action === 'check') {
      if (mode === 'form') await alertRulesApi.convert({ groups }, signal)
      message.success(`配置格式校验通过，共 ${groups.length} 组、${groups.reduce((n, group) => n + group.rules.length, 0)} 条规则。请使用预览验证 PromQL。`)
    } else if (action === 'preview') {
      const result = await alertRulesApi.preview({ datasourceId: dsId!, groups }, signal)
      setPreview(result.results)
    } else {
      if (enabled || file?.enabled) {
        const ok = await modal.confirm({
          title: enabled ? '保存并启用规则？' : '保存并停用规则？',
          content: enabled
            ? '系统将按组定时查询并按发送规则通知。变更规则或数据源会重置等待状态，并恢复受影响的告警。'
            : '停用后将停止查询，清除等待状态并恢复文件中正在触发的告警。',
          okText: enabled ? '保存并启用' : '保存并停用',
        })
        if (!ok) return
      }
      await alertRulesApi.save({ name: name.trim(), datasourceId: dsId!, enabled, groups, updatedAt: file?.updatedAt }, file?.id)
      message.success(enabled ? '规则已启用' : '规则已保存，当前已停用')
      saved()
    }
  })

  const cancel = () => {
    if (busy === 'save') return
    if (!dirty) return close()
    modal.confirm({ title: '放弃未保存的修改？', okText: '放弃修改', okButtonProps: { danger: true }, onOk: close })
  }

  return <Drawer open title={file ? '编辑告警规则' : '新增告警规则'} width={1000} onClose={cancel} maskClosable={false}
    rootClassName="prule-editor"
    footer={<>
      {error && <Alert showIcon type="error" className="prule-error" message={error} />}
      <div className="prule-line prule-actions">
        <Switch checked={enabled} aria-label="保存后启用" disabled={!!busy} onChange={v => { modified(); setEnabled(v) }} />
        <span>保存后启用</span>
        <Button icon={<CheckCircleOutlined />} disabled={!!busy} onClick={() => submit('check')} loading={busy === 'check'}>校验格式</Button>
        <Button icon={<ExperimentOutlined />} disabled={!!busy || !validSource} onClick={() => submit('preview')}
          loading={busy === 'preview'}>预览结果</Button>
        <Button type="primary" disabled={!!busy || !validSource} onClick={() => submit('save')} loading={busy === 'save'}>
          {enabled ? '保存并启用' : '保存规则'}
        </Button>
      </div>
    </>}>
    <LoadError {...ds} />
    {!ds.loading && !ds.error && !validSource && <Alert type="warning" showIcon
      message={sources.length ? '原数据源已不可用，请重新选择。' : '未找到 Prometheus 数据源，请先添加数据源。'}
      action={can('datasources:view') ? <a target="_blank" rel="noreferrer" href="/datasources">查看数据源</a> : undefined} />}
    <ConfigProvider componentDisabled={!!busy}>
      <div className="prule-grid prule-top">
        <label className="prule-label">规则文件名
          <Input value={name} onChange={e => { modified(); setName(e.target.value) }} placeholder="例如 集群基础告警" />
        </label>
        <div className="prule-label">
          <label htmlFor="prule-ds">Prometheus 数据源</label>
          <Select id="prule-ds" placeholder="选择数据源" showSearch optionFilterProp="label" loading={ds.loading}
            value={validSource ? dsId : undefined} onChange={v => { modified(); setSource(v) }}
            options={sources.map(d => ({ value: d.id, label: d.name }))} />
        </div>
        <Segmented value={mode} options={[{ label: '图形化', value: 'form' }, { label: 'YAML', value: 'yaml' }]}
          onChange={() => switchMode()} />
      </div>
      {mode === 'form' ? <RuleBuilder groups={form} change={v => { modified(); setForm(v) }} /> :
        <section>
          <div className="prule-line">
            <strong>Prometheus 规则文件</strong>
            <Button size="small" type="link" disabled={!!yaml.trim()} onClick={() => run('convert', async signal => {
              setYaml((await alertRulesApi.convert({ groups: exampleFile }, signal)).yaml)
              modified()
            })}>填入示例</Button>
            <Button icon={<UploadOutlined />} size="small" onClick={() => upload.current?.click()}>选择文件</Button>
            <input hidden type="file" ref={upload} accept=".yaml,.yml" onChange={e => {
              const f = e.target.files?.[0]
              e.target.value = ''
              if (!yaml.trim()) importYaml(f)
              else if (f) modal.confirm({ title: '用文件替换当前 YAML？', content: f.name, okText: '替换', onOk: () => importYaml(f) })
            }} />
          </div>
          <Input.TextArea className="yaml-editor" aria-label="规则 YAML" spellCheck={false} value={yaml} rows={19}
            onChange={e => { modified(); setYaml(e.target.value) }}
            placeholder={'groups:\n  - name: infrastructure\n    rules:\n      - alert: InstanceDown\n        expr: up == 0\n        for: 5m'} />
          <div className="prule-note">仅导入 groups 告警规则，最大 256 KiB。保存后保留配置内容，注释行和格式不会保留。</div>
        </section>}
    </ConfigProvider>
    <Modal title="查询预览" width={760} open={!!preview} footer={null} onCancel={() => setPreview(undefined)}>
      {preview && <Results results={preview} />}
    </Modal>
  </Drawer>
}
