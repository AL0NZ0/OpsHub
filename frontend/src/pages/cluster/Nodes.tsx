import { useMemo, useState } from 'react'
import { Button, Modal, Space, Table, Tag, message } from 'antd'
import { ReloadOutlined } from '@ant-design/icons'
import { k8sApi } from '../../api'
import NodeLabels from './NodeLabels'
import LoadError from '../../components/LoadError'
import { useRemote, useClusterCtx } from '../../hooks'
import { NodeDetailDrawer } from '../../components/DetailDrawers'
import ResourceSearch from '../../components/ResourceSearch'
import { emptySearch, filterRows, hasActiveSearch, type SearchState } from '../../search'
import { fmtBytes, fmtMilli, fmtTime } from '../../utils'
import { can } from '../../auth'

const NODE_FIELDS = [
  { value: 'name', label: '名称' },
  { value: 'ip', label: 'IP' },
  { value: 'status', label: '状态' },
  { value: 'roles', label: '角色' },
  { value: 'version', label: '版本' },
  { value: 'labels', label: '标签' },
  { value: 'all', label: '全部字段' },
]

export default function Nodes() {
  const { clusterId } = useClusterCtx()
  const result = useRemote(clusterId, signal => k8sApi.nodes(clusterId, signal))
  const usage = useRemote(clusterId, async signal => {
    const m = await k8sApi.metrics(clusterId, 'nodes', undefined, signal)
    return Object.fromEntries((m.nodes || []).map((n: any) => [n.name, n]))
  })
  const metrics = usage.error ? {} : usage.data || {}
  const rows = result.data?.items || []
  const loading = result.loading
  const load = () => { void result.reload(); void usage.reload() }
  const [labelUID, setLabelUID] = useState('')
  const labelNode = labelUID && rows.find(row => row.uid === labelUID)
  const [detail, setDetail] = useState<string>('')
  const [search, setSearch] = useState<SearchState>(() => emptySearch('name'))
  const filtered = useMemo(() => filterRows(rows, search), [rows, search])
  const editable = can('k8s:operate')

  const columns = useMemo(
    () => [
      {
        title: '节点名称',
        dataIndex: 'name',
        width: 130,
        ellipsis: true,
        render: (v: string) => (
          <span className="link" onClick={() => setDetail(v)}>
            {v}
          </span>
        ),
      },
      {
        title: '状态',
        dataIndex: 'status',
        width: 100,
        render: (v: string) => <Tag color={v === 'Ready' ? 'success' : v === 'SchedulingDisabled' ? 'gold' : 'error'}>{v}</Tag>,
      },
      { title: '角色', dataIndex: 'roles', width: 72 },
      { title: '版本', dataIndex: 'version', width: 92 },
      { title: '内网 IP', dataIndex: 'internalIP', width: 112, render: (v: string) => <span className="mono">{v || '-'}</span> },
      {
        title: 'CPU',
        width: 160,
        render: (_: any, r: any) => {
          const m = metrics[r.name]
          if (!m) return <span style={{ color: '#86909c' }}>容量 {fmtMilli(r.cpuCapacityMilli)}</span>
          const pct = Math.min(100, Math.round((m.cpuMilli / r.cpuCapacityMilli) * 100))
          return (
            <div>
              <span className="mono">
                {fmtMilli(m.cpuMilli)} / {fmtMilli(r.cpuCapacityMilli)}
              </span>
              <div style={{ height: 4, background: '#f0f0f0', borderRadius: 2, marginTop: 4 }}>
                <div style={{ width: `${pct}%`, height: 4, background: pct > 85 ? '#ff4d4f' : pct > 60 ? '#fa8c16' : '#1677ff', borderRadius: 2 }} />
              </div>
            </div>
          )
        },
      },
      {
        title: '内存',
        width: 160,
        render: (_: any, r: any) => {
          const m = metrics[r.name]
          if (!m) return <span style={{ color: '#86909c' }}>容量 {fmtBytes(r.memCapacityBytes)}</span>
          const pct = Math.min(100, Math.round((m.memBytes / r.memCapacityBytes) * 100))
          return (
            <div>
              <span className="mono">
                {fmtBytes(m.memBytes)} / {fmtBytes(r.memCapacityBytes)}
              </span>
              <div style={{ height: 4, background: '#f0f0f0', borderRadius: 2, marginTop: 4 }}>
                <div style={{ width: `${pct}%`, height: 4, background: pct > 85 ? '#ff4d4f' : pct > 60 ? '#fa8c16' : '#1677ff', borderRadius: 2 }} />
              </div>
            </div>
          )
        },
      },
      { title: '创建时间', dataIndex: 'createdAt', width: 158, render: (v: string) => fmtTime(v) },
      {
        title: '操作',
        width: 190,
        fixed: 'right',
        render: (_: any, r: any) => (
          <Space size={4}>
            <Button type="link" size="small" style={{ padding: 0 }} onClick={() => setDetail(r.name)}>
              详情
            </Button>
            {editable && <Button type="link" size="small" style={{ padding: 0 }} onClick={() => setLabelUID(r.uid)}>标签</Button>}
            {editable && (r.schedulable ? (
              <Button
                type="link"
                size="small"
                style={{ padding: 0 }}
                onClick={() =>
                  Modal.confirm({
                    title: `禁止调度节点「${r.name}」？`,
                    content: '将执行 cordon：已有 Pod 不受影响，但新 Pod 不会再调度到该节点。',
                    onOk: async () => {
                      await k8sApi.cordon(clusterId, r.name, true)
                      message.success('已禁止调度')
                      load()
                    },
                  })
                }
              >
                禁止调度
              </Button>
            ) : (
              <Button
                type="link"
                size="small"
                style={{ padding: 0 }}
                onClick={async () => {
                  await k8sApi.cordon(clusterId, r.name, false)
                  message.success('已恢复调度')
                  load()
                }}
              >
                恢复调度
              </Button>
            ))}
          </Space>
        ),
      },
    ],
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [metrics, clusterId, editable],
  )

  return (
    <div>
      <div className="page-head">
        <div>
          <h2 className="page-title">节点管理</h2>
          <div className="page-desc">查看节点状态、资源用量，管理节点标签与调度状态</div>
        </div>
      </div>
      <div className="page-card">
        <LoadError {...result} />
        <ResourceSearch
          fields={NODE_FIELDS}
          value={search}
          onChange={setSearch}
          placeholder="搜索节点名称 / IP / 状态"
          right={<Button icon={<ReloadOutlined />} loading={loading} onClick={load} aria-label="刷新" />}
        />
        <Table
          rowKey="name"
          size="small"
          loading={loading}
          dataSource={filtered}
          columns={columns as any}
          locale={hasActiveSearch(search) ? { emptyText: '没有匹配搜索条件的节点，试试调整关键字或清除标签过滤' } : undefined}
          pagination={{ defaultPageSize: 20, showSizeChanger: true, showTotal: (t) => `共 ${t} 条` }}
          scroll={{ x: 1260 }}
        />
        {editable && labelNode && <NodeLabels key={clusterId + labelUID} node={labelNode} close={() => setLabelUID('')} refresh={result.reload} />}
        <NodeDetailDrawer open={!!detail} onClose={() => setDetail('')} clusterId={clusterId} name={detail} />
      </div>
    </div>
  )
}
