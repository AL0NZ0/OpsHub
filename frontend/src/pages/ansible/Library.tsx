import { Suspense, useState } from 'react'
import { Button, Dropdown, Empty, Grid, Input, Popconfirm, Select, Table, Tag, Tooltip, message } from 'antd'
import { CloudServerOutlined, DownloadOutlined, FileTextOutlined, KeyOutlined, LockOutlined, PlayCircleOutlined, PlusOutlined, SearchOutlined, UploadOutlined } from '@ant-design/icons'
import dayjs from 'dayjs'
import { automation, type Catalog, type Credential, type Host, type Item, type Playbook } from '../../api/ansible'
import { HostImport, CredentialEditor, HostEditor, PlaybookEditor } from './Editors'
import { downloadHosts } from './hostCsv'
import type { Preset } from './Run'
import { can } from '../../auth'
import { lazyWithRetry as lazy } from '../../lazyWithRetry'

const Remote = lazy(() => import('./Remote'))

interface Props {
  tab: keyof Catalog
  data?: Catalog
  loading: boolean
  run: (v: Preset) => void
  reload: () => void
}

const titles = {
  hosts: ['添加主机', '搜索别名、IP 或分组', '尚未添加主机'],
  playbooks: ['新建剧本', '搜索剧本名称或说明', '从模板或 YAML 文件创建第一个剧本'],
  credentials: ['导入凭据', '搜索凭据名称', '导入 SSH 私钥或密码后，即可在执行时选用'],
}
const updated = { title: '最后更新', dataIndex: 'updatedAt', width: 176, render: (time: string) => dayjs(time).format('YYYY-MM-DD HH:mm') }

