import { Suspense, useState } from 'react'
import { Link, Outlet, useLocation, useNavigate, useParams } from 'react-router-dom'
import { Button, Drawer, Grid, Menu, Result, Tag } from 'antd'
import {
  ApartmentOutlined,
  CloudServerOutlined,
  MenuOutlined,
  DashboardOutlined,
  DeploymentUnitOutlined,
  GlobalOutlined,
  HddOutlined,
  NotificationOutlined,
  SafetyCertificateOutlined,
  SettingOutlined,
} from '@ant-design/icons'
import Header from './Header'
import { clusterApi } from '../api'
import { useRemote } from '../hooks'
import { PageLoader } from '../App'
import LoadError from '../components/LoadError'
import { useSession } from '../auth'

// 侧边菜单使用通用控制台中文名称；hover 的 title 保留对应 K8s 资源英文名
const menuLabel = (zh: string, en: string) => <span title={en}>{zh}</span>

export const CLUSTER_KINDS: Record<string, { label: string; group: string }> = {
  deployments: { label: '无状态', group: 'workloads' },
  statefulsets: { label: '有状态', group: 'workloads' },
  daemonsets: { label: '守护进程集', group: 'workloads' },
  replicasets: { label: '副本集', group: 'workloads' },
  pods: { label: '容器组', group: 'workloads' },
  jobs: { label: '任务', group: 'workloads' },
  cronjobs: { label: '定时任务', group: 'workloads' },
  hpas: { label: '弹性伸缩', group: 'workloads' },
  custom: { label: '自定义资源', group: 'workloads' },
  services: { label: '服务', group: 'network' },
  ingresses: { label: '路由', group: 'network' },
  networkpolicies: { label: '网络策略', group: 'network' },
  namespaces: { label: '命名空间', group: 'config' },
  configmaps: { label: '配置项', group: 'config' },
  secrets: { label: '保密字典', group: 'config' },
  serviceaccounts: { label: '服务账号', group: 'config' },
  pvcs: { label: '存储声明', group: 'storage' },
  pvs: { label: '存储卷', group: 'storage' },
  storageclasses: { label: '存储类', group: 'storage' },
}

