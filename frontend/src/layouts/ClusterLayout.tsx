import { Suspense, useEffect, useState } from 'react'
import { Link, Outlet, useLocation, useNavigate, useParams } from 'react-router-dom'
import { Button, Drawer, Empty, Grid, Input, Menu, Popover, Result, Spin, Tag } from 'antd'
import {
  ApartmentOutlined,
  CloudServerOutlined,
  MenuOutlined,
  DashboardOutlined,
  DeploymentUnitOutlined,
  DownOutlined,
  GlobalOutlined,
  HddOutlined,
  NotificationOutlined,
  SafetyCertificateOutlined,
  SearchOutlined,
  SettingOutlined,
} from '@ant-design/icons'
import Header from './Header'
import { clusterApi } from '../api'
import type { Cluster } from '../api/types'
import { useRemote } from '../hooks'
import { PageLoader } from '../App'
import LoadError from '../components/LoadError'
import { canAccessCluster, useSession } from '../auth'

const sections = [
  { key: 'overview', icon: <DashboardOutlined />, label: '集群概览', alias: '' },
  { key: 'nodes', icon: <CloudServerOutlined />, label: '节点管理', alias: 'no' },
  { key: 'events', icon: <NotificationOutlined />, label: '事件中心', alias: 'ev' },
  { key: 'diagnose', icon: <SafetyCertificateOutlined />, label: '巡检诊断', alias: '' },
  { key: 'topology', icon: <ApartmentOutlined />, label: '服务拓扑', alias: '' },
]
const groups = [
  { key: 'workloads', icon: <DeploymentUnitOutlined />, label: '工作负载' },
  { key: 'network', icon: <GlobalOutlined />, label: '网络' },
  { key: 'config', icon: <SettingOutlined />, label: '配置' },
  { key: 'storage', icon: <HddOutlined />, label: '存储' },
]

// 菜单、搜索和路由共用资源定义，支持 kubectl 常用缩写。
const kinds: Record<string, { label: string; group: string; kind: string; alias?: string }> = {
  deployments: { label: '无状态', group: 'workloads', kind: 'Deployment', alias: 'deploy' },
  statefulsets: { label: '有状态', group: 'workloads', kind: 'StatefulSet', alias: 'sts' },
  daemonsets: { label: '守护进程集', group: 'workloads', kind: 'DaemonSet', alias: 'ds' },
  replicasets: { label: '副本集', group: 'workloads', kind: 'ReplicaSet', alias: 'rs' },
  pods: { label: '容器组', group: 'workloads', kind: 'Pod', alias: 'po' },
  jobs: { label: '任务', group: 'workloads', kind: 'Job' },
  cronjobs: { label: '定时任务', group: 'workloads', kind: 'CronJob', alias: 'cj' },
  hpas: { label: '弹性伸缩', group: 'workloads', kind: 'HorizontalPodAutoscaler', alias: 'hpa' },
  custom: { label: '自定义资源', group: 'workloads', kind: 'CustomResourceDefinition', alias: 'crd' },
  services: { label: '服务', group: 'network', kind: 'Service', alias: 'svc' },
  ingresses: { label: '路由', group: 'network', kind: 'Ingress', alias: 'ing' },
  networkpolicies: { label: '网络策略', group: 'network', kind: 'NetworkPolicy', alias: 'netpol' },
  namespaces: { label: '命名空间', group: 'config', kind: 'Namespace', alias: 'ns' },
  configmaps: { label: '配置项', group: 'config', kind: 'ConfigMap', alias: 'cm' },
  secrets: { label: '保密字典', group: 'config', kind: 'Secret' },
  serviceaccounts: { label: '服务账号', group: 'config', kind: 'ServiceAccount', alias: 'sa' },
  pvcs: { label: '存储声明', group: 'storage', kind: 'PersistentVolumeClaim', alias: 'pvc' },
  pvs: { label: '存储卷', group: 'storage', kind: 'PersistentVolume', alias: 'pv' },
  storageclasses: { label: '存储类', group: 'storage', kind: 'StorageClass', alias: 'sc' },
}