export default function Library({ tab, data, loading, run, reload }: Props) {
  const [search, setSearch] = useState('')
  const [group, setGroup] = useState('')
  const [checked, setChecked] = useState<React.Key[]>([])
  const [importing, setImporting] = useState(false)
  const [editing, setEditing] = useState<Item | null>()
  const [adding, placeholder, empty] = titles[tab]
  const canManage = can('ansible:manage')
  const [remote, connect] = useState<{ host: Host; initial: string }>()
  const mobile = Grid.useBreakpoint().xs
  const compact = mobile ? 'small' : 'middle'
  const terminal = can('ssh:terminal')
  const files = can('ssh:read')
  const canRun = can('ansible:run')
  const allHosts = data?.hosts || []
  const groups = [...new Set(allHosts.map(h => h.group))]
  const groupProps = { groups, defaultGroup: group || 'default', hosts: allHosts, credentials: data?.credentials || [] }
  const matches = (...fields: string[]) => fields.join(' ').toLowerCase().includes(search.trim().toLowerCase())
  const hosts = allHosts.filter(h => (!group || group === h.group) && matches(h.name, h.address, h.group))
  const checkedIds = new Set(checked)
  const selected = allHosts.filter(h => checkedIds.has(h.id))
  const ids = selected.filter(h => h.enabled).map(h => h.id)
  const modal = { close: () => setEditing(undefined), done: () => { setEditing(undefined); reload(); setChecked([]) } }
  const props = {
    size: 'middle' as const, rowKey: 'id', loading, scroll: { x: 850 },
    pagination: { pageSize: 12, showSizeChanger: false, hideOnSinglePage: true },
    locale: { emptyText: <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={search || group ? '没有符合条件的记录' : empty} /> },
  }
  function actions(item: Item) {
    if (!canManage) return null
    return <div className="auto-actions">
      <Button type="link" size="small" onClick={async () => {
        try { setEditing(tab === 'playbooks' ? await automation.playbook(item.id) : item) } catch { /* req 已提示 */ }
      }}>编辑</Button>
      <Popconfirm title={'删除「' + item.name + '」？'} description="删除后无法恢复，已保存的执行历史仍会保留。" okText="删除" okButtonProps={{ danger: true }}
        onConfirm={async () => {
          try { await automation[tab].remove(item); message.success('已删除'); modal.done() } catch { /* req 已提示 */ }
        }}>
        <Button type="link" size="small" danger>删除</Button>
      </Popconfirm>
    </div>
  }
  return <div className="page-card">
    <div className="auto-bar toolbar">
      <Input allowClear placeholder={placeholder} prefix={<SearchOutlined />} style={{ width: 250 }} value={search}
        onChange={e => { setSearch(e.target.value) }} />
      {tab === 'hosts' && <Select style={{ width: 170 }} value={group} onChange={g => { setGroup(g) }}
          options={[{ value: '', label: '全部分组' }, ...groups.map(g => ({ value: g, label: g }))]} />}
      {tab === 'hosts' && canRun && <Button icon={<PlayCircleOutlined />} disabled={!ids.length} onClick={() => run({ hosts: ids })}>执行所选 {ids.length || ''}</Button>}
      {tab === 'hosts' && selected.length > 0 && <Button type="link" onClick={() => setChecked([])}>清空选择（{selected.length}）</Button>}
      {tab === 'credentials' && <span className="updated"><LockOutlined /> AES-256-GCM 加密保存，凭据原文不回显</span>}
      {canManage && <div className="toolbar" style={{ marginLeft: 'auto' }}>
        {tab === 'hosts' && <>
          <Button size={compact} icon={<UploadOutlined />} onClick={() => setImporting(true)}>批量导入</Button>
          <Dropdown trigger={['click']} disabled={loading || !allHosts.length} menu={{ items: [
            { key: 'selected', label: '导出已选（' + selected.length + ' 台）', disabled: !selected.length, onClick: () => downloadHosts(selected) },
            { key: 'filtered', label: '导出筛选结果（' + hosts.length + ' 台）', disabled: !hosts.length, onClick: () => downloadHosts(hosts) },
            { key: 'all', label: '导出全部（' + allHosts.length + ' 台）', onClick: () => downloadHosts(allHosts) },
          ] }}>
            <Button size={compact} icon={<DownloadOutlined />}>批量导出</Button>
          </Dropdown>
        </>}
        <Button type="primary" size={tab === 'hosts' ? compact : undefined} icon={<PlusOutlined />} onClick={() => setEditing(null)}>{adding}</Button>
      </div>}
    </div>
    {tab === 'hosts' && <Table<Host> {...props} scroll={mobile ? undefined : { x: 1150 }} dataSource={hosts} rowSelection={canRun || canManage ? { preserveSelectedRowKeys: true, selectedRowKeys: selected.map(h => h.id), onChange: keys => setChecked(keys),
      getCheckboxProps: h => ({ disabled: !canManage && !h.enabled }) } : undefined} columns={[
      { title: '主机别名', dataIndex: 'name', render: (name, h) => <>
        <strong><CloudServerOutlined />　{name}</strong>
        {mobile && <div className="updated">{h.username || '待设置'}@{h.address}:{h.port}<br />{h.group} · {h.enabled ? '已启用' : '已停用'}</div>}
      </> },
      { hidden: mobile, title: '登录用户', dataIndex: 'username', render: s => s || <Tag color="orange">待设置</Tag> },
      { hidden: mobile, title: '地址', dataIndex: 'address', render: (s, h) => {
        const via = h.jumpHostId ? allHosts.find(j => j.id === h.jumpHostId)?.name || '跳板机' : ''
        return <>
          <code>{s}</code>
          {via && <div className="updated"><Tooltip title={`经 ${via} 转发连接`}><Tag color="geekblue" style={{ marginTop: 2 }}>经 {via}</Tag></Tooltip></div>}
        </>
      } },
      { hidden: mobile, title: '端口', dataIndex: 'port', width: 80 },
      { hidden: mobile, title: '主机分组', dataIndex: 'group', render: g => <Tag color="blue">{g}</Tag> },
      { hidden: mobile, title: '执行权限', dataIndex: 'enabled', width: 100, render: enabled => <Tag color={enabled ? 'success' : 'default'}>{enabled ? '已启用' : '已停用'}</Tag> },
      { hidden: mobile, title: '主机公钥', dataIndex: 'hostKey', width: 130, render: (key, h) => {
        if (!key) return '首次自动'
        // 公钥被自动轮换过（通常是重装系统），把时间与次数显式标出来便于追溯。
        if ((h.keyRotateCount || 0) > 0) {
          return <Tooltip title={`已自动更新 ${h.keyRotateCount} 次，最近一次 ${h.keyRotatedAt ? dayjs(h.keyRotatedAt).format('YYYY-MM-DD HH:mm') : '—'}。重装系统后凭据验证通过即自动更新。`}>
            <Tag color="processing">已固定 · 轮换{h.keyRotateCount}次</Tag>
          </Tooltip>
        }
        return '已固定'
      } },
      { ...updated, hidden: mobile }, { hidden: !(terminal || files || canManage), title: '操作', fixed: mobile ? undefined : 'right', width: mobile ? 132 : (terminal || files) ? 225 : 115, render: (_, h) => <div className="auto-actions">
        {terminal && <Button type="link" size="small" disabled={!h.enabled} onClick={() => connect({ host: h, initial: 'term' })}>SSH 终端</Button>}
        {files && <Button type="link" size="small" disabled={!h.enabled} onClick={() => connect({ host: h, initial: 'files' })}>文件</Button>}
        {actions(h)}
      </div> },
    ]} />}
    {tab === 'credentials' && <Table<Credential> {...props} dataSource={data?.credentials.filter(c => matches(c.name))} columns={[
      { title: '凭据名称', dataIndex: 'name', render: name => <strong><KeyOutlined />　{name}</strong> },
      { title: '类型', dataIndex: 'kind', render: kind => <Tag color={kind === 'key' ? 'blue' : 'purple'}>{kind === 'key' ? 'SSH 私钥' : '登录密码'}</Tag> },
      { title: '版本', dataIndex: 'version', render: n => 'v' + n },
      updated, { title: '操作', width: 115, render: (_, item) => actions(item) },
    ]} />}
    {tab === 'playbooks' && <Table<Playbook> {...props} dataSource={data?.playbooks.filter(p => matches(p.name, p.description))} columns={[
      { title: '剧本名称', dataIndex: 'name', render: name => <strong><FileTextOutlined />　{name}</strong> },
      { title: '用途说明', dataIndex: 'description', ellipsis: true, render: s => s || '—' },
      { title: '版本', dataIndex: 'version', width: 88, render: n => <Tag>v{n}</Tag> },
      updated, { title: '操作', width: 164, render: (_, p) => <div className="auto-actions">
        {canRun && <Button type="link" size="small" onClick={() => run({ playbook: p.id })}>执行</Button>}{actions(p)}
      </div> },
    ]} />}
    {remote && <Suspense fallback={<span>加载连接面板…</span>}><Remote {...remote} credentials={data?.credentials || []} close={() => { connect(undefined); reload() }} /></Suspense>}
    {importing && <HostImport {...groupProps} close={() => setImporting(false)} done={() => { setImporting(false); modal.done() }} />}
    {editing !== undefined && (tab === 'hosts' ? <HostEditor {...modal} value={editing as Host || undefined} {...groupProps} />
      : tab === 'credentials' ? <CredentialEditor {...modal} value={editing as Credential || undefined} />
        : <PlaybookEditor {...modal} value={editing as Playbook || undefined} />)}
  </div>
}
