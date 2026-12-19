import { useEffect, useState } from 'react'
import { Alert, App, Button, Dropdown, Input, Spin, Switch, Tag, Tooltip } from 'antd'
import {
  ApartmentOutlined, ArrowDownOutlined, ArrowRightOutlined, ArrowUpOutlined, BellOutlined,
  CodeOutlined, DeleteOutlined, EditOutlined, ExperimentOutlined, MoreOutlined, PlusOutlined,
  ReloadOutlined, SearchOutlined, SendOutlined, StopOutlined, TeamOutlined, UserOutlined,
} from '@ant-design/icons'
import { routingApi } from '../../api/alertRouting'
import type { AlertRoute, Receiver, RoutingConfig, RoutingSnapshot } from '../../api/alertRouting'
import LoadError from '../../components/LoadError'
import { useRemote } from '../../hooks'
import ReceiverEditor, { type ReceiverEdit } from './ReceiverEditor'
import RouteEditor, { type RouteEdit } from './RouteEditor'
import { RoutingPreviewDrawer, RoutingYAML } from './RoutingTools'
import { errorText, firstRoute, groupNames, inherit, receiverKind, saveReceiver, usesReceiver } from './routing'
import './alert-routing.css'

const icons = { '个人': <UserOutlined />, '通知组': <TeamOutlined />, '静默': <StopOutlined /> }

function RouteNode({ route, receivers, onEdit, update, parent, position = [], remove, up, down }: {
  route: AlertRoute
  receivers: Receiver[]
  onEdit: (edit: RouteEdit) => void
  update: (next: AlertRoute) => void
  parent?: typeof firstRoute
  position?: number[]
  remove?: () => void
  up?: () => void
  down?: () => void
}) {
  const { modal } = App.useApp()
  const current = inherit(route, parent || firstRoute)
  const target = receivers.find(r => r.name === current.receiver)
  const kind = target && receiverKind(target)
  const children = route.routes || []
  const end = children.findIndex(r => !r.matchers?.length && !r.continue)
  const updateChildren = (routes: AlertRoute[]) => update({ ...route, routes })
  const move = (from: number, to: number) => {
    const ordered = children.slice()
    ordered.splice(to, 0, ...ordered.splice(from, 1))
    updateChildren(ordered)
  }
  const label = parent ? position.join('.') : '默认路由'
  return (
    <div className="ar-node">
      <div className={'ar-route' + (parent ? '' : ' ar-root')}>
        <div className="ar-row ar-between">
          <div className="ar-row">
            <strong>{label}</strong>
            {parent && (!route.matchers?.length ? <Tag color="orange">匹配全部</Tag> :
              route.matchers.map((matcher, index) => <code key={index} className="mono">{matcher}</code>))}
            {route.continue && <Tag color="cyan">继续匹配</Tag>}
            <ArrowRightOutlined className="ar-sub" />
            <span className={'ar-target' + (kind === '静默' ? ' is-muted' : '')}>
              {kind && icons[kind]} {current.receiver}{kind === '静默' ? ' · 静默' : kind === '通知组' ? ' · ' + target?.members?.length + ' 人' : ''}
            </span>
          </div>
          <div className="ar-actions">
            {up && <Button size="small" type="text" aria-label={'上移路由 ' + label} title="上移" icon={<ArrowUpOutlined />} onClick={up} />}
            {down && <Button size="small" type="text" aria-label={'下移路由 ' + label} title="下移" icon={<ArrowDownOutlined />} onClick={down} />}
            <Button type="link" size="small" onClick={() => onEdit({ current: route, parent, apply: update })}>编辑</Button>
            {position.length < 10 && <Button type="link" size="small" icon={<PlusOutlined />}
              onClick={() => onEdit({ parent: current, apply: child => updateChildren([...children, child]) })}>子路由</Button>}
            {remove && <Button type="text" size="small" danger aria-label={'删除路由 ' + label} title="删除路由" icon={<DeleteOutlined />}
              onClick={() => modal.confirm({ title: '删除路由 ' + label + ' 及其全部子路由？', okButtonProps: { danger: true }, onOk: remove })} />}
          </div>
        </div>
        <div className="ar-row ar-timing">
          <span>分组 <b>{groupNames(current.group_by)}</b></span>
          <span>首次等待 <b>{current.group_wait}</b></span>
          <span>变更间隔 <b>{current.group_interval}</b></span>
          <span>重复间隔 <b>{current.repeat_interval}</b></span>
        </div>
      </div>
      {end >= 0 && end < children.length - 1 && <Alert type="warning" showIcon
        message={'子路由 ' + [...position, end + 1].join('.') + ' 先匹配全部告警，后面的同级路由不会生效。请调整顺序或开启继续匹配。'} />}
      {children.length > 0 && <div className="ar-branches" data-deep={position.length >= 3}>
        {children.map((child, i) => (
          <RouteNode key={i} route={child} receivers={receivers} onEdit={onEdit} parent={current} position={[...position, i + 1]}
            update={next => updateChildren(children.map((v, j) => i === j ? next : v))}
            remove={() => updateChildren(children.filter((_, j) => i !== j))}
            up={i > 0 ? () => move(i, i - 1) : undefined}
            down={i < children.length - 1 ? () => move(i, i + 1) : undefined} />
        ))}
      </div>}
    </div>
  )
}