function ClusterSwitcher({ current, path }: { current: Cluster; path: string }) {
  const [open, setOpen] = useState(false)
  const [keyword, setKeyword] = useState('')
  const result = useRemote(open ? 'switch' : null, clusterApi.list)
  const query = keyword.trim().toLowerCase()
  const matches = result.data?.filter(c => canAccessCluster(c.id) &&
    [c.name, c.note, c.currentContext].some(s => s?.toLowerCase().includes(query)))
  function toggle(value: boolean) {
    setOpen(value)
    if (!value) setKeyword('')
  }
  return (
    <Popover trigger="click" placement="bottom" open={open} onOpenChange={toggle} destroyOnHidden
      content={<div className="cluster-switcher">
        <Input prefix={<SearchOutlined />} placeholder="名称、备注或 Context" aria-label="查找其他集群"
          autoFocus allowClear value={keyword} onChange={e => setKeyword(e.target.value)} />
        <LoadError {...result} />
        {result.loading && <Spin size="small" />}
        {matches && !matches.length && <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="没有匹配的集群" />}
        <div className="cluster-choices">
          {matches?.map(c => (
            <Link key={c.id} to={'/clusters/' + c.id + path} onClick={() => toggle(false)}
              aria-current={c.id === current.id ? 'page' : undefined}>
              <span>{c.name}</span>
              <span className="cluster-state" data-status={c.status}>
                <i className="signal" />{c.status === 'online' ? '运行中' : c.status === 'offline' ? '离线' : '未知'}
              </span>
            </Link>
          ))}
        </div>
      </div>}>
      <button type="button" className="cluster-switch" aria-label={'切换集群，当前为 ' + current.name}
        title={current.name} aria-expanded={open}>
        <span className="oh-cluster-name">{current.name}</span><DownOutlined />
      </button>
    </Popover>
  )
}

function ClusterMenu({ id, selected, close }: { id: string; selected: string; close: () => void }) {
  const nav = useNavigate()
  const [keyword, setKeyword] = useState('')
  const [expanded, setExpanded] = useState(['workloads'])
  const query = keyword.trim().toLowerCase()
  const activeGroup = kinds[selected]?.group
  useEffect(() => {
    if (activeGroup) setExpanded(prev => prev.includes(activeGroup) ? prev : [...prev, activeGroup])
  }, [activeGroup, selected])

  const links = sections.filter(item => item.label.includes(query) || item.key.includes(query) || item.alias === query)
  const folders = groups.map(g => ({
    ...g,
    children: Object.entries(kinds).filter(([key, item]) => item.group === g.key &&
      (g.label.includes(query) || g.key.includes(query) || item.label.includes(query) ||
        item.alias === query || key.includes(query) || item.kind.toLowerCase().includes(query)))
      .map(([key, item]) => ({
        key, label: <span title={item.kind}>{item.label}<small>{item.alias && item.kind.length > 12 ? item.alias.toUpperCase() : item.kind}</small></span>,
      })),
  })).filter(group => group.children.length)
  const items = [...links, ...folders]
  const choose = (key: string) => {
    close()
    setKeyword('')
    const group = kinds[key]?.group
    nav('/clusters/' + id + '/' + (group ? group + '/' : '') + key)
  }
  return (
    <nav className="cluster-menu" aria-label="集群资源">
      <div className="cluster-menu-search">
        <Input prefix={<SearchOutlined />} placeholder="搜索菜单或资源" aria-label="搜索集群菜单" value={keyword}
          allowClear onChange={e => setKeyword(e.target.value)}
          onPressEnter={e => {
            if (!query || e.nativeEvent.isComposing) return
            const exact = Object.keys(kinds).find(key => kinds[key].alias === query || kinds[key].kind.toLowerCase() === query)
            const first = exact || links[0]?.key || folders[0]?.children[0]?.key
            if (first) choose(first)
          }} />
      </div>
      {items.length ? <Menu mode="inline" inlineIndent={16} selectedKeys={[selected]} items={items}
        openKeys={query ? folders.map(g => g.key) : expanded} onOpenChange={setExpanded}
        onClick={({ key }) => choose(key)} style={{ borderInlineEnd: 'none' }} />
        : <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="未找到菜单" />}
    </nav>
  )
}

export default function ClusterLayout() {
  const { id = '' } = useParams()
  const nav = useNavigate()
  const loc = useLocation()
  const session = useSession()
  const allowed = canAccessCluster(id)
  const result = useRemote(allowed ? id : null, signal => clusterApi.get(id, signal))
  const cluster = result.data
  const [open, setOpen] = useState(false)
  const compact = !Grid.useBreakpoint().lg

  // 切换集群沿用资源类型，清除命名空间、详情参数等原集群上下文。
  const path = loc.pathname.replace('/clusters/' + id, '').replace(/\/$/, '') || '/overview'
  const selected = path.split('/').pop() || 'overview'
  const menu = <ClusterMenu id={id} selected={selected} close={() => setOpen(false)} />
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
        {cluster ? <>
          <ClusterSwitcher key={id} current={cluster} path={path} />
          <span className="oh-cluster-status">
            <Tag color={cluster.status === 'online' ? 'success' : cluster.status === 'offline' ? 'error' : 'default'}>
              {cluster.status === 'online' ? '运行中' : cluster.status === 'offline' ? '离线' : '未知'}
            </Tag>
          </span>
        </> : <span className="oh-cluster-name">集群工作台</span>}
      </Header>
      <div className="workspace">
        {compact ? (
          <Drawer placement="left" width={280} title={cluster?.name} open={open} onClose={() => setOpen(false)} styles={{ body: { padding: 8 } }}>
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
