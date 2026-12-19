import { useMemo, useState } from 'react'
import { Button, Empty, Modal, Select, Space, Table, Tag, message } from 'antd'
import { ArrowLeftOutlined, PlusOutlined, ReloadOutlined } from '@ant-design/icons'
import { k8sApi } from '../../api'
import LoadError from '../../components/LoadError'
import { useRemote, useClusterCtx } from '../../hooks'
import { fmtTime } from '../../utils'
import { emptySearch, filterRows, hasActiveSearch, type SearchState } from '../../search'
import ResourceSearch from '../../components/ResourceSearch'
import LabelsTag from '../../components/TagCell'
import YamlDrawer from '../../components/YamlDrawer'
import YamlCreateModal from '../../components/YamlCreateModal'
import { can } from '../../auth'

const CRD_FIELDS = [
  { value: 'name', label: '名称' },
  { value: 'kind', label: 'Kind' },
  { value: 'group', label: '分组' },
  { value: 'versions', label: '版本' },
  { value: 'all', label: '全部字段' },
]

const INST_FIELDS = [
  { value: 'name', label: '名称' },
  { value: 'namespace', label: '命名空间' },
  { value: 'labels', label: '标签' },
  { value: 'status', label: '状态' },
  { value: 'summary', label: '摘要' },
  { value: 'all', label: '全部字段' },
]

interface CrdRow {
  name: string
  group: string
  kind: string
  plural: string
  singular?: string
  shortNames?: string[]
  scope: string
  versions: string[]
  servedVersions: string[]
  storageVersion: string
  createdAt: string
  labels?: Record<string, string>
}

function statusColor(s: string): string {
  if (!s) return 'default'
  const t = s.toLowerCase()
  if (/(healthy|running|active|synced|ready|available|bound|succeeded|complete)/.test(t)) return 'success'
  if (/(degraded|failed|error|crash|missing|suspended)/.test(t)) return 'error'
  if (/(progressing|pending|updating|terminating|reconciling)/.test(t)) return 'processing'
  return 'default'
}