export default function ClusterLayout() {
  const { id = '' } = useParams()
  const nav = useNavigate()
  const loc = useLocation()
  const session = useSession()
  const allowed = !!session && (session.clusterScope !== 'selected' || session.clusterIds.includes(id))
  const result = useRemote(allowed ? id : null, signal => clusterApi.get(id, signal))
  const cluster = result.data
  const [open, setOpen] = useState(false)
  const compact = !Grid.useBreakpoint().lg

  // 根据当前路径推导选中菜单（含分组路径）
  const rel = loc.pathname.replace(`/clusters/${id}`, '') || '/overview'
  const selected = (() => {
    const m = rel.match(/^\/(workloads|network|config|storage)\/([^/]+)/)
    if (m) return m[2]
    return rel.replace(/^\//, '') || 'overview'
  })()

  const items = [
    { key: 'overview', icon: <DashboardOutlined />, label: '集群概览' },
    { key: 'nodes', icon: <CloudServerOutlined />, label: '节点管理' },
    { key: 'diagnose', icon: <SafetyCertificateOutlined />, label: '巡检诊断' },
    { key: 'topology', icon: <ApartmentOutlined />, label: '服务拓扑' },
    {
      key: 'g-workloads',
      icon: <DeploymentUnitOutlined />,
      label: '工作负载',
      children: [
        { key: 'deployments', label: menuLabel('无状态', 'Deployment（无状态工作负载）') },
        { key: 'statefulsets', label: menuLabel('有状态', 'StatefulSet（有状态工作负载）') },
        { key: 'daemonsets', label: menuLabel('守护进程集', 'DaemonSet') },
        { key: 'replicasets', label: menuLabel('副本集', 'ReplicaSet') },
        { key: 'pods', label: menuLabel('容器组', 'Pod') },
        { key: 'jobs', label: menuLabel('任务', 'Job') },
        { key: 'cronjobs', label: menuLabel('定时任务', 'CronJob') },
        { key: 'hpas', label: menuLabel('弹性伸缩', 'HorizontalPodAutoscaler（HPA 自动伸缩）') },
        { key: 'custom', label: menuLabel('自定义资源', 'CustomResourceDefinition（CRD）') },
      ],
    },
    {
      key: 'g-network',
      icon: <GlobalOutlined />,
      label: '网络',
      children: [
        { key: 'services', label: menuLabel('服务', 'Service') },
        { key: 'ingresses', label: menuLabel('路由', 'Ingress') },
        { key: 'networkpolicies', label: menuLabel('网络策略', 'NetworkPolicy') },
      ],
    },
    {
      key: 'g-config',
      icon: <SettingOutlined />,
      label: '配置',
      children: [
        { key: 'namespaces', label: menuLabel('命名空间', 'Namespace') },
        { key: 'configmaps', label: menuLabel('配置项', 'ConfigMap') },
        { key: 'secrets', label: menuLabel('保密字典', 'Secret') },
        { key: 'serviceaccounts', label: menuLabel('服务账号', 'ServiceAccount') },
      ],
    },
    {
      key: 'g-storage',
      icon: <HddOutlined />,
      label: '存储',
      children: [
        { key: 'pvcs', label: menuLabel('存储声明', 'PersistentVolumeClaim（PVC）') },
        { key: 'pvs', label: menuLabel('存储卷', 'PersistentVolume（PV）') },
        { key: 'storageclasses', label: menuLabel('存储类', 'StorageClass') },
      ],
    },
    { key: 'events', icon: <NotificationOutlined />, label: '事件中心' },
  ]

  const onMenu = ({ key }: { key: string }) => {
    setOpen(false)
    if (key === 'overview' || key === 'nodes' || key === 'diagnose' || key === 'topology' || key === 'events') {
      nav(`/clusters/${id}/${key}`)
      return
    }
    const g = CLUSTER_KINDS[key]?.group
    if (g) nav(`/clusters/${id}/${g}/${key}`)
  }

  const menu = (
    <Menu
      mode="inline"
      selectedKeys={[selected]}
      defaultOpenKeys={['g-workloads', 'g-network', 'g-config', 'g-storage']}
      items={items}
      onClick={onMenu}
      style={{ borderInlineEnd: 'none' }}
    />
  )
  if (session && !allowed) {
    return (
      <div>
        <Header>
          <Link className="oh-nav-item oh-crumb-link" to="/">集群管理</Link>
          <span className="oh-breadcrumb-sep">/</span>
          <span className="oh-cluster-name">无权访问</span>
        </Header>
        <div className="page-forbidden" role="alert">
          <Result
            status="403"
            title="无权访问该集群"
            subTitle="该集群不在当前角色的集群范围内，请联系管理员调整权限或集群范围。"
            extra={<Button type="primary" onClick={() => nav('/', { replace: true })}>返回集群管理</Button>}
          />
        </div>
      </div>
    )
  }
  return (
    <div>
      <Header>
        {compact && <Button type="text" aria-label="打开集群菜单" icon={<MenuOutlined />} onClick={() => setOpen(true)} />}
        <Link className="oh-nav-item oh-crumb-link" to="/">集群管理</Link>
        <span className="oh-breadcrumb-sep">/</span>
        <span className="oh-cluster-name" title={cluster?.name}>{cluster?.name || '集群工作台'}</span>
        {cluster && (
          <span className="oh-cluster-status">
            <Tag color={cluster.status === 'online' ? 'success' : cluster.status === 'offline' ? 'error' : 'default'}>
              {cluster.status === 'online' ? '运行中' : cluster.status === 'offline' ? '离线' : '未知'}
            </Tag>
          </span>
        )}
      </Header>
      <div className="workspace">
        {compact ? (
          <Drawer placement="left" width={260} title={cluster?.name} open={open} onClose={() => setOpen(false)} styles={{ body: { padding: 8 } }}>
            {menu}
          </Drawer>
        ) : <aside className="workspace-side">{menu}</aside>}
        <main className="workspace-main">
          <LoadError {...result} />
          {result.loading ? <PageLoader /> : cluster && (
            <Suspense fallback={<PageLoader />}>
              <Outlet key={id} context={{ cluster, clusterId: id }} />
            </Suspense>
          )}
        </main>
      </div>
    </div>
  )
}
