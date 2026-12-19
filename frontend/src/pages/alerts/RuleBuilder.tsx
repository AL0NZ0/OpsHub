import { useState } from 'react'
import { App, AutoComplete, Button, Dropdown, Input, InputNumber, Modal, Select } from 'antd'
import { DeleteOutlined, DownOutlined, PlusOutlined } from '@ant-design/icons'
import { blankRule, examples, fromGroups, newGroup, type Field, type FormGroup, type FormRule } from './alertRuleForm'

interface BuilderProps {
  groups: FormGroup[]
  change: (groups: FormGroup[]) => void
}

function Fields({ title, rows, change, hints }: {
  title: string
  rows: Field[]
  change: (rows: Field[]) => void
  hints: string[]
}) {
  const options = hints.filter(key => !rows.some(row => row[0] === key)).map(value => ({ value }))
  const patch = (index: number, pair: Field) => change(rows.map((row, i) => i === index ? pair : row))
  return <div className="prule-fields">
    <div className="prule-line">
      <strong>{title}</strong>
      <Button size="small" type="link" icon={<PlusOutlined />} onClick={() => change([...rows, ['', '']])}>添加{title}</Button>
    </div>
    {rows.map(([key, value], i) => <div key={i} className="prule-pair">
      <AutoComplete aria-label={title + '键 ' + (i + 1)} value={key} options={options} placeholder="键名"
        onChange={k => patch(i, [k, value])} />
      {key === 'severity' && title !== '注释'
        ? <AutoComplete aria-label="级别" value={value} options={['critical', 'warning', 'info'].map(v => ({ value: v }))}
          placeholder="级别" onChange={v => patch(i, [key, v])} />
        : <Input.TextArea aria-label={title + '值 ' + (i + 1)} value={value} autoSize={{ minRows: 1, maxRows: 5 }}
          placeholder={title === '注释' ? '{{ $labels.instance }} 当前值 {{ $value }}' : '值'}
          onChange={e => patch(i, [key, e.target.value])} />}
      <Button type="text" aria-label={'移除' + title + ' ' + (i + 1)} icon={<DeleteOutlined />}
        onClick={() => change(rows.filter((_, idx) => idx !== i))} />
    </div>)}
  </div>
}

function Threshold({ value, apply }: { value: string; apply: (expr: string) => void }) {
  const [expr, setExpr] = useState(value)
  const [op, setOp] = useState('>')
  const [threshold, setThreshold] = useState<number | null>(0)
  const result = expr.trim() && threshold !== null ? '(' + expr.trim() + ') ' + op + ' ' + threshold : ''
  return <>
    <label className="prule-label">指标或计算表达式
      <Input.TextArea className="mono" value={expr} placeholder="例如 up" autoSize={{ minRows: 2, maxRows: 6 }}
        onChange={e => setExpr(e.target.value)} />
    </label>
    <div className="prule-line">
      <Select aria-label="比较符" value={op} onChange={setOp}
        options={['>', '>=', '==', '!=', '<=', '<'].map(v => ({ value: v }))} />
      <InputNumber aria-label="阈值" value={threshold} onChange={setThreshold} />
      <Button type="primary" disabled={!result} onClick={() => apply(result)}>应用条件</Button>
    </div>
    <pre className="prule-code">{result || '输入表达式和阈值后生成 PromQL'}</pre>
  </>
}