function Directory({ users, config, version, onEdit, update, dirty }: {
  users: RoutingSnapshot['users']
  config: RoutingConfig
  version: number
  onEdit: (edit: ReceiverEdit) => void
  update: (config: RoutingConfig) => void
  dirty: boolean
}) {
  const { modal, message } = App.useApp()
  const [query, setQuery] = useState('')
  const { receivers } = config
  const hasPeople = receivers.some(r => receiverKind(r) === '个人')
  const describe = (r: Receiver) => {
    if (r.members?.length) return r.members.join('、')
    const username = users.find(u => u.id === r.user_id)?.username
    return [
      r.user_id && (username ? '站内 · ' + username : '账号不可用'),
      r.webhook_configs?.length && r.webhook_configs.length + ' 个 Webhook',
    ].filter(Boolean).join('　') || '仅记录，不发送'
  }
  const shown = receivers.filter(r => (r.name + ' ' + describe(r)).toLowerCase().includes(query.toLowerCase().trim()))
  const remove = (target: Receiver) => {
    const group = receivers.find(r => r.members?.includes(target.name))
    if (usesReceiver(config.route, target.name)) return message.warning('该通知对象仍被路由使用，请先修改对应路由。')
    if (group) return message.warning('请先从通知组「' + group.name + '」中移除此成员。')
    modal.confirm({
      title: '从草稿删除「' + target.name + '」？',
      content: '保存后，已移除渠道的待发消息将取消。已发出的消息无法撤回。',
      okButtonProps: { danger: true },
      onOk: () => update({ ...config, receivers: receivers.filter(r => r.name !== target.name) }),
    })
  }
  const test = (target: Receiver) => modal.confirm({
    title: '确认向「' + target.name + '」发送测试消息？',
    content: target.members?.length ? '将实际通知全部成员，包括 ' + target.members.join('、') + '。' : '将通过已配置的通道实际发送测试消息。',
    okText: '确认发送',
    onOk: async () => {
      try {
        const result = await routingApi.test(target.name, version)
        message.success('已提交 ' + result.recipients.length + ' 人的测试消息，请查看转发日志。')
      } catch (err) { message.error(errorText(err)) }
    },
  })
  return (
    <aside className="ar-directory">
      <div className="ar-row ar-between">
        <h3><TeamOutlined /> 通知对象 <span>{receivers.length}</span></h3>
        <div className="ar-row">
          <Button size="small" icon={<PlusOutlined />} onClick={() => onEdit({ kind: '个人' })}>添加个人</Button>
          <Tooltip title={hasPeople ? undefined : '请先添加个人'}>
            <Button size="small" icon={<PlusOutlined />} disabled={!hasPeople} onClick={() => onEdit({ kind: '通知组' })}>建组</Button>
          </Tooltip>
        </div>
      </div>
      <Input aria-label="搜索通知对象" placeholder="搜索名称、账号或成员" allowClear prefix={<SearchOutlined className="ar-sub" />}
        value={query} onChange={e => setQuery(e.target.value)} />
      <div className="ar-people">
        {shown.map(r => {
          const kind = receiverKind(r)
          return (
            <div key={r.name} className="ar-person">
              <span className="ar-icon" data-kind={kind}>{icons[kind]}</span>
              <div>
                <div className="ar-row">
                  <strong>{r.name}</strong>
                  <span className="ar-sub">{kind}{r.members?.length ? ' · ' + r.members.length + ' 人' : ''}</span>
                </div>
                <div className="ar-sub ar-summary" title={describe(r)}>{describe(r)}</div>
              </div>
              <div className="ar-actions">
                <Button size="small" type="text" title="编辑" aria-label={'编辑通知对象 ' + r.name}
                  icon={<EditOutlined />} onClick={() => onEdit({ existing: r, kind })} />
                <Dropdown trigger={['click']} menu={{ items: [
                  ...(kind === '静默' ? [] : [{ key: 'test', icon: <SendOutlined />, label: dirty ? '保存后可测试' : '测试发送', disabled: dirty, onClick: () => test(r) }]),
                  { key: 'remove', icon: <DeleteOutlined />, label: '删除', danger: true, onClick: () => remove(r) },
                ] }}>
                  <Button type="text" size="small" icon={<MoreOutlined />} aria-label={'更多操作 ' + r.name} />
                </Dropdown>
              </div>
            </div>
          )
        })}
        {!shown.length && <div className="empty-hint">没有匹配的通知对象</div>}
      </div>
    </aside>
  )
}

