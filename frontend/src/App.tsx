import { Component, Suspense, type ReactNode } from 'react'
import { Button, Result, Spin } from 'antd'
import { Navigate, Route, Routes, useNavigate } from 'react-router-dom'
import { tokenStore } from './api/client'
import { firstAllowedPath, getSession, loadSession, useSession, useSessionError } from './auth'
import { lazyWithRetry as lazy, isChunkError } from './lazyWithRetry'
const MainLayout = lazy(() => import('./layouts/MainLayout'))
const ClusterLayout = lazy(() => import('./layouts/ClusterLayout'))
const Login = lazy(() => import('./pages/Login'))
const Ansible = lazy(() => import('./pages/ansible'))
const Clusters = lazy(() => import('./pages/Clusters'))
const Alerts = lazy(() => import('./pages/Alerts'))
const DataSources = lazy(() => import('./pages/DataSources'))
const Query = lazy(() => import('./pages/Query'))
const Overview = lazy(() => import('./pages/cluster/Overview'))
const Nodes = lazy(() => import('./pages/cluster/Nodes'))
const Events = lazy(() => import('./pages/cluster/Events'))
const Dashboards = lazy(() => import('./pages/Dashboards'))
const DashboardView = lazy(() => import('./pages/DashboardView'))
const Diagnose = lazy(() => import('./pages/cluster/Diagnose'))
const Topology = lazy(() => import('./pages/cluster/Topology'))
const CustomResources = lazy(() => import('./pages/cluster/CustomResources'))
const WorkloadRoutes = lazy(() => import('./pages/cluster/ResourcePages').then(m => ({ default: m.Clusters })))
const Admin = lazy(() => import('./pages/admin'))
const Audit = lazy(() => import('./pages/Audit'))

export function PageLoader() {
  return <div className="page-loading" role="status" aria-label="页面加载中"><Spin /></div>
}

function SessionPending() {
  const error = useSessionError()
  if (!error) return <PageLoader />
  return (
    <div role="alert">
      <Result status="warning" title="无法加载登录信息" subTitle={error}
        extra={<Button type="primary" onClick={() => void loadSession(true)}>重试</Button>} />
    </div>
  )
}

class PageBoundary extends Component<{children: ReactNode}> {
  state: { failed: boolean; error: unknown } = { failed: false, error: null }
  static getDerivedStateFromError(error: unknown) { return { failed: true, error } }
  render() {
    if (!this.state.failed) return this.props.children
    // chunk 加载失败（发布后旧页面点新路由）是运维常态，文案要说清怎么恢复；
    // 其余渲染错误如实显示，否则用户只能看到一个笼统的「请刷新」，
    // 而刷新往往并不能解决问题，报错信息却在刷新中丢了。
    const chunk = isChunkError(this.state.error)
    const detail = this.state.error instanceof Error ? this.state.error.message : ''
    return (
      <Result
        status="error"
        title={chunk ? '页面资源已更新' : '页面无法显示'}
        subTitle={chunk
          ? '平台已发布新版本，当前页面引用的是旧资源。刷新一次即可继续使用。'
          : '页面渲染时出错。刷新后仍然出现请把下面的信息反馈给管理员。'}
        extra={<Button type="primary" onClick={() => window.location.reload()}>刷新页面</Button>}
      >
        {!chunk && detail && <pre className="mono" style={{ maxHeight: 200, overflow: 'auto', whiteSpace: 'pre-wrap' }}>{detail}</pre>}
      </Result>
    )
  }
}

export function Forbidden({ perm, message }: { perm?: string; message?: string }) {
  const nav = useNavigate()
  const s = getSession()
  const first = firstAllowedPath(s)
  return (
    <div className="page-forbidden" role="alert">
      <Result
        status="403"
        title="无权访问"
        subTitle={message || (perm ? `当前账号角色没有访问该页面的权限（需要权限：${perm}），请联系管理员调整。` : '当前账号角色没有访问该页面的权限，请联系管理员调整。')}
        extra={first !== '/no-access'
          ? <Button type="primary" onClick={() => nav(first, { replace: true })}>前往可访问页面</Button>
          : <Button onClick={() => { tokenStore.clear(); nav('/login', { replace: true }) }}>重新登录</Button>}
      />
    </div>
  )
}

/** 路由权限守门：未登录跳登录页，会话未加载时显示加载态，无权限显示 403。 */
function Guard({ perm, children }: { perm: string; children: ReactNode }) {
  const s = useSession()
  if (!tokenStore.get()) return <Navigate to="/login" replace />
  if (!s) return <SessionPending />
  if (!s.permissions.includes(perm)) return <Forbidden perm={perm} />
  return <>{children}</>
}

function RequireAuth({ children }: { children: ReactNode }) {
  if (!tokenStore.get()) return <Navigate to="/login" replace />
  return <>{children}</>
}

function HomeRoute() {
  const s = useSession()
  if (!tokenStore.get()) return <Navigate to="/login" replace />
  if (!s) return <SessionPending />
  if (!s.permissions.includes('clusters:view')) {
    const first = firstAllowedPath(s)
    if (first !== '/') return <Navigate to={first} replace />
    return <Forbidden />
  }
  return <Clusters />
}

export default function App() {
  return (
    <PageBoundary>
      <Suspense fallback={<PageLoader />}>
        <Routes>
          <Route path="/login" element={<Login />} />
          <Route
            path="/"
            element={
              <RequireAuth>
                <MainLayout />
              </RequireAuth>
            }
          >
            <Route index element={<HomeRoute />} />
            <Route path="ansible/:section?" element={<Guard perm="ansible:view"><Ansible /></Guard>} />
            <Route path="alerts" element={<Guard perm="alerts:view"><Alerts /></Guard>} />
            <Route path="dashboards" element={<Guard perm="dashboards:view"><Dashboards /></Guard>} />
            <Route path="dashboards/:id" element={<Guard perm="dashboards:view"><DashboardView /></Guard>} />
            <Route path="datasources" element={<Guard perm="datasources:view"><DataSources /></Guard>} />
            <Route path="query" element={<Guard perm="query:view"><Query /></Guard>} />
            <Route path="admin" element={<Guard perm="users:manage"><Admin /></Guard>} />
            <Route path="audit" element={<Guard perm="audit:view"><Audit /></Guard>} />
            <Route path="no-access" element={<Forbidden />} />
          </Route>
          <Route
            path="/clusters/:id"
            element={
              <Guard perm="k8s:view">
                <ClusterLayout />
              </Guard>
            }
          >
            <Route index element={<Navigate to="overview" replace />} />
            <Route path="overview" element={<Overview />} />
            <Route path="nodes" element={<Nodes />} />
            <Route path="events" element={<Events />} />
            <Route path="diagnose" element={<Diagnose />} />
            <Route path="topology" element={<Topology />} />
            <Route path="workloads/custom" element={<CustomResources />} />
            <Route path=":group/:kind" element={<WorkloadRoutes />} />
          </Route>
          <Route path="*" element={<Navigate to="/" replace />} />
        </Routes>
      </Suspense>
    </PageBoundary>
  )
}