export default function RuleBuilder({ groups, change }: BuilderProps) {
  const { modal } = App.useApp()
  const [gi, setGroup] = useState(0)
  const [ri, setRule] = useState(0)
  const [threshold, setThreshold] = useState(false)
  const group = groups[gi]
  const rule = group.rules[ri]
  const canAdd = groups.reduce((n, g) => n + g.rules.length, 0) < 100
  const patchGroup = (part: Partial<FormGroup>) =>
    change(groups.map((g, i) => i === gi ? { ...g, ...part } : g))
  const patch = (part: Partial<FormRule>) =>
    patchGroup({ rules: group.rules.map((r, i) => i === ri ? { ...r, ...part } : r) })
  const choose = (g: number, r: number) => { setGroup(g); setRule(r) }
  const addRule = (item = blankRule()) => {
    patchGroup({ rules: [...group.rules, item] })
    setRule(group.rules.length)
  }
  const remove = (isGroup: boolean) => {
    modal.confirm({
      title: isGroup ? '删除此组及组内全部规则？' : '删除当前规则？',
      content: isGroup ? group.name : rule.alert, okText: '删除', okButtonProps: { danger: true },
      onOk: () => {
        if (isGroup) {
          change(groups.filter((_, i) => i !== gi))
          choose(Math.max(gi - 1, 0), 0)
        } else {
          patchGroup({ rules: group.rules.filter((_, i) => i !== ri) })
          setRule(Math.max(ri - 1, 0))
        }
      },
    })
  }
  return <div className="prule-builder">
    <nav aria-label="规则目录">
      <div className="prule-line">
        <strong>规则组 · {groups.length}</strong>
        <Button size="small" type="link" disabled={groups.length >= 20 || !canAdd} icon={<PlusOutlined />}
          onClick={() => { change([...groups, newGroup()]); choose(groups.length, 0) }}>添加组</Button>
      </div>
      <div className="prule-tree">
        {groups.map((g, i) => <div key={i}>
          <button type="button" title={g.name} onClick={() => choose(i, 0)}>{g.name || '未命名组'} <span>{g.rules.length}</span></button>
          {g.rules.map((r, j) => <button className="prule-child" type="button" key={j} aria-pressed={gi === i && ri === j}
            title={r.alert} onClick={() => choose(i, j)}>{r.alert || '未命名规则'}</button>)}
        </div>)}
      </div>
      <Button icon={<PlusOutlined />} disabled={!canAdd} onClick={() => addRule()} block>组内添加规则</Button>
    </nav>
    <section>
      <div className="prule-group-settings">
        <div className="prule-grid">
          <label className="prule-label">规则组名称
            <Input placeholder="例如 node" value={group.name} onChange={e => patchGroup({ name: e.target.value })} />
          </label>
          <label className="prule-label">评估间隔
            <Input placeholder="默认 1m" value={group.interval || ''} onChange={e => patchGroup({ interval: e.target.value })} />
          </label>
        </div>
        <Fields title="组标签" rows={group.labels} change={labels => patchGroup({ labels })} hints={['team', 'env', 'cluster']} />
        {groups.length > 1 && <Button danger size="small" type="link" onClick={() => remove(true)}>删除整组</Button>}
      </div>
      <div className="prule-line">
        <strong>告警条件</strong>
        <Dropdown trigger={['click']} menu={{
          items: ['采集失败', 'CPU 使用率过高', 'Pod 频繁重启'].map((label, i) => ({ label, key: i })),
          onClick: ({ key }) => {
            const template = fromGroups([{ name: '', rules: [examples[Number(key)]] }])[0].rules[0]
            modal.confirm({ title: '用示例替换当前规则？', content: template.expr, okText: '填入示例', onOk: () => patch({ ...template, keep_firing_for: undefined }) })
          },
        }}>
          <Button type="link" size="small">填入示例 <DownOutlined /></Button>
        </Dropdown>
        {group.rules.length > 1 && <Button type="link" size="small" danger onClick={() => remove(false)}>删除规则</Button>}
      </div>
      <div className="prule-grid prule-conditions">
        <label className="prule-label">告警名称
          <Input value={rule.alert} placeholder="例如 InstanceDown" onChange={e => patch({ alert: e.target.value })} />
        </label>
        <label className="prule-label">持续时长 · for
          <Input value={rule.for || ''} placeholder="立即触发" onChange={e => patch({ for: e.target.value })} />
        </label>
        <label className="prule-label">延迟恢复
          <Input value={rule.keep_firing_for || ''} placeholder="立即恢复" onChange={e => patch({ keep_firing_for: e.target.value })} />
        </label>
      </div>
      <div className="prule-line">
        <label htmlFor="prule-promql">PromQL 表达式</label>
        <Button type="link" size="small" onClick={() => setThreshold(true)}>阈值生成器</Button>
      </div>
      <Input.TextArea id="prule-promql" className="mono" spellCheck={false} autoSize={{ minRows: 2, maxRows: 8 }}
        value={rule.expr} placeholder="up == 0" onChange={e => patch({ expr: e.target.value })} />
      <div className="prule-note">返回的每条时间序列均视为命中。使用比较运算过滤，避免使用 bool。</div>
      <Fields title="标签" rows={rule.labels} hints={['severity', 'team', 'env', 'cluster']} change={labels => patch({ labels })} />
      <Fields title="注释" rows={rule.annotations} hints={['summary', 'description', 'runbook_url']} change={annotations => patch({ annotations })} />
      <div className="prule-note mono">{'{{ $labels.instance }} · {{ $value }} · {{ $value | humanizePercentage }}'}</div>
    </section>
    <Modal open={threshold} onCancel={() => setThreshold(false)} title="阈值生成器" footer={null} destroyOnHidden>
      <Threshold value={rule.expr} apply={expr => { patch({ expr }); setThreshold(false) }} />
    </Modal>
  </div>
}