function RoutingWorkbench({ initial, reload }: { initial: RoutingSnapshot; reload: () => void }) {
  const { modal, message } = App.useApp()
  const [saved, setSaved] = useState(initial)
  const [draft, setDraft] = useState(initial)
  const [editReceiver, setReceiver] = useState<ReceiverEdit>()
  const [editRoute, setRoute] = useState<RouteEdit>()
  const [tool, setTool] = useState<'yaml' | 'preview'>()
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const { config, enabled, users } = draft
  const dirty = enabled !== saved.enabled || config !== saved.config
  const update = (value: RoutingConfig) => { setError(''); setDraft({ ...draft, config: value }) }
  const silentDefault = config.receivers.some(r => r.name === config.route.receiver && receiverKind(r) === '静默')

  useEffect(() => {
    if (!dirty) return
    const beforeUnload = (event: BeforeUnloadEvent) => { event.preventDefault(); event.returnValue = true }
    window.addEventListener('beforeunload', beforeUnload)
    return () => window.removeEventListener('beforeunload', beforeUnload)
  }, [dirty])

  const save = async () => {
    setBusy(true)
    setError('')
    try {
      const next = await routingApi.save(draft)
      setSaved(next)
      setDraft(next)
      message.success(next.enabled ? '发送策略已生效' : '配置已保存，继续按转发目标直发')
    } catch (err) { setError(errorText(err)) }
    finally { setBusy(false) }
  }
  const confirmSave = () => {
    if (!enabled && !saved.enabled) return void save()
    modal.confirm({
      title: enabled ? '保存并应用发送策略？' : '停用发送策略并恢复直发？',
      content: <>
        <p>{enabled ? '所有来源的告警将按路由发送，原转发目标暂停直发。移除渠道将取消该渠道的待发消息。' :
          '原转发目标将恢复按来源和级别直发。策略中待发的消息将取消。'}已发出的消息无法撤回。</p>
        {enabled && silentDefault && <Alert type="warning" message="默认路由为静默。未匹配子路由的告警只记录，不发送。" />}
      </>,
      okText: enabled ? '确认应用' : '确认停用', onOk: save,
    })
  }

  return (
    <Spin spinning={busy}>
      <section className="ar-workbench">
        <div className="ar-row ar-between ar-head">
          <div className="ar-row">
            <Switch checked={enabled} aria-label="启用发送策略" onChange={checked => setDraft({ ...draft, enabled: checked })} />
            <strong>启用发送策略</strong>
            {dirty && <Tag color="orange">未保存</Tag>}
            <span className="ar-sub">{saved.enabled ? '当前按路由发送，原转发目标暂停直发。' : '当前按转发目标直发，启用后由路由接管。'}</span>
          </div>
          <div className="ar-row ar-commands" data-dirty={dirty}>
            {dirty ? <Button onClick={() => modal.confirm({ title: '放弃未保存的全部修改？', onOk: () => { setDraft(saved); setError('') } })}>放弃修改</Button>
              : <Button icon={<ReloadOutlined />} aria-label="刷新策略" title="刷新策略" onClick={reload} />}
            <Button icon={<CodeOutlined />} onClick={() => setTool('yaml')}>YAML 导入 / 导出</Button>
            <Button icon={<ExperimentOutlined />} onClick={() => setTool('preview')}>模拟发送</Button>
            <Button type="primary" disabled={!dirty} onClick={confirmSave}>保存策略</Button>
          </div>
        </div>
        {error && <Alert type="error" showIcon message="策略未保存" description={error} />}
        <div className="ar-body">
          <div className="ar-tree">
            <h3><ApartmentOutlined /> 路由树</h3>
            <p className="ar-sub">同级路由从上到下匹配，默认命中即停。没有命中时使用上级通知对象。</p>
            <RouteNode route={config.route} receivers={config.receivers} onEdit={setRoute} update={route => update({ ...config, route })} />
            {!config.route.routes?.length && (
              <div className="ar-empty">
                <BellOutlined />
                <div>{silentDefault ? '添加个人或通知组，再编辑默认路由。' : '所有告警将使用默认路由。'}</div>
                <div>添加子路由可按标签分别通知不同的人。</div>
              </div>
            )}
          </div>
          <Directory users={users} config={config} version={saved.version} onEdit={setReceiver} update={update} dirty={dirty} />
        </div>
        {editReceiver && <ReceiverEditor edit={editReceiver} receivers={config.receivers} users={users} onClose={() => setReceiver(undefined)}
          onApply={next => { update(saveReceiver(config, editReceiver.existing?.name, next)); setReceiver(undefined) }} />}
        {editRoute && <RouteEditor edit={editRoute} receivers={config.receivers} onClose={() => setRoute(undefined)} />}
        {tool === 'yaml' && <RoutingYAML config={config} onClose={() => setTool(undefined)} onApply={update} />}
        {tool === 'preview' && <RoutingPreviewDrawer config={config} onClose={() => setTool(undefined)} />}
      </section>
    </Spin>
  )
}

export default function AlertRouting() {
  const remote = useRemote('alert-routing', routingApi.get)
  return (
    <>
      <LoadError {...remote} />
      {remote.data ? <Spin spinning={remote.loading}>
        <RoutingWorkbench key={remote.updated?.getTime()} initial={remote.data} reload={remote.reload} />
      </Spin> : remote.loading && <div className="ar-empty"><Spin /></div>}
    </>
  )
}
