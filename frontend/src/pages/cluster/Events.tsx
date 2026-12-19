import { useMemo, useState } from 'react'
import { useSearchParams } from 'react-router-dom'
import { Button, Select, Table, Tag } from 'antd'
import { ReloadOutlined } from '@ant-design/icons'
import { k8sApi } from '../../api'
import LoadError from '../../components/LoadError'
import { useRemote, useClusterCtx } from '../../hooks'
import ResourceSearch from '../../components/ResourceSearch'
import { emptySearch, filterRows, hasActiveSearch, type SearchState } from '../../search'
import { fmtTime } from '../../utils'

const EVENT_FIELDS = [
  { value: 'reason', label: '原因' },
  { value: 'object', label: '对象' },
  { value: 'message', label: '消息' },
  { value: 'namespace', label: '命名空间' },
  { value: 'type', label: '类型' },
  { value: 'source', label: '来源' },
  { value: 'all', label: '全部字段' },
]

export default function Events() {
  const { clusterId } = useClusterCtx()
  const [params, setParams] = useSearchParams()
  const namespace = params.get('namespace') || ''
  const ns = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/.test(namespace) && namespace.length <= 63 ? namespace : ''
  const type = ['Normal', 'Warning'].find(t => t === params.get('type')) || ''
  const objectUID = params.get('objectUID') || ''
  const object = params.get('object') || ''
  const update = (key: string, value: string) => {
    const next = new URLSearchParams(params)
    if (value) next.set(key, value)
    else next.delete(key)
    if (key === 'namespace' || key === 'objectUID') {
      next.delete('object')
      next.delete('objectUID')
    }
    setParams(next, { replace: true })
  }
  const spaces = useRemote(clusterId, signal => k8sApi.namespaces(clusterId, signal))
  const namespaces = (spaces.data?.items || []).map(row => row.name as string)
  const result = useRemote([clusterId, ns, type, objectUID].join('/'), signal => k8sApi.events(clusterId, ns, type, signal, objectUID))
  const { loading, reload: load } = result
  const rows = result.data?.items || []
  const [search, setSearch] = useState<SearchState>(() => object && !objectUID
    ? { ...emptySearch('object'), keyword: object } : emptySearch('reason'))
  const filtered = useMemo(() => filterRows(rows, search), [rows, search])

  return (
    <div>
      <div className="page-head">
        <div>
          <h2 className="page-title">事件中心</h2>
          <div className="page-desc">按最近发生时间倒序展示集群 Events，最多 500 条</div>
        </div>
        <div className="toolbar">
          <Select
            style={{ width: 200 }}
            value={ns}
            onChange={value => update('namespace', value)}
            showSearch
            optionFilterProp="label"
            options={[{ value: '', label: '全部命名空间' }, ...namespaces.map((n) => ({ value: n, label: n }))]}
          />
          <Select
            style={{ width: 140 }}
            value={type}
            onChange={value => update('type', value)}
            options={[
              { value: '', label: '全部类型' },
              { value: 'Warning', label: 'Warning' },
              { value: 'Normal', label: 'Normal' },
            ]}
          />
        </div>
      </div>
      <div className="page-card">
        <LoadError {...result} />
        <LoadError {...spaces} />
        {objectUID && <Tag closable color="blue" style={{ marginBottom: 12, maxWidth: '100%', whiteSpace: 'normal', overflowWrap: 'anywhere' }}
          onClose={event => { event.preventDefault(); update('objectUID', '') }}>
          {object} · UID {objectUID}
        </Tag>}
        <ResourceSearch
          fields={EVENT_FIELDS}
          value={search}
          onChange={setSearch}
          showLabelFilter={false}
          placeholder="搜索原因 / 对象 / 消息"
          right={<Button icon={<ReloadOutlined />} loading={loading} onClick={load} aria-label="刷新" />}
        />
        <Table
          rowKey={(r: any, i) => `${r.namespace}-${r.objectKind}-${r.objectName}-${r.reason}-${i}`}
          size="small"
          loading={loading}
          dataSource={filtered}
          locale={hasActiveSearch(search) ? { emptyText: '没有匹配搜索条件的事件' } : undefined}
          columns={[
            {
              title: '类型',
              dataIndex: 'type',
              width: 80,
              render: (v: string) => <Tag color={v === 'Warning' ? 'error' : 'blue'}>{v}</Tag>,
              filters: [
                { text: 'Warning', value: 'Warning' },
                { text: 'Normal', value: 'Normal' },
              ],
              onFilter: (v: any, r: any) => r.type === v,
            },
            { title: '原因', dataIndex: 'reason', width: 150 },
            { title: '对象', width: 210, render: (_: any, r: any) => <span>{r.objectKind}/{r.objectName}</span> },
            { title: '命名空间', dataIndex: 'namespace', width: 110 },
            { title: '消息', dataIndex: 'message', ellipsis: true },
            { title: '次数', dataIndex: 'count', width: 66 },
            { title: '最近发生', dataIndex: 'lastSeen', width: 148, render: (v: string) => fmtTime(v) },
            { title: '来源', dataIndex: 'source', width: 150, ellipsis: true },
          ] as any}
          pagination={{ defaultPageSize: 20, showSizeChanger: true, showTotal: (t) => `共 ${t} 条` }}
          scroll={{ x: 1000 }}
        />
      </div>
    </div>
  )
}