/** 自定义资源：CRD 定义列表 + 某 CRD 的实例列表（搜索 / YAML 查看编辑 / 创建 / 删除）。 */
export default function CustomResources() {
  const editable = can('k8s:operate')
  const { clusterId } = useClusterCtx()
  const [crdSearch, setCrdSearch] = useState<SearchState>(() => emptySearch('name'))

  const [selected, setSelected] = useState<CrdRow | null>(null)
  const [version, setVersion] = useState('')
  const [ns, setNs] = useState('')
  const [instSearch, setInstSearch] = useState<SearchState>(() => emptySearch('name'))
  const [yamlCreate, setYamlCreate] = useState(false)
  const [yamlState, setYamlState] = useState<{ open: boolean; name: string; ns?: string; autoEdit?: boolean; readOnly?: boolean }>({ open: false, name: '' })

  const definitions = useRemote(clusterId, signal => k8sApi.crds(clusterId, signal))
  const { reload: loadCrds, loading } = definitions
  const crds = (definitions.data?.items || []) as CrdRow[]
  const spaces = useRemote(selected?.scope === 'Namespaced' ? clusterId : null, signal => k8sApi.namespaces(clusterId, signal))
  const namespaces = (spaces.data?.items || []).map(row => row.name as string)
  const resources = useRemote(selected && version ? [clusterId, selected.name, version, ns].join('/') : null,
    signal => k8sApi.customList(clusterId, selected!.group, version, selected!.plural, ns || undefined, signal))
  const { reload: loadInstances, loading: instLoading } = resources
  const instances = resources.data?.items || []

  const openCrd = (crd: CrdRow) => {
    const ver = crd.storageVersion || crd.servedVersions?.[0] || crd.versions?.[0] || ''
    setSelected(crd)
    setVersion(ver)
    setNs('')
    setInstSearch(emptySearch('name'))
  }

  const filteredCrds = useMemo(() => filterRows(crds, crdSearch), [crds, crdSearch])
  const filteredInstances = useMemo(() => filterRows(instances, instSearch), [instances, instSearch])
  const namespaced = selected?.scope === 'Namespaced'

  const openInstanceYaml = (row: any, readOnly = false, autoEdit = false) =>
    setYamlState({ open: true, name: row.name, ns: namespaced ? row.namespace : undefined, autoEdit, readOnly })

  const deleteInstance = (row: any) => {
    if (!selected) return
    Modal.confirm({
      title: `删除 ${selected.kind}「${row.namespace ? row.namespace + '/' : ''}${row.name}」？`,
      content: '将直接删除集群中的自定义资源实例且不可撤销，请确认影响范围。',
      okText: '确认删除',
      okButtonProps: { danger: true },
      onOk: async () => {
        await k8sApi.customDelete(clusterId, selected.group, version, selected.plural, namespaced ? row.namespace : undefined, row.name)
        message.success('已删除')
        loadInstances()
      },
    })
  }

  // ---------- 实例视图 ----------
  if (selected) {
    const served = selected.servedVersions?.length ? selected.servedVersions : selected.versions || []
    const skeleton = `apiVersion: ${selected.group}/${version}
kind: ${selected.kind}
metadata:
  name: example
${namespaced ? `  namespace: ${ns || 'default'}\n` : ''}spec: {}
`
    const instCols: any[] = [
      {
        key: 'name',
        title: '名称',
        dataIndex: 'name',
        width: 220,
        ellipsis: true,
        render: (v: string, r: any) => (
          <span className="link" onClick={() => openInstanceYaml(r, true)}>
            {v}
          </span>
        ),
      },
      ...(namespaced
        ? [
            {
              key: 'namespace',
              title: '命名空间',
              dataIndex: 'namespace',
              width: 140,
              render: (v: string) => v || '-',
            },
          ]
        : []),
      {
        key: 'status',
        title: '状态',
        dataIndex: 'status',
        width: 150,
        render: (v: string) => (v ? <Tag color={statusColor(v)} style={{ maxWidth: '100%', overflow: 'hidden', textOverflow: 'ellipsis', verticalAlign: 'bottom' }}>{v}</Tag> : <span style={{ color: '#86909c' }}>-</span>),
      },
      {
        key: 'summary',
        title: '摘要（spec）',
        dataIndex: 'summary',
        ellipsis: true,
        render: (v: string) => (v ? <span className="mono">{v}</span> : <span style={{ color: '#86909c' }}>-</span>),
      },
      {
        key: 'labels',
        title: '标签',
        width: 54,
        align: 'center',
        render: (_: any, r: any) => <LabelsTag labels={r.labels} />,
      },
      { key: 'createdAt', title: '创建时间', dataIndex: 'createdAt', width: 160, render: (v: string) => fmtTime(v) },
      {
        key: 'ops',
        title: '操作',
        width: 160,
        render: (_: any, r: any) => (
          <Space size={10}>
            {editable && (
              <Button type="link" size="small" style={{ padding: 0, height: 'auto' }} onClick={() => openInstanceYaml(r, false, true)}>
                编辑
              </Button>
            )}
            <Button type="link" size="small" style={{ padding: 0, height: 'auto' }} onClick={() => openInstanceYaml(r, true)}>
              YAML
            </Button>
            {editable && (
              <Button type="link" size="small" danger style={{ padding: 0, height: 'auto' }} onClick={() => deleteInstance(r)}>
                删除
              </Button>
            )}
          </Space>
        ),
      },
    ]

    return (
      <div>
        <div style={{ marginBottom: 8 }}>
          <Button type="link" icon={<ArrowLeftOutlined />} style={{ padding: 0 }} onClick={() => setSelected(null)}>
            返回自定义资源定义
          </Button>
        </div>
        <div className="page-head">
          <div>
            <h2 className="page-title">
              {selected.kind}
              <span style={{ fontWeight: 400, fontSize: 13, color: '#86909c', marginLeft: 8 }}>
                {selected.group}/{version} · {namespaced ? '命名空间级' : '集群级'} · 共 {filteredInstances.length} 个实例
              </span>
            </h2>
            <div className="page-desc">CustomResourceDefinition：{selected.name}</div>
          </div>
          <div className="toolbar">
            {served.length > 1 && (
              <Select
                style={{ width: 130 }}
                value={version}
                onChange={(v) => setVersion(v)}
                options={served.map((v) => ({ value: v, label: v }))}
                aria-label="CRD 版本"
              />
            )}
            {namespaced && (
              <Select
                style={{ width: 190 }}
                value={ns}
                onChange={setNs}
                showSearch
                optionFilterProp="label"
                options={[{ value: '', label: '全部命名空间' }, ...namespaces.map((n) => ({ value: n, label: n }))]}
              />
            )}
            {editable && (
              <Button type="primary" icon={<PlusOutlined />} onClick={() => setYamlCreate(true)}>
                使用 YAML 创建实例
              </Button>
            )}
          </div>
        </div>

        <div className="page-card">
          <ResourceSearch
            fields={INST_FIELDS}
            value={instSearch}
            onChange={setInstSearch}
            placeholder="搜索实例名称 / 标签 / 状态"
            right={<Button icon={<ReloadOutlined />} loading={instLoading} onClick={() => loadInstances()} aria-label="刷新" />}
          />
          <LoadError {...spaces} />
          <LoadError {...resources} />
          <Table
            rowKey={(r: any) => (r.namespace ? `${r.namespace}/${r.name}` : r.name)}
            size="small"
            loading={instLoading}
            dataSource={filteredInstances}
            columns={instCols}
            locale={hasActiveSearch(instSearch) ? { emptyText: '没有匹配搜索条件的实例，试试调整关键字或清除标签过滤' } : { emptyText: '该 CRD 下暂无实例，可点击右上角「使用 YAML 创建实例」' }}
            pagination={{ defaultPageSize: 20, showSizeChanger: true, showTotal: (t) => `共 ${t} 条` }}
            scroll={{ x: 1000 }}
          />
        </div>

        {yamlState.open && (
          <YamlDrawer
            open={yamlState.open}
            onClose={() => setYamlState((s) => ({ ...s, open: false }))}
            clusterId={clusterId}
            kind=""
            ns={yamlState.ns}
            name={yamlState.name}
            title={`${selected.kind} YAML · ${yamlState.ns ? yamlState.ns + '/' : ''}${yamlState.name}`}
            readOnly={yamlState.readOnly}
            autoEdit={yamlState.autoEdit}
            custom={{ group: selected.group, version, plural: selected.plural }}
            onSaved={() => loadInstances()}
          />
        )}
        {yamlCreate && (
          <YamlCreateModal
            open={yamlCreate}
            clusterId={clusterId}
            title={`使用 YAML 创建 ${selected.kind}`}
            initialYaml={skeleton}
            defaultNamespace={ns || undefined}
            onClose={() => setYamlCreate(false)}
            onCreated={() => loadInstances()}
          />
        )}
      </div>
    )
  }

  // ---------- CRD 列表视图 ----------
  const crdCols: any[] = [
    {
      key: 'name',
      title: '名称',
      dataIndex: 'name',
      width: 240,
      ellipsis: true,
      render: (v: string, r: CrdRow) => (
        <span className="link" onClick={() => openCrd(r)}>
          {v}
        </span>
      ),
    },
    { key: 'kind', title: 'Kind', dataIndex: 'kind', width: 170, ellipsis: true },
    { key: 'group', title: '分组', dataIndex: 'group', width: 210, ellipsis: true },
    {
      key: 'versions',
      title: '版本',
      dataIndex: 'servedVersions',
      width: 110,
      ellipsis: true,
      render: (v: string[], r: CrdRow) => <span className="mono">{(v?.length ? v : r.versions)?.join(', ')}</span>,
    },
    {
      key: 'scope',
      title: '作用域',
      dataIndex: 'scope',
      width: 104,
      render: (v: string) => (v === 'Namespaced' ? <Tag color="blue">命名空间级</Tag> : <Tag>集群级</Tag>),
    },
    { key: 'createdAt', title: '创建时间', dataIndex: 'createdAt', width: 160, render: (v: string) => fmtTime(v) },
    {
      key: 'ops',
      title: '操作',
      width: 150,
      render: (_: any, r: CrdRow) => (
        <Space size={10}>
          <Button type="link" size="small" style={{ padding: 0, height: 'auto' }} onClick={() => openCrd(r)}>
            查看实例
          </Button>
          <Button
            type="link"
            size="small"
            style={{ padding: 0, height: 'auto' }}
            onClick={() => setYamlState({ open: true, name: r.name, readOnly: true })}
          >
            YAML
          </Button>
        </Space>
      ),
    },
  ]

  return (
    <div>
      <div className="page-head">
        <div>
          <h2 className="page-title">自定义资源</h2>
          <div className="page-desc">集群内全部 CustomResourceDefinition（CRD）及其自定义资源实例：支持搜索、YAML 查看/编辑与创建、删除</div>
        </div>
        <div className="toolbar">
          <span style={{ color: '#86909c', fontSize: 13 }}>共 {filteredCrds.length} / {crds.length} 个 CRD</span>
        </div>
      </div>
      <div className="page-card">
        <ResourceSearch
          fields={CRD_FIELDS}
          value={crdSearch}
          onChange={setCrdSearch}
          showLabelFilter={false}
          placeholder="搜索 CRD 名称 / Kind / 分组"
          right={<Button icon={<ReloadOutlined />} loading={loading} onClick={() => loadCrds()} aria-label="刷新" />}
        />
        <LoadError {...definitions} />
        <Table
          rowKey="name"
          size="small"
          loading={loading}
          dataSource={filteredCrds}
          columns={crdCols}
          locale={
            hasActiveSearch(crdSearch)
              ? { emptyText: '没有匹配的 CRD，试试调整搜索条件' }
              : { emptyText: crds.length === 0 && !loading ? <Empty description="集群内没有 CustomResourceDefinition" /> : undefined }
          }
          pagination={{ defaultPageSize: 20, showSizeChanger: true, showTotal: (t) => `共 ${t} 条` }}
          scroll={{ x: 1000 }}
        />
      </div>
      {yamlState.open && !selected && (
        <YamlDrawer
          open={yamlState.open}
          onClose={() => setYamlState((s) => ({ ...s, open: false }))}
          clusterId={clusterId}
          kind="crds"
          ns={undefined}
          name={yamlState.name}
          title={`CRD YAML · ${yamlState.name}`}
          readOnly
        />
      )}
    </div>
  )
}
