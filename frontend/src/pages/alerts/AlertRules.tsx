import { useState } from 'react'
import { App, Button, Empty, Input, Pagination, Spin, Switch, Tag } from 'antd'
import { DownloadOutlined, PlusOutlined, ReloadOutlined, RightOutlined, SearchOutlined, UploadOutlined } from '@ant-design/icons'
import { alertRulesApi, type RuleFile, type RuleState } from '../../api/alertRules'
import { can } from '../../auth'
import CopyButton from '../../components/CopyButton'
import LoadError from '../../components/LoadError'
import { useRemote } from '../../hooks'
import { fmtTime, SEVERITY_COLOR } from '../../utils'
import RuleEditor, { type Editor } from './RuleEditor'
import './alert-rules.css'

const filters = { all: '全部', firing: '触发中', pending: '等待中', error: '异常', disabled: '已停用' }
type Filter = keyof typeof filters

/** 开关默认启用，只有被显式关闭过的规则才在 switches 里有记录。 */
function ruleEnabled(file: RuleFile, group: string, alert: string) {
  return file.switches?.find(s => s.group === group && s.alert === alert)?.enabled !== false
}

/** 文件里被单独关掉的规则数，用于在文件头部提示。 */
function disabledRules(file: RuleFile) {
  return (file.switches || []).filter(s => !s.enabled).length
}

function counters(file: RuleFile) {
  const states = file.enabled ? file.states || [] : []
  // 统计要排除被单独关掉的规则，否则「触发中」「异常」的数字和展开后看到的行对不上。
  const off = new Set((file.switches || []).filter(s => !s.enabled).map(s => s.group + '\x00' + s.alert))
  const live = states.filter(s => !off.has(s.group + '\x00' + s.alert))
  return {
    all: 1, disabled: Number(!file.enabled),
    firing: live.reduce((n, s) => n + s.firing, 0),
    pending: live.reduce((n, s) => n + s.pending, 0),
    error: live.filter(s => s.error).length,
  }
}

function Status({ state, enabled }: { state?: RuleState; enabled: boolean }) {
  if (!enabled) return <Tag>已停用</Tag>
  if (!state) return <Tag>待评估</Tag>
  return <>
    {state.error && <Tag color="error">评估异常</Tag>}
    {state.firing > 0 && <Tag color="red">触发中 {state.firing}</Tag>}
    {state.pending > 0 && <Tag color="orange">等待中 {state.pending}</Tag>}
    {!state.error && !state.firing && !state.pending && (state.lastEvaluatedAt
      ? <Tag color="green">正常</Tag> : <Tag>待评估</Tag>)}
  </>
}

function RuleDetails({ file, onSwitch, busy }: {
  file: RuleFile
  onSwitch?: (group: string, alert: string, enabled: boolean) => void
  busy?: boolean
}) {
  return file.groups.map(group => <section key={group.name}>
    <div className="prule-group">
      <strong>{group.name}</strong>
      <span>每 {group.interval || '1m'} 评估 · {group.rules.length} 条规则</span>
      {Object.entries(group.labels || {}).map(([k, v]) => <Tag key={k}>{k}={v}</Tag>)}
    </div>
    {group.rules.map(rule => {
      const state = file.states?.find(s => s.group === group.name && s.alert === rule.alert)
      const severity = rule.labels?.severity || group.labels?.severity
      const on = ruleEnabled(file, group.name, rule.alert)
      return <article key={rule.alert} className="prule-row">
        <div>
          <strong>{rule.alert}</strong> {severity && <Tag color={SEVERITY_COLOR[severity]}>{severity}</Tag>}
          <div className="prule-note">
            持续 {rule.for || '0s'} · 延迟恢复 {rule.keep_firing_for || '0s'}
          </div>
        </div>
        <div>
          <div className="prule-expression">
            <code className="mono">{rule.expr}</code>
            <CopyButton text={rule.expr} tooltip="复制 PromQL" />
            {can('query:view') && <a className="prule-query" target="_blank" rel="noreferrer"
              href={'/query?' + new URLSearchParams({ ds: file.datasourceId, expr: rule.expr })}>查看趋势</a>}
          </div>
          {rule.annotations?.summary && <div className="prule-note">{rule.annotations.summary}</div>}
          {state?.error && <div className="prule-failure">{state.error}</div>}
        </div>
        <div>
          <Status state={state} enabled={file.enabled && on} />
          <div className="prule-note">{on ? `最近评估 ${fmtTime(state?.lastEvaluatedAt, '—')}` : '已单独停用，不参与评估'}</div>
        </div>
        {/* 单条开关独立于文件开关和规则 YAML：关掉只影响这一条，改 YAML 不会冲掉。
            文件已停用时整份都不跑，这里禁用避免造成「开了也没用」的误解。 */}
        {onSwitch && <div className="prule-switch">
          <Switch size="small" checked={on} disabled={busy || !file.enabled}
            aria-label={`启停规则 ${rule.alert}`}
            onChange={checked => onSwitch(group.name, rule.alert, checked)} />
        </div>}
        {(Object.keys(rule.labels || {}).length > 0 || Object.keys(rule.annotations || {}).length > 0) &&
          <details>
            <summary>标签与注释</summary>
            {Object.entries(rule.labels || {}).map(([k, v]) => <Tag key={k}>{k}={v}</Tag>)}
            {Object.entries(rule.annotations || {}).map(([k, v]) => <div key={k}>{k} · {v}</div>)}
          </details>}
      </article>
    })}
  </section>)
}

