import { Suspense, useEffect, useMemo, useState, type CSSProperties } from 'react'
import { useParams } from 'react-router-dom'
import { Button, Dropdown, Form, Input, InputNumber, Modal, Select, Space, Table, Tag, Tooltip, message } from 'antd'
import { MoreOutlined, ReloadOutlined } from '@ant-design/icons'
import { k8sApi } from '../../api'
import type { ResourceKind } from '../../api/types'
import { useClusterCtx, useRemote } from '../../hooks'
import { fmtBytes, fmtMilli, fmtTime, podPhaseColor } from '../../utils'
import { emptySearch, filterRows, hasActiveSearch, type SearchState } from '../../search'
import ResourceSearch, { type SearchFieldOption } from '../../components/ResourceSearch'
import ColumnSetting from '../../components/ColumnSetting'
import LabelsTag from '../../components/TagCell'
import YamlDrawer from '../../components/YamlDrawer'
import DataDrawer from '../../components/DataDrawer'
import PodLogDrawer from '../../components/PodLogDrawer'
import CopyButton from '../../components/CopyButton'
import LoadError from '../../components/LoadError'
import YamlCreateModal from '../../components/YamlCreateModal'
import ImageCreateModal, { type ImageCreateKind } from '../../components/ImageCreateModal'
import { DeploymentDetailDrawer, PodDetailDrawer } from '../../components/DetailDrawers'
import { can } from '../../auth'
import { lazyWithRetry as lazy } from '../../lazyWithRetry'

const TerminalModal = lazy(() => import('../../components/TerminalModal'))

const KIND_META: Record<string, { title: string; zh: string; desc: string; label: string }> = {
  deployments: { title: 'Deployment', zh: '无状态', desc: '无状态工作负载：支持伸缩、滚动重启、镜像更新与 YAML 编辑', label: 'Deployment' },
  statefulsets: { title: 'StatefulSet', zh: '有状态', desc: '有状态工作负载：支持伸缩、滚动重启、镜像更新与 YAML 编辑', label: 'StatefulSet' },
  daemonsets: { title: 'DaemonSet', zh: '守护进程集', desc: '每个节点运行一个 Pod 的守护进程工作负载', label: 'DaemonSet' },
  replicasets: { title: 'ReplicaSet', zh: '副本集', desc: 'Deployment 底层的副本集，用于排查滚动更新与历史版本', label: 'ReplicaSet' },
  pods: { title: 'Pod', zh: '容器组', desc: '集群中的最小调度单元：支持查看详情、实时日志、Web 终端', label: 'Pod' },
  jobs: { title: 'Job', zh: '任务', desc: '一次性批处理任务', label: 'Job' },
  cronjobs: { title: 'CronJob', zh: '定时任务', desc: '定时任务', label: 'CronJob' },
  hpas: { title: 'HorizontalPodAutoscaler（HPA）', zh: '弹性伸缩', desc: 'HorizontalPodAutoscaler：按指标自动调整工作负载副本数', label: 'HPA' },
  services: { title: 'Service', zh: '服务', desc: '服务发现与负载均衡入口', label: 'Service' },
  ingresses: { title: 'Ingress', zh: '路由', desc: '七层路由入口', label: 'Ingress' },
  networkpolicies: { title: 'NetworkPolicy', zh: '网络策略', desc: 'Pod 级网络访问控制策略', label: 'NetworkPolicy' },
  namespaces: { title: '', zh: '命名空间', desc: '集群内的逻辑隔离单元，支持查看与编辑标签等 YAML 配置', label: '命名空间' },
  configmaps: { title: 'ConfigMap', zh: '配置项', desc: '配置项管理（键值对）', label: 'ConfigMap' },
  secrets: { title: 'Secret', zh: '保密字典', desc: '敏感配置管理（YAML 中的值为 base64 编码）', label: 'Secret' },
  serviceaccounts: { title: 'ServiceAccount', zh: '服务账号', desc: 'Pod 访问 Kubernetes API 使用的服务账号', label: 'ServiceAccount' },
  pvcs: { title: 'PersistentVolumeClaim（PVC）', zh: '存储声明', desc: '存储卷声明', label: 'PVC' },
  pvs: { title: 'PersistentVolume（PV）', zh: '存储卷', desc: '集群级存储卷（PV）', label: 'PV' },
  storageclasses: { title: 'StorageClass', zh: '存储类', desc: '存储类定义（集群级资源）', label: 'StorageClass' },
}

/** 集群级资源（不展示命名空间列与命名空间下拉） */
const CLUSTER_SCOPED = new Set(['storageclasses', 'pvs', 'namespaces'])
/** 不开放删除的资源（StorageClass / PV / Namespace 误删风险过高） */
const NO_DELETE = new Set(['storageclasses', 'pvs', 'namespaces'])
/** 对齐通用控制台规范：无状态 / 有状态 / 守护进程集 / 任务 / 定时任务 支持「使用镜像创建」 */
const IMAGE_CREATE_KINDS = new Set(['deployments', 'statefulsets', 'daemonsets', 'jobs', 'cronjobs'])

const SF: Record<string, SearchFieldOption> = {
  name: { value: 'name', label: '名称' },
  namespace: { value: 'namespace', label: '命名空间' },
  labels: { value: 'labels', label: '标签' },
  all: { value: 'all', label: '全部字段' },
  image: { value: 'image', label: '镜像' },
  status: { value: 'status', label: '状态' },
  ip: { value: 'ip', label: 'IP' },
  node: { value: 'node', label: '节点' },
  keys: { value: 'keys', label: 'Keys' },
  provisioner: { value: 'provisioner', label: '制备器' },
  reason: { value: 'reason', label: '原因' },
  object: { value: 'object', label: '对象' },
  message: { value: 'message', label: '消息' },
  type: { value: 'type', label: '类型' },
  source: { value: 'source', label: '来源' },
  roles: { value: 'roles', label: '角色' },
  version: { value: 'version', label: '版本' },
  target: { value: 'target', label: '目标' },
  podSelector: { value: 'podSelector', label: 'Pod 选择器' },
  owner: { value: 'owner', label: '所属控制器' },
  storageClass: { value: 'storageClass', label: 'StorageClass' },
  claim: { value: 'claim', label: '绑定 PVC' },
}