async function download(file: RuleFile) {
  const { yaml } = await alertRulesApi.convert({ groups: file.groups })
  const url = URL.createObjectURL(new Blob([yaml], { type: 'application/yaml' }))
  const anchor = document.createElement('a')
  anchor.download = file.name.replace(/[\\/]/g, '_').replace(/\.ya?ml$/i, '') + '.yaml'
  anchor.href = url
  anchor.click()
  setTimeout(() => URL.revokeObjectURL(url), 30000)
}

const pageSize = 10

export default function AlertRules() {
  const { message, modal } = App.useApp()
  const writable = can('alerts:manage') && can('query:view')
  const list = useRemote('alert-rules', alertRulesApi.list, 30)
  const [editing, setEditing] = useState<Editor>()
  const [busy, setBusy] = useState('')
  const [filter, setFilter] = useState<Filter>('all')
  const [query, setQuery] = useState('')
  const [page, setPage] = useState(1)
  const [open, setOpen] = useState<string>()
  const files = list.data || []
  const views = files.map(file => ({ file, counts: counters(file) }))
  const match = (value: string) => value.toLowerCase().includes(query.trim().toLowerCase())
  const rows = views.filter(({ file, counts }) => counts[filter] && (
    !query || match(file.name) || match(file.datasourceName) ||
    file.groups.some(group => match(group.name) || group.rules.some(rule => match(rule.alert) || match(rule.expr)))
  ))
  const current = Math.min(page, Math.ceil(rows.length / pageSize) || 1)
  const visible = rows.slice((current - 1) * pageSize, current * pageSize)
  const goToStart = () => { setPage(1); setOpen(undefined) }
  const handle = async (file: RuleFile, action: 'toggle' | 'delete' | 'export') => {
    const toggle = action === 'toggle'
    const verb = toggle ? (file.enabled ? '停用' : '启用') : '删除'
    if (action !== 'export' && !await modal.confirm({
      title: verb + '规则文件「' + file.name + '」？',
      content: toggle && !file.enabled ? '系统会定时查询所选数据源并按发送规则通知。' :
        '文件中的全部规则将停止评估，等待状态会清除，正在触发的告警将恢复。' + (toggle ? '' : '删除后无法撤销。'),
      okText: verb, okButtonProps: { danger: !toggle },
    })) return
    setBusy(file.id)
    try {
      if (action === 'export') return await download(file)
      if (toggle) {
        const { name, datasourceId, enabled, groups, updatedAt } = file
        await alertRulesApi.save({ name, datasourceId, enabled: !enabled, groups, updatedAt }, file.id)
      } else await alertRulesApi.remove(file.id)
      message.success('已' + verb)
      await list.reload()
    } catch (err) {
      message.error(err instanceof Error ? err.message : '操作失败')
    } finally {
      setBusy('')
    }
  }

  // 单条规则的开关不需要二次确认：影响面就是这一条，改错了再点回来即可。
  const toggleRule = async (file: RuleFile, group: string, alert: string, enabled: boolean) => {
    setBusy(file.id)
    try {
      await alertRulesApi.setSwitch(file.id, group, alert, enabled)
      message.success((enabled ? '已启用 ' : '已停用 ') + alert)
      await list.reload()
    } catch (err) {
      message.error(err instanceof Error ? err.message : '操作失败')
    } finally {
      setBusy('')
    }
  }

  return <div className="prule">
    <div className="toolbar">
      <div className="status-filter">
        {(Object.keys(filters) as Filter[]).map(k => <button key={k} type="button" aria-pressed={filter === k}
          onClick={() => { setFilter(k); goToStart() }}>{filters[k]} {views.filter(item => item.counts[k]).length}</button>)}
      </div>
      <Input prefix={<SearchOutlined />} value={query} allowClear placeholder="文件、组、规则或 PromQL"
        aria-label="搜索告警规则" onChange={e => { setQuery(e.target.value); goToStart() }} />
      <Button loading={list.loading} icon={<ReloadOutlined />} onClick={() => list.reload()} aria-label="刷新规则" />
      {writable && <>
        <Button icon={<UploadOutlined />} onClick={() => setEditing({ mode: 'yaml' })}>导入 YAML</Button>
        <Button type="primary" icon={<PlusOutlined />} onClick={() => setEditing({ mode: 'form' })}>新增规则</Button>
      </>}
    </div>
    <div className="prule-note">
      每份文件选择一个 Prometheus 数据源，按组定时评估。发送策略停用时沿用转发目标。
      {!writable && ' 当前只读，编辑和预览需同时具备告警管理与数据查询权限。'}
    </div>
    <LoadError {...list} />
    <Spin spinning={list.loading}>
      {!rows.length && !list.error && !list.loading && <Empty image={Empty.PRESENTED_IMAGE_SIMPLE}
        description={files.length ? '没有匹配的规则文件' : '暂无告警规则'} />}
      {visible.map(({ file, counts }, i) => {
        const expanded = open === undefined ? i === 0 : open === file.id
        return <div className="prule-file" key={file.id}>
          <header>
            <button type="button" className="prule-toggle" aria-expanded={expanded}
              onClick={() => setOpen(expanded ? '' : file.id)}>
              <RightOutlined rotate={expanded ? 90 : 0} />
              <span>
                <strong>{file.name}</strong>
                <span className="prule-note">{file.datasourceName || '数据源不可用'} · {file.groups.length} 组 · {file.groups.reduce((n, g) => n + g.rules.length, 0)} 条规则</span>
              </span>
            </button>
            <div>
              <Tag color={file.enabled ? 'blue' : 'default'}>{file.enabled ? '已启用' : '已停用'}</Tag>
              {counts.firing > 0 && <Tag color="red">{counts.firing} 个触发</Tag>}
              {counts.pending > 0 && <Tag color="orange">{counts.pending} 个等待</Tag>}
              {counts.error > 0 && <Tag color="error">{counts.error} 条异常</Tag>}
              {file.enabled && disabledRules(file) > 0 && <Tag>{disabledRules(file)} 条已单独停用</Tag>}
            </div>
            <div className="prule-file-actions">
              {writable && <Switch size="small" aria-label={'启停 ' + file.name} disabled={!!busy}
                checked={file.enabled} onChange={() => handle(file, 'toggle')} />}
              <Button type="link" size="small" icon={<DownloadOutlined />} disabled={!!busy}
                onClick={() => handle(file, 'export')}>导出 YAML</Button>
              {writable && <>
                <Button type="link" size="small" disabled={!!busy} onClick={() => setEditing({ mode: 'form', file })}>编辑</Button>
                <Button type="link" size="small" disabled={!!busy} danger onClick={() => handle(file, 'delete')}>删除</Button>
              </>}
            </div>
          </header>
          {expanded && <RuleDetails file={file} busy={!!busy}
            onSwitch={writable ? (g, a, on) => void toggleRule(file, g, a, on) : undefined} />}
        </div>
      })}
      <Pagination current={current} pageSize={pageSize} showSizeChanger={false} hideOnSinglePage total={rows.length}
        onChange={p => { setPage(p); setOpen(undefined) }} />
    </Spin>
    {editing && <RuleEditor {...editing} close={() => setEditing(undefined)} saved={() => {
      setEditing(undefined); setQuery(''); setFilter('all'); goToStart(); void list.reload()
    }} />}
  </div>
}