function searchFieldsFor(k: string): SearchFieldOption[] {
  switch (k) {
    case 'pods':
      return [SF.name, SF.namespace, SF.labels, SF.image, SF.ip, SF.node, SF.status, SF.all]
    case 'nodes':
      return [SF.name, SF.ip, SF.status, SF.roles, SF.version, SF.labels, SF.all]
    case 'events':
      return [SF.reason, SF.object, SF.message, SF.namespace, SF.type, SF.source]
    case 'configmaps':
    case 'secrets':
      return [SF.name, SF.namespace, SF.keys, SF.labels, SF.all]
    case 'storageclasses':
      return [SF.name, SF.provisioner, SF.labels, SF.all]
    case 'pvs':
      return [SF.name, SF.labels, SF.status, SF.storageClass, SF.claim, SF.all]
    case 'namespaces':
      return [SF.name, SF.labels, SF.status, SF.all]
    case 'hpas':
      return [SF.name, SF.namespace, SF.target, SF.labels, SF.all]
    case 'networkpolicies':
      return [SF.name, SF.namespace, SF.podSelector, SF.labels, SF.all]
    case 'replicasets':
      return [SF.name, SF.namespace, SF.owner, SF.image, SF.labels, SF.all]
    case 'serviceaccounts':
      return [SF.name, SF.namespace, SF.labels, SF.all]
    default:
      return [SF.name, SF.namespace, SF.labels, SF.image, SF.status, SF.all]
  }
}

interface YamlState {
  open: boolean
  kind: string
  ns?: string
  name: string
  title?: string
  readOnly?: boolean
  autoEdit?: boolean
}

const AD: CSSProperties = { padding: 0, height: 'auto', fontSize: 12 }

/** ConfigMap 列表「数据」列：展示解码后的前几项 key=value，点击打开完整数据抽屉。Secret 列表不走这里（见 SecretKeysCell）。 */
function DataPreviewCell({ row, onOpen }: { row: any; onOpen: () => void }) {
  const list: any[] = row.dataPreview || []
  if (!list.length) return <span style={{ color: '#86909c' }}>-</span>
  const more = (row.dataCount || 0) - list.length
  return (
    <div className="data-cell" onClick={onOpen} title="点击查看解码后的完整数据" role="button">
      {list.map((e) => {
        const val = e.binary ? `[二进制 ${fmtBytes(e.bytes)}]` : String(e.value ?? '').replace(/\r?\n/g, ' ⏎ ')
        return (
          <div key={e.key} className="data-cell-line mono">
            <span className="data-cell-key">{e.key}</span>
            <span className="data-cell-eq">=</span>
            <span className={e.binary ? 'data-cell-binary' : 'data-cell-val'}>{!e.binary && val === '' ? '""' : val}</span>
          </div>
        )
      })}
      {more > 0 && <div className="data-cell-more">… 共 {row.dataCount} 项</div>}
    </div>
  )
}

/** Secret 列表「数据」列：只展示 key 名称，绝不展示任何值；点击「查看数据」在抽屉里按需查看明文。 */
function SecretKeysCell({ row, onOpen }: { row: any; onOpen: () => void }) {
  const keys: string[] = row.keys || []
  if (!keys.length) return <span style={{ color: '#86909c' }}>-</span>
  const shown = keys.slice(0, 3)
  const more = keys.length - shown.length
  return (
    <div className="data-cell secret-keys-cell" onClick={onOpen} title="列表不展示 Secret 值，点击查看数据" role="button">
      {shown.map((k) => (
        <div key={k} className="data-cell-line mono">
          <span className="data-cell-key">{k}</span>
        </div>
      ))}
      {more > 0 && <div className="data-cell-more">… 共 {keys.length} 个键</div>}
    </div>
  )
}

/** Pod 列表「镜像」列：单元格省略展示，悬浮显示全部完整镜像，支持一键复制（多容器/初始化容器逐个换行）。 */
function PodImagesCell({ row }: { row: any }) {
  const imgs: string[] = [...(row.initImages || []), ...(row.images || [])].filter((x: any) => typeof x === 'string' && x)
  if (!imgs.length) return <span style={{ color: '#86909c' }}>-</span>
  const tip = (
    <div>
      {imgs.map((img, i) => (
        <div key={i} className="mono" style={{ wordBreak: 'break-all' }}>{img}</div>
      ))}
    </div>
  )
  return (
    <div className="pod-images-cell">
      <Tooltip title={tip} overlayStyle={{ maxWidth: 640 }}>
        <span className="mono pod-images-text">{imgs.join(', ')}</span>
      </Tooltip>
      <CopyButton
        text={imgs.join('\n')}
        okMsg={imgs.length > 1 ? `已复制 ${imgs.length} 个镜像` : '已复制镜像'}
        tooltip={imgs.length > 1 ? `复制全部镜像（${imgs.length} 个）` : '复制镜像'}
      />
    </div>
  )
}

const TEMPLATE_KEY: Record<string, string> = {
  deployments: 'deployment',
  services: 'service',
  configmaps: 'configmap',
  secrets: 'secret',
  ingresses: 'ingress',
  pvcs: 'pvc',
  namespaces: 'namespace',
}

const rowKey = (r: { namespace?: string; name: string }) => r.namespace ? r.namespace + '/' + r.name : r.name

export function Clusters() {
  const { kind } = useParams<{ group: string; kind: string }>()
  const [ns, setNs] = useState('')
  return <ResourceList key={kind} kind={kind} ns={ns} setNs={setNs} />
}

function ResourceList({ kind, ns, setNs }: { kind?: string; ns: string; setNs: (ns: string) => void }) {
  const { clusterId, cluster } = useClusterCtx()
  const k = (kind || 'deployments') as ResourceKind & string
  const meta = KIND_META[k] || { title: k, zh: k, desc: '', label: k }
  const clusterScoped = CLUSTER_SCOPED.has(k)
  const editable = can('k8s:operate')
  const canExec = can('k8s:exec')
  const canDelete = editable && !NO_DELETE.has(k)

  const [autoRefresh, setAutoRefresh] = useState<number>(() => {
    try {
      const raw = localStorage.getItem('opshub_auto_refresh')
      if (raw !== null && raw !== '') {
        const n = Number(raw)
        if ([0, 5, 10, 30].includes(n)) return n
      }
    } catch {
      /* ignore */
    }
    return 10
  })
  const [search, setSearch] = useState<SearchState>(() => emptySearch(searchFieldsFor(k)[0].value))
  const [selectedRowKeys, setSelectedRowKeys] = useState<any[]>([])
  const [visibleCols, setVisibleCols] = useState<string[] | null>(null)
  const [yamlCreate, setYamlCreate] = useState(false)
  const [imgCreate, setImgCreate] = useState(false)
  const [yamlState, setYamlState] = useState<YamlState>({ open: false, kind: k, name: '' })
  const [dataTarget, setDataTarget] = useState<{ ns: string; name: string } | null>(null)
  const [podDetail, setPodDetail] = useState<{ ns: string; name: string } | null>(null)
  const [deployDetail, setDeployDetail] = useState<{ ns: string; name: string } | null>(null)
  const [logTarget, setLogTarget] = useState<{ ns: string; name: string; containers: string[] } | null>(null)
  const [termTarget, setTermTarget] = useState<{ ns: string; name: string; containers: string[] } | null>(null)
  const [scaleTarget, setScaleTarget] = useState<{ kind: string; ns: string; name: string; replicas: number } | null>(null)
  const [scaleVal, setScaleVal] = useState(1)
  const [imageTarget, setImageTarget] = useState<{ kind: string; ns: string; name: string; containers: { name: string; image: string }[] } | null>(null)
  const [imgContainer, setImgContainer] = useState('')
  const [imgImage, setImgImage] = useState('')
  const [saving, setSaving] = useState(false)

  const scope = clusterScoped ? undefined : ns || undefined
  const key = [clusterId, k, scope].join('/')
  const result = useRemote(key, signal => k8sApi.list(clusterId, k, scope, signal), autoRefresh)
  const { loading, updated: lastUpdated } = result
  const rows = result.data?.items || []
  const namespaceList = useRemote(clusterScoped ? null : clusterId, signal => k8sApi.namespaces(clusterId, signal))
  const namespaces = (namespaceList.data?.items || []).map(row => row.name as string)
  const metrics = useRemote(k === 'pods' ? key : null, async signal => {
    const m = await k8sApi.metrics(clusterId, 'pods', scope, signal)
    return Object.fromEntries((m.pods || []).map((p: any) => [p.namespace + '/' + p.name, p]))
  }, autoRefresh)
  const podMetrics = metrics.error ? {} : metrics.data || {}
  const load = () => {
    void result.reload()
    if (k === 'pods') void metrics.reload()
  }

  useEffect(() => {
    if (!selectedRowKeys.length) return
    const existing = new Set(rows.map(rowKey))
    setSelectedRowKeys(keys => keys.filter(key => existing.has(key)))
  }, [result.data])

  useEffect(() => {
    try {
      const raw = localStorage.getItem('opshub_cols_' + k)
      const saved = raw ? JSON.parse(raw) : null
      setVisibleCols(Array.isArray(saved) ? saved : null)
    } catch {
      setVisibleCols(null)
    }
  }, [k])

  const filteredRows = useMemo(() => filterRows(rows, search), [rows, search])
  const fields = searchFieldsFor(k)


  const openYaml = (row: any, readOnly = false, autoEdit = false) =>
    setYamlState({
      open: true,
      kind: k,
      ns: clusterScoped ? undefined : row.namespace,
      name: row.name,
      title: `${meta.label} YAML · ${row.namespace ? row.namespace + '/' : ''}${row.name}`,
      readOnly,
      autoEdit,
    })

  const openData = (row: any) => setDataTarget({ ns: row.namespace, name: row.name })

  const confirmDelete = (row: any) => {
    Modal.confirm({
      title: `删除 ${meta.label}「${row.namespace ? row.namespace + '/' : ''}${row.name}」？`,
      content: '该操作会直接作用于真实集群且不可撤销，请确认已了解影响范围。',
      okText: '确认删除',
      okButtonProps: { danger: true },
      onOk: async () => {
        await k8sApi.remove(clusterId, k, row.namespace, row.name)
        message.success('已删除')
        load()
      },
    })
  }

  const batchDelete = () => {
    const keys = new Set(selectedRowKeys)
    const sel = filteredRows.filter(r => keys.has(rowKey(r)))
    if (!sel.length) return
    Modal.confirm({
      title: `批量删除 ${sel.length} 个 ${meta.label}？`,
      width: 540,
      content: (
        <div>
          <div style={{ marginBottom: 8 }}>将直接作用于真实集群且不可撤销，请确认以下资源都需要删除：</div>
          <div style={{ maxHeight: 180, overflow: 'auto', fontFamily: 'monospace', fontSize: 12, whiteSpace: 'pre-wrap', color: '#4e5969' }}>
            {sel
              .slice(0, 40)
              .map((r) => `${r.namespace ? r.namespace + '/' : ''}${r.name}`)
              .join('\n')}
            {sel.length > 40 ? `\n… 等共 ${sel.length} 个` : ''}
          </div>
        </div>
      ),
      okText: '确认删除',
      okButtonProps: { danger: true },
      onOk: async () => {
        let ok = 0
        let fail = 0
        let firstErr = ''
        for (const r of sel) {
          try {
            await k8sApi.remove(clusterId, k, r.namespace, r.name)
            ok++
          } catch (e: any) {
            fail++
            if (!firstErr) firstErr = e?.message || '删除失败'
          }
        }
        if (fail) message.warning(`已删除 ${ok} 个，失败 ${fail} 个${firstErr ? '：' + firstErr : ''}`)
        else message.success(`已删除 ${ok} 个`)
        setSelectedRowKeys([])
        load()
      },
    })
  }

  const confirmRestart = (row: any, kindKey: string) => {
    Modal.confirm({
      title: `滚动重启 ${row.namespace}/${row.name}？`,
      content: '将更新 Pod 模板的重启时间注解，触发滚动更新（等价于 kubectl rollout restart）。',
      onOk: async () => {
        await k8sApi.restart(clusterId, kindKey, row.namespace, row.name)
        message.success('已触发滚动重启')
        load()
      },
    })
  }

  const openImageModal = (r: any, kindKey: string) => {
    setImageTarget({ kind: kindKey, ns: r.namespace, name: r.name, containers: r.containers || [] })
    const c0 = r.containers?.[0]
    setImgContainer(c0?.name || '')
    setImgImage(c0?.image || '')
  }

  // 只读菜单项：无 k8s:operate 权限时仍可查看；终端需 k8s:exec
  const READ_ONLY_MENU = ['view', 'yaml', 'detail', 'describe', 'logs', 'events']
  const moreMenu = (items: any[]) => {
    const allowed = items.filter((i) => {
      if (i.key === 'terminal') return canExec
      return editable || READ_ONLY_MENU.includes(i.key)
    })
    if (!allowed.length) return null
    return (
      <Dropdown trigger={['click', 'hover']} menu={{ items: allowed, onClick: ({ key }) => (allowed.find((i) => i.key === key) as any)?.onClick?.() }}>
        <Button type="link" size="small" style={AD}>
          更多<MoreOutlined style={{ marginLeft: -5 }} />
        </Button>
      </Dropdown>
    )
  }

  const link = (v: string, onClick: () => void) => (
    <button type="button" className="link resource-name" title={v} onClick={onClick}>
      {v}
    </button>
  )

  const act = (label: string, onClick: () => void, danger = false) => {
    if (label === '终端') {
      if (!canExec) return null
    } else if (!editable && !['详情', '数据', '日志'].includes(label)) {
      return null
    }
    return (
      <Button type="link" size="small" danger={danger} style={AD} onClick={onClick}>
        {label}
      </Button>
    )
  }

  // ---------- 列定义 ----------
  const withNs = (cols: any[]) => (ns || clusterScoped ? cols : [{ key: 'namespace', title: '命名空间', dataIndex: 'namespace', width: 108, ellipsis: true }, ...cols])
  const ageCol = { key: 'createdAt', title: '创建时间', dataIndex: 'createdAt', width: 160, render: (v: string) => fmtTime(v) }
  const labelCol = { key: 'labels', title: '标签', width: 50, align: 'center' as const, render: (_: any, r: any) => <LabelsTag labels={r.labels} /> }
  const yamlEditMore = (r: any) => [
    { key: 'view', label: '查看 YAML', onClick: () => openYaml(r, true) },
    { key: 'del', label: '删除', danger: true, onClick: () => confirmDelete(r) },
  ]

  const buildColumns = (): any[] => {
    switch (k) {
      case 'deployments':
        return withNs([
          { key: 'name', title: '名称', dataIndex: 'name', width: 205, ellipsis: true, render: (v: string, r: any) => link(v, () => setDeployDetail({ ns: r.namespace, name: r.name })) },
          labelCol,
          { key: 'status', title: '状态', dataIndex: 'status', width: 96, render: (v: string) => <Tag color={v === 'Running' ? 'success' : v === 'Updating' ? 'processing' : 'default'}>{v}</Tag> },
          { key: 'ready', title: '副本就绪', dataIndex: 'ready', width: 86 },
          { key: 'images', title: '镜像', dataIndex: 'images', ellipsis: true, render: (v: string[]) => <span className="mono">{v?.join(', ')}</span> },
          ageCol,
          {
            key: 'ops',
            title: '操作',
            width: 190,
            render: (_: any, r: any) => (
              <Space size={8}>
                {act('详情', () => setDeployDetail({ ns: r.namespace, name: r.name }))}
                {act('编辑', () => openYaml(r, false, true))}
                {act('伸缩', () => {
                  setScaleTarget({ kind: 'deployments', ns: r.namespace, name: r.name, replicas: r.desired })
                  setScaleVal(r.desired)
                })}
                {moreMenu([
                  { key: 'view', label: '查看 YAML', onClick: () => openYaml(r, true) },
                  { key: 'image', label: '更新镜像', onClick: () => openImageModal(r, 'deployments') },
                  { key: 'restart', label: '滚动重启', onClick: () => confirmRestart(r, 'deployments') },
                  { key: 'del', label: '删除', danger: true, onClick: () => confirmDelete(r) },
                ])}
              </Space>
            ),
          },
        ])
      case 'statefulsets':
        return withNs([
          { key: 'name', title: '名称', dataIndex: 'name', width: 210, ellipsis: true, render: (v: string, r: any) => link(v, () => openYaml(r)) },
          labelCol,
          { key: 'ready', title: '副本就绪', dataIndex: 'ready', width: 90 },
          { key: 'serviceName', title: 'Headless Service', dataIndex: 'serviceName', width: 150, ellipsis: true },
          { key: 'images', title: '镜像', dataIndex: 'images', ellipsis: true, render: (v: string[]) => <span className="mono">{v?.join(', ')}</span> },
          ageCol,
          {
            key: 'ops',
            title: '操作',
            width: 176,
            render: (_: any, r: any) => (
              <Space size={8}>
                {act('编辑', () => openYaml(r, false, true))}
                {act('伸缩', () => {
                  setScaleTarget({ kind: 'statefulsets', ns: r.namespace, name: r.name, replicas: r.desired })
                  setScaleVal(r.desired)
                })}
                {moreMenu([
                  { key: 'view', label: '查看 YAML', onClick: () => openYaml(r, true) },
                  { key: 'image', label: '更新镜像', onClick: () => openImageModal(r, 'statefulsets') },
                  { key: 'restart', label: '滚动重启', onClick: () => confirmRestart(r, 'statefulsets') },
                  { key: 'del', label: '删除', danger: true, onClick: () => confirmDelete(r) },
                ])}
              </Space>
            ),
          },
        ])
      case 'daemonsets':
        return withNs([
          { key: 'name', title: '名称', dataIndex: 'name', width: 210, ellipsis: true, render: (v: string, r: any) => link(v, () => openYaml(r)) },
          labelCol,
          { key: 'ready', title: '就绪', dataIndex: 'ready', width: 96, render: (v: string) => <Tag color={v.split('/')[0] === v.split('/')[1] ? 'success' : 'processing'}>{v}</Tag> },
          { key: 'images', title: '镜像', dataIndex: 'images', ellipsis: true, render: (v: string[]) => <span className="mono">{v?.join(', ')}</span> },
          ageCol,
          {
            key: 'ops',
            title: '操作',
            width: 146,
            render: (_: any, r: any) => (
              <Space size={8}>
                {act('编辑', () => openYaml(r, false, true))}
                {moreMenu([
                  { key: 'view', label: '查看 YAML', onClick: () => openYaml(r, true) },
                  { key: 'image', label: '更新镜像', onClick: () => openImageModal(r, 'daemonsets') },
                  { key: 'restart', label: '滚动重启', onClick: () => confirmRestart(r, 'daemonsets') },
                  { key: 'del', label: '删除', danger: true, onClick: () => confirmDelete(r) },
                ])}
              </Space>
            ),
          },
        ])
      case 'replicasets':
        return withNs([
          { key: 'name', title: '名称', dataIndex: 'name', width: 200, ellipsis: true, render: (v: string, r: any) => link(v, () => openYaml(r)) },
          labelCol,
          { key: 'ready', title: '副本就绪', dataIndex: 'ready', width: 86 },
          { key: 'owner', title: '所属 Deployment', dataIndex: 'owner', width: 168, ellipsis: true },
          { key: 'images', title: '镜像', dataIndex: 'images', ellipsis: true, render: (v: string[]) => <span className="mono">{v?.join(', ')}</span> },
          ageCol,
          {
            key: 'ops',
            title: '操作',
            width: 112,
            render: (_: any, r: any) => (
              <Space size={8}>
                {act('编辑', () => openYaml(r, false, true))}
                {moreMenu(yamlEditMore(r))}
              </Space>
            ),
          },
        ])
      case 'pods':
        return withNs([
          { key: 'name', title: 'Pod 名称', dataIndex: 'name', width: 152, ellipsis: true, render: (v: string, r: any) => link(v, () => setPodDetail({ ns: r.namespace, name: r.name })) },
          labelCol,
          {
            key: 'status',
            title: '状态',
            dataIndex: 'status',
            width: 148,
            // 对齐 kubectl get pods 的 STATUS：优先展示容器真实原因（ContainerCreating / Init:0/2 / ImagePullBackOff 等），
            // 无 status 字段时回退到 Pod 阶段 phase
            render: (v: string, r: any) => {
              const st = v || r.phase || ''
              const tip = [`状态：${st}`, r.phase && r.phase !== st ? `Pod 阶段：${r.phase}` : '', r.reason && r.reason !== st ? `原因：${r.reason}` : '', `就绪 ${r.ready}`]
                .filter(Boolean)
                .join(' · ')
              return (
                <Tag
                  color={podPhaseColor(st)}
                  title={tip}
                  style={{ maxWidth: '100%', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', verticalAlign: 'bottom' }}
                >
                  {st}
                  {r.reason && r.reason !== st ? ` · ${r.reason}` : ''}
                </Tag>
              )
            },
          },
          { key: 'restarts', title: '重启', dataIndex: 'restarts', width: 48, render: (v: number) => (v > 0 ? <span style={{ color: '#fa8c16' }}>{v}</span> : v) },
          { key: 'images', title: '镜像', dataIndex: 'images', width: 240, render: (_: any, r: any) => <PodImagesCell row={r} /> },
          { key: 'node', title: '节点', dataIndex: 'node', width: 90, ellipsis: true },
          { key: 'podIP', title: 'Pod IP', dataIndex: 'podIP', width: 92, render: (v: string) => <span className="mono">{v || '-'}</span> },
          {
            key: 'usage',
            title: '资源用量',
            width: 116,
            render: (_: any, r: any) => {
              const m = podMetrics[`${r.namespace}/${r.name}`]
              if (!m) return <span style={{ color: '#86909c' }}>-</span>
              return (
                <div className="usage-cell">
                  <span className="mono">CPU {fmtMilli(m.cpuMilli)}</span>
                  <span className="mono">MEM {fmtBytes(m.memBytes)}</span>
                </div>
              )
            },
          },
          { ...ageCol, width: 150 },
          {
            key: 'ops',
            title: '操作',
            width: 166,
            render: (_: any, r: any) => (
              <Space size={8}>
                {act('详情', () => setPodDetail({ ns: r.namespace, name: r.name }))}
                {act('日志', () => setLogTarget({ ns: r.namespace, name: r.name, containers: r.containerNames || [] }))}
                {act('终端', () => setTermTarget({ ns: r.namespace, name: r.name, containers: r.containerNames || [] }))}
                {moreMenu([
                  { key: 'yaml', label: '查看 YAML', onClick: () => openYaml(r, true) },
                  { key: 'del', label: '删除 Pod', danger: true, onClick: () => confirmDelete(r) },
                ])}
              </Space>
            ),
          },
        ])
      case 'jobs':
        return withNs([
          { key: 'name', title: '名称', dataIndex: 'name', width: 210, ellipsis: true, render: (v: string, r: any) => link(v, () => openYaml(r)) },
          labelCol,
          { key: 'status', title: '状态', dataIndex: 'status', width: 90, render: (v: string) => <Tag color={v === 'Complete' ? 'success' : v === 'Failed' ? 'error' : 'processing'}>{v}</Tag> },
          { key: 'ready', title: '完成', dataIndex: 'ready', width: 76 },
          { key: 'failed', title: '失败', dataIndex: 'failed', width: 60 },
          { key: 'images', title: '镜像', dataIndex: 'images', ellipsis: true, render: (v: string[]) => <span className="mono">{v?.join(', ')}</span> },
          ageCol,
          {
            key: 'ops',
            title: '操作',
            width: 112,
            render: (_: any, r: any) => (
              <Space size={8}>
                {act('编辑', () => openYaml(r, false, true))}
                {moreMenu(yamlEditMore(r))}
              </Space>
            ),
          },
        ])
      case 'cronjobs':
        return withNs([
          { key: 'name', title: '名称', dataIndex: 'name', width: 190, ellipsis: true, render: (v: string, r: any) => link(v, () => openYaml(r)) },
          labelCol,
          { key: 'schedule', title: '调度规则', dataIndex: 'schedule', width: 122, render: (v: string) => <span className="mono">{v}</span> },
          { key: 'suspend', title: '状态', dataIndex: 'suspend', width: 82, render: (v: boolean) => (v ? <Tag color="warning">已挂起</Tag> : <Tag color="success">运行中</Tag>) },
          { key: 'active', title: '活跃 Job', dataIndex: 'active', width: 76 },
          { key: 'lastScheduleTime', title: '最近调度', dataIndex: 'lastScheduleTime', width: 148, render: (v: string) => fmtTime(v) },
          ageCol,
          {
            key: 'ops',
            title: '操作',
            width: 112,
            render: (_: any, r: any) => (
              <Space size={8}>
                {act('编辑', () => openYaml(r, false, true))}
                {moreMenu(yamlEditMore(r))}
              </Space>
            ),
          },
        ])
      case 'hpas':
        return withNs([
          { key: 'name', title: '名称', dataIndex: 'name', width: 180, ellipsis: true, render: (v: string, r: any) => link(v, () => openYaml(r)) },
          labelCol,
          { key: 'target', title: '伸缩目标', dataIndex: 'target', width: 178, ellipsis: true },
          { key: 'min', title: '最小', dataIndex: 'min', width: 58 },
          { key: 'max', title: '最大', dataIndex: 'max', width: 58 },
          { key: 'current', title: '当前', dataIndex: 'current', width: 62 },
          { key: 'desired', title: '期望', dataIndex: 'desired', width: 62 },
          ageCol,
          {
            key: 'ops',
            title: '操作',
            width: 112,
            render: (_: any, r: any) => (
              <Space size={8}>
                {act('编辑', () => openYaml(r, false, true))}
                {moreMenu(yamlEditMore(r))}
              </Space>
            ),
          },
        ])
      case 'services':
        return withNs([
          { key: 'name', title: '名称', dataIndex: 'name', width: 180, ellipsis: true, render: (v: string, r: any) => link(v, () => openYaml(r)) },
          labelCol,
          { key: 'type', title: '类型', dataIndex: 'type', width: 96, render: (v: string) => <Tag color={v === 'ClusterIP' ? 'blue' : v === 'NodePort' ? 'purple' : 'gold'}>{v}</Tag> },
          { key: 'clusterIP', title: 'ClusterIP', dataIndex: 'clusterIP', width: 118, render: (v: string) => <span className="mono">{v || '-'}</span> },
          { key: 'externalIP', title: '外部 IP', dataIndex: 'externalIP', width: 104, ellipsis: true, render: (v: string) => <span className="mono">{v || '-'}</span> },
          { key: 'ports', title: '端口', dataIndex: 'ports', width: 136, ellipsis: true, render: (v: string) => <span className="mono">{v}</span> },
          { ...ageCol, width: 156 },
          {
            key: 'ops',
            title: '操作',
            width: 112,
            render: (_: any, r: any) => (
              <Space size={8}>
                {act('编辑', () => openYaml(r, false, true))}
                {moreMenu(yamlEditMore(r))}
              </Space>
            ),
          },
        ])
      case 'ingresses':
        return withNs([
          { key: 'name', title: '名称', dataIndex: 'name', width: 175, ellipsis: true, render: (v: string, r: any) => link(v, () => openYaml(r)) },
          labelCol,
          { key: 'class', title: 'Class', dataIndex: 'class', width: 104, render: (v: string) => v || '-' },
          { key: 'hosts', title: '域名', dataIndex: 'hosts', ellipsis: true },
          { key: 'address', title: '地址', dataIndex: 'address', width: 132, ellipsis: true, render: (v: string) => <span className="mono">{v || '-'}</span> },
          { key: 'rules', title: '路径规则', dataIndex: 'rules', width: 80 },
          { ...ageCol, width: 156 },
          {
            key: 'ops',
            title: '操作',
            width: 112,
            render: (_: any, r: any) => (
              <Space size={8}>
                {act('编辑', () => openYaml(r, false, true))}
                {moreMenu(yamlEditMore(r))}
              </Space>
            ),
          },
        ])
      case 'networkpolicies':
        return withNs([
          { key: 'name', title: '名称', dataIndex: 'name', width: 180, ellipsis: true, render: (v: string, r: any) => link(v, () => openYaml(r)) },
          labelCol,
          { key: 'podSelector', title: 'Pod 选择器', dataIndex: 'podSelector', ellipsis: true, render: (v: string) => <span className="mono">{v}</span> },
          { key: 'policyTypes', title: '策略类型', dataIndex: 'policyTypes', width: 112 },
          { key: 'ingress', title: '入站规则', dataIndex: 'ingress', width: 80 },
          { key: 'egress', title: '出站规则', dataIndex: 'egress', width: 80 },
          { ...ageCol, width: 156 },
          {
            key: 'ops',
            title: '操作',
            width: 112,
            render: (_: any, r: any) => (
              <Space size={8}>
                {act('编辑', () => openYaml(r, false, true))}
                {moreMenu(yamlEditMore(r))}
              </Space>
            ),
          },
        ])
      case 'namespaces':
        return [
          { key: 'name', title: '名称', dataIndex: 'name', width: 220, ellipsis: true, render: (v: string, r: any) => link(v, () => openYaml(r)) },
          labelCol,
          { key: 'status', title: '状态', dataIndex: 'status', width: 90, render: (v: string) => <Tag color={v === 'Active' ? 'success' : 'default'}>{v}</Tag> },
          ageCol,
          {
            key: 'ops',
            title: '操作',
            width: 90,
            render: (_: any, r: any) => <Space size={8}>{act('编辑', () => openYaml(r, false, true))}</Space>,
          },
        ]
      case 'configmaps':
        return withNs([
          { key: 'name', title: '名称', dataIndex: 'name', width: 200, ellipsis: true, render: (v: string, r: any) => link(v, () => openYaml(r)) },
          labelCol,
          { key: 'dataCount', title: '条目数', dataIndex: 'dataCount', width: 72 },
          { key: 'keys', title: '数据', dataIndex: 'dataPreview', render: (_: any, r: any) => <DataPreviewCell row={r} onOpen={() => openData(r)} /> },
          ageCol,
          {
            key: 'ops',
            title: '操作',
            width: 150,
            render: (_: any, r: any) => (
              <Space size={8}>
                {act('数据', () => openData(r))}
                {act('编辑', () => openYaml(r, false, true))}
                {moreMenu(yamlEditMore(r))}
              </Space>
            ),
          },
        ])
      case 'secrets':
        return withNs([
          { key: 'name', title: '名称', dataIndex: 'name', width: 180, ellipsis: true, render: (v: string, r: any) => link(v, () => openYaml(r)) },
          labelCol,
          { key: 'type', title: '类型', dataIndex: 'type', width: 160, ellipsis: true },
          { key: 'dataCount', title: '条目数', dataIndex: 'dataCount', width: 68 },
          { key: 'keys', title: '数据', dataIndex: 'keys', render: (_: any, r: any) => <SecretKeysCell row={r} onOpen={() => openData(r)} /> },
          ageCol,
          {
            key: 'ops',
            title: '操作',
            width: 150,
            render: (_: any, r: any) => (
              <Space size={8}>
                {act('数据', () => openData(r))}
                {act('编辑', () => openYaml(r, false, true))}
                {moreMenu(yamlEditMore(r))}
              </Space>
            ),
          },
        ])
      case 'serviceaccounts':
        return withNs([
          { key: 'name', title: '名称', dataIndex: 'name', width: 200, ellipsis: true, render: (v: string, r: any) => link(v, () => openYaml(r)) },
          labelCol,
          { key: 'secretCount', title: 'Secret 数', dataIndex: 'secretCount', width: 86 },
          { key: 'imagePullSecretCount', title: '镜像拉取密钥', dataIndex: 'imagePullSecretCount', width: 112 },
          { key: 'automount', title: '自动挂载 Token', dataIndex: 'automount', width: 124, render: (v: boolean) => (v ? <Tag color="success">是</Tag> : <Tag>否</Tag>) },
          ageCol,
          {
            key: 'ops',
            title: '操作',
            width: 112,
            render: (_: any, r: any) => (
              <Space size={8}>
                {act('编辑', () => openYaml(r, false, true))}
                {moreMenu(yamlEditMore(r))}
              </Space>
            ),
          },
        ])
      case 'pvcs':
        return withNs([
          { key: 'name', title: '名称', dataIndex: 'name', width: 195, ellipsis: true, render: (v: string, r: any) => link(v, () => openYaml(r)) },
          labelCol,
          { key: 'status', title: '状态', dataIndex: 'status', width: 86, render: (v: string) => <Tag color={v === 'Bound' ? 'success' : v === 'Pending' ? 'gold' : 'default'}>{v}</Tag> },
          { key: 'capacity', title: '容量', dataIndex: 'capacity', width: 76 },
          { key: 'accessModes', title: '访问模式', dataIndex: 'accessModes', width: 128 },
          { key: 'storageClass', title: 'StorageClass', dataIndex: 'storageClass', width: 128, ellipsis: true },
          { ...ageCol, width: 156 },
          {
            key: 'ops',
            title: '操作',
            width: 112,
            render: (_: any, r: any) => (
              <Space size={8}>
                {act('编辑', () => openYaml(r, false, true))}
                {moreMenu(yamlEditMore(r))}
              </Space>
            ),
          },
        ])
      case 'pvs':
        return [
          { key: 'name', title: '名称', dataIndex: 'name', width: 180, ellipsis: true, render: (v: string, r: any) => link(v, () => openYaml(r)) },
          { key: 'labels', title: '标签', width: 48, align: 'center' as const, render: (_: any, r: any) => <LabelsTag labels={r.labels} /> },
          { key: 'status', title: '状态', dataIndex: 'status', width: 78, render: (v: string) => <Tag color={v === 'Bound' ? 'success' : v === 'Available' ? 'blue' : v === 'Released' ? 'gold' : 'default'}>{v}</Tag> },
          { key: 'capacity', title: '容量', dataIndex: 'capacity', width: 72 },
          { key: 'accessModes', title: '访问模式', dataIndex: 'accessModes', width: 112 },
          { key: 'reclaimPolicy', title: '回收策略', dataIndex: 'reclaimPolicy', width: 88 },
          { key: 'storageClass', title: 'StorageClass', dataIndex: 'storageClass', width: 118, ellipsis: true },
          { key: 'claim', title: '绑定 PVC', dataIndex: 'claim', width: 146, ellipsis: true },
          { ...ageCol, width: 152 },
          { key: 'ops', title: '操作', width: 66, render: (_: any, r: any) => <Space size={8}>{act('编辑', () => openYaml(r, false, true))}</Space> },
        ]
      case 'storageclasses':
        return [
          { key: 'name', title: '名称', dataIndex: 'name', width: 220, ellipsis: true, render: (v: string, r: any) => link(v, () => openYaml(r)) },
          { key: 'provisioner', title: '制备器', dataIndex: 'provisioner', width: 220, ellipsis: true },
          { key: 'reclaimPolicy', title: '回收策略', dataIndex: 'reclaimPolicy', width: 104 },
          { key: 'volumeBindingMode', title: '绑定模式', dataIndex: 'volumeBindingMode', width: 140 },
          { key: 'default', title: '默认', dataIndex: 'default', width: 70, render: (v: string) => (v ? <Tag color="gold">默认</Tag> : '-') },
          ageCol,
          { key: 'ops', title: '操作', width: 80, render: (_: any, r: any) => <Space size={8}>{act('编辑', () => openYaml(r, false, true))}</Space> },
        ]
      default:
        return []
    }
  }

  const columns = buildColumns()
  const shownCols = columns
    .filter(c => visibleCols === null || visibleCols.includes(c.key))
    .map(c => c.key === 'ops' ? { ...c, fixed: 'right' as const } : c)
  const tableWidth = shownCols.reduce((width, c) => width + ('width' in c && typeof c.width === 'number' ? c.width : 180), canDelete ? 36 : 0)
  const colItems = columns.map((c: any) => ({ key: c.key, title: typeof c.title === 'string' ? c.title : c.key }))
  const onColChange = (keys: string[]) => {
    setVisibleCols(keys)
    try {
      localStorage.setItem('opshub_cols_' + k, JSON.stringify(keys))
    } catch {
      /* ignore */
    }
  }

  const activeSearch = hasActiveSearch(search)

  return (
    <div>
      <div className="page-head res-page-head">
        <h2 className="page-title res-page-title">
          {meta.zh}
          {meta.title && meta.title !== meta.zh && <span className="page-kind">{meta.title}</span>}
        </h2>
        <span className="res-freshness">
          {result.data && <b>{activeSearch ? filteredRows.length + ' / ' : ''}{rows.length} 项</b>}
          {lastUpdated && <span>更新于 {lastUpdated.toLocaleTimeString('zh-CN', { hour12: false })}</span>}
        </span>
      </div>

      <div className="page-card">
        <LoadError {...result} />
        <LoadError {...namespaceList} />
        <ResourceSearch
          fields={fields}
          value={search}
          onChange={value => { setSearch(value); setSelectedRowKeys([]) }}
          placeholder={k === 'pods' ? '搜索 Pod 名称 / 镜像 / IP' : '请输入'}
          left={
            <>
              {editable && IMAGE_CREATE_KINDS.has(k) && (
                <Button type="primary" onClick={() => setImgCreate(true)}>
                  使用镜像创建
                </Button>
              )}
              {editable && <Button onClick={() => setYamlCreate(true)}>使用YAML创建资源</Button>}
              {!clusterScoped && (
                <Select
                  className="res-ns-select"
                  prefix={<span className="res-ns-label">命名空间</span>}
                  style={{ width: 200 }}
                  value={ns || undefined}
                  onChange={v => { setSelectedRowKeys([]); setNs(v || '') }}
                  allowClear
                  placeholder="全部命名空间"
                  showSearch
                  optionFilterProp="label"
                  popupClassName="res-ns-dropdown"
                  aria-label="命名空间"
                  options={namespaces.map((n) => ({ value: n, label: n }))}
                />
              )}
            </>
          }
          right={
            <Space size={8}>
              <Select
                size="small"
                className="res-refresh-select"
                style={{ width: 78 }}
                value={autoRefresh}
                onChange={(v) => {
                  const n = Number(v)
                  setAutoRefresh(n)
                  try {
                    localStorage.setItem('opshub_auto_refresh', String(n))
                  } catch {
                    /* ignore */
                  }
                }}
                aria-label="自动刷新"
                title={`自动刷新：${autoRefresh ? `每 ${autoRefresh} 秒` : '关闭'}${lastUpdated ? ` · 上次刷新 ${lastUpdated.toLocaleTimeString('zh-CN', { hour12: false })}` : ''}`}
                options={[
                  { value: 0, label: '关闭' },
                  { value: 5, label: '5 秒' },
                  { value: 10, label: '10 秒' },
                  { value: 30, label: '30 秒' },
                ]}
              />
              <ColumnSetting items={colItems} value={visibleCols || colItems.map((c) => c.key)} onChange={onColChange} />
              <Button
                icon={<ReloadOutlined />}
                loading={loading}
                onClick={() => load()}
                aria-label="刷新"
                title={lastUpdated ? `上次刷新 ${lastUpdated.toLocaleTimeString('zh-CN', { hour12: false })}` : '刷新'}
              />
            </Space>
          }
        />

        {selectedRowKeys.length > 0 && canDelete && (
          <div className="sel-bar">
            <span>
              已选择 <b>{selectedRowKeys.length}</b> 项
            </span>
            <Space size={8}>
              <Button size="small" danger onClick={batchDelete}>
                批量删除
              </Button>
              <Button size="small" type="link" onClick={() => setSelectedRowKeys([])}>
                取消选择
              </Button>
            </Space>
          </div>
        )}

        <Table
          rowKey={rowKey}
          size="small"
          loading={loading}
          dataSource={filteredRows}
          columns={shownCols as any}
          rowSelection={
            canDelete
              ? {
                  selectedRowKeys,
                  onChange: (keys) => setSelectedRowKeys(keys as any[]),
                  columnWidth: 36,
                }
              : undefined
          }
          locale={activeSearch ? { emptyText: '没有匹配搜索条件的资源，试试调整关键字或清除标签过滤' } : undefined}
          pagination={{ defaultPageSize: 20, showSizeChanger: true, showTotal: (t) => `共 ${t} 条` }}
          scroll={{ x: tableWidth }}
        />
      </div>

      {yamlState.open && (
        <YamlDrawer
          open={yamlState.open}
          onClose={() => setYamlState((s) => ({ ...s, open: false }))}
          clusterId={clusterId}
          kind={yamlState.kind}
          ns={yamlState.ns}
          name={yamlState.name}
          title={yamlState.title}
          readOnly={yamlState.readOnly}
          autoEdit={yamlState.autoEdit}
          onSaved={() => load()}
        />
      )}
      {dataTarget && (k === 'configmaps' || k === 'secrets') && (
        <DataDrawer
          open
          onClose={() => setDataTarget(null)}
          clusterId={clusterId}
          kind={k}
          ns={dataTarget.ns}
          name={dataTarget.name}
        />
      )}
      {yamlCreate && (
        <YamlCreateModal
          open={yamlCreate}
          clusterId={clusterId}
          defaultNamespace={ns || undefined}
          presetKey={TEMPLATE_KEY[k] || 'deployment'}
          title={`使用 YAML 创建 ${meta.label}`}
          onClose={() => setYamlCreate(false)}
          onCreated={() => load()}
        />
      )}
      {imgCreate && (
        <ImageCreateModal
          open={imgCreate}
          clusterId={clusterId}
          kind={k as ImageCreateKind}
          clusterVersion={cluster?.version}
          namespaces={namespaces}
          defaultNamespace={ns || undefined}
          onClose={() => setImgCreate(false)}
          onCreated={() => load()}
        />
      )}

      {podDetail && <PodDetailDrawer open onClose={() => setPodDetail(null)} clusterId={clusterId} ns={podDetail.ns} name={podDetail.name} />}
      {deployDetail && <DeploymentDetailDrawer open onClose={() => setDeployDetail(null)} clusterId={clusterId} ns={deployDetail.ns} name={deployDetail.name} />}
      {logTarget && <PodLogDrawer open onClose={() => setLogTarget(null)} clusterId={clusterId} ns={logTarget.ns} name={logTarget.name} containers={logTarget.containers} />}
      {termTarget && <Suspense fallback={null}><TerminalModal open onClose={() => setTermTarget(null)} clusterId={clusterId} ns={termTarget.ns} name={termTarget.name} containers={termTarget.containers} /></Suspense>}

      <Modal
        title={scaleTarget ? `伸缩 ${scaleTarget.ns}/${scaleTarget.name}` : '伸缩'}
        open={!!scaleTarget}
        onCancel={() => setScaleTarget(null)}
        confirmLoading={saving}
        onOk={async () => {
          if (!scaleTarget) return
          setSaving(true)
          try {
            await k8sApi.scale(clusterId, scaleTarget.kind, scaleTarget.ns, scaleTarget.name, scaleVal)
            message.success('副本数已更新')
            setScaleTarget(null)
            load()
          } finally {
            setSaving(false)
          }
        }}
      >
        <Form layout="vertical" style={{ marginTop: 12 }}>
          <Form.Item label="期望副本数" required>
            <InputNumber min={0} max={10000} value={scaleVal} onChange={(v) => setScaleVal(Number(v ?? 0))} style={{ width: 200 }} />
          </Form.Item>
        </Form>
      </Modal>

      <Modal
        title={imageTarget ? `更新镜像 ${imageTarget.ns}/${imageTarget.name}` : '更新镜像'}
        open={!!imageTarget}
        onCancel={() => setImageTarget(null)}
        confirmLoading={saving}
        onOk={async () => {
          if (!imageTarget) return
          if (!imgImage.trim()) {
            message.warning('请输入新镜像')
            return
          }
          setSaving(true)
          try {
            await k8sApi.updateImage(clusterId, imageTarget.kind, imageTarget.ns, imageTarget.name, imgContainer, imgImage.trim())
            message.success('镜像已更新，将触发滚动更新')
            setImageTarget(null)
            load()
          } finally {
            setSaving(false)
          }
        }}
      >
        <Form layout="vertical" style={{ marginTop: 12 }}>
          <Form.Item label="容器">
            <Select
              value={imgContainer}
              onChange={(c) => {
                setImgContainer(c)
                const ct = imageTarget?.containers.find((x) => x.name === c)
                if (ct) setImgImage(ct.image)
              }}
              options={(imageTarget?.containers || []).map((c) => ({ value: c.name, label: c.name }))}
            />
          </Form.Item>
          <Form.Item label="新镜像（含 tag）" required>
            <Input value={imgImage} onChange={(e) => setImgImage(e.target.value)} placeholder="例如：nginx:1.27-alpine" className="mono" />
          </Form.Item>
          <div style={{ fontSize: 12, color: '#86909c' }}>提示：更新镜像会触发工作负载滚动更新，请确认新镜像仓库可拉取。</div>
        </Form>
      </Modal>
    </div>
  )
}
