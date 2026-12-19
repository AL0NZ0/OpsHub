import { Link } from 'react-router-dom'
import { Button, Descriptions, Progress, Spin } from 'antd'
import { ApartmentOutlined, AppstoreOutlined, ArrowRightOutlined, CloudServerOutlined, GlobalOutlined, ReloadOutlined } from '@ant-design/icons'
import { k8sApi } from '../../api'
import { useClusterCtx, useRemote } from '../../hooks'
import { fmtBytes, fmtMilli, fmtTime } from '../../utils'
import LoadError from '../../components/LoadError'

function Allocation({ name, request, capacity, format }: {
  name: string; request: number; capacity: number; format: (value: number) => string
}) {
  const percent = capacity > 0 ? Math.round(request / capacity * 1000) / 10 : null
  const color = percent === null ? '#8896a9' : percent >= 85 ? '#dc4444' : percent >= 60 ? '#d88710' : '#276de5'
  return (
    <div className="allocation">
      <div><b>{name}</b><strong style={{ color }}>{percent === null ? '暂无容量' : percent + '%'}</strong></div>
      <Progress percent={Math.min(percent || 0, 100)} strokeColor={color} showInfo={false} size={['100%', 9]} />
      <div>
        <span>{format(request)} / {format(capacity)}</span>
        {percent !== null && <span>{request > capacity ? '超出 ' : '剩余 '}{format(Math.abs(capacity - request))}</span>}
      </div>
    </div>
  )
}

export default function Overview() {
  const { cluster, clusterId } = useClusterCtx()
  const result = useRemote(clusterId, signal => k8sApi.overview(clusterId, signal))
  const { data, loading, reload } = result
  if (!data) return loading ? <div className="page-loading"><Spin /></div> : <LoadError {...result} />

  const unknown = data.podUnknown ?? Math.max(0, data.podTotal - data.podRunning - data.podPending - data.podFailed - data.podSucceeded)
  const phases = [
    { label: 'Running', count: data.podRunning, color: '#11a67d' },
    { label: 'Pending', count: data.podPending, color: '#f2ad39' },
    { label: 'Failed', count: data.podFailed, color: '#e45959' },
    { label: 'Succeeded', count: data.podSucceeded, color: '#4383ed' },
    { label: 'Unknown', count: unknown, color: '#919fb5' },
  ]
  let end = 0
  const segments = phases.map(({ count, color }) => {
    const start = end
    end += 100 * count / (data.podTotal || 1)
    return color + ' ' + start + '% ' + end + '%'
  })
  const cards = [
    { label: '就绪节点', value: data.nodeReady, total: data.nodeTotal, icon: <CloudServerOutlined />, path: 'nodes', tone: 'blue' },
    { label: '运行中 Pod', value: data.podRunning, total: data.podTotal, icon: <AppstoreOutlined />, path: 'workloads/pods', tone: 'green' },
    { label: '无状态 Deployment', value: data.deploymentCount, icon: <ApartmentOutlined />, path: 'workloads/deployments', tone: 'violet' },
    { label: '服务 Service', value: data.serviceCount, icon: <GlobalOutlined />, path: 'network/services', tone: 'cyan' },
  ]
  const base = '/clusters/' + clusterId + '/'
  const allocatable = data.cpuAllocatableMilli !== undefined && data.memAllocatableBytes !== undefined

  return (
    <div className="overview">
      <div className="page-head">
        <div>
          <h2 className="page-title">集群概览</h2>
          <div className="page-desc">Kubernetes {data.version || cluster.version} · {data.namespaceCount} 个命名空间</div>
        </div>
        <div className="toolbar">
          <span className="updated">更新于 {result.updated?.toLocaleTimeString('zh-CN', { hour12: false })}</span>
          <Button icon={<ReloadOutlined />} onClick={reload} loading={loading}>刷新</Button>
        </div>
      </div>
      <LoadError {...result} />
      <div className="stat-grid">
        {cards.map(c => (
          <Link to={base + c.path} key={c.path} className="stat-card">
            <div className="stat-label"><span className={'metric-icon ' + c.tone}>{c.icon}</span>{c.label}<ArrowRightOutlined /></div>
            <div className="stat-value">{c.value.toLocaleString()}{c.total !== undefined && <small> / {c.total.toLocaleString()}</small>}</div>
          </Link>
        ))}
      </div>
      <div className="overview-panels">
        <section className="panel">
          <div className="panel-title">资源分配率<span>Requests / {allocatable ? '可分配容量' : '总容量'}</span></div>
          <Allocation name="CPU" request={data.cpuRequestMilli} capacity={data.cpuAllocatableMilli ?? data.cpuCapacityMilli} format={fmtMilli} />
          <Allocation name="内存" request={data.memRequestBytes} capacity={data.memAllocatableBytes ?? data.memCapacityBytes} format={fmtBytes} />
        </section>
        <section className="panel">
          <div className="panel-title">Pod 状态分布<Link to={base + 'workloads/pods'}>查看容器组 <ArrowRightOutlined /></Link></div>
          <div className="phase-content">
            <div className="phase-ring" style={{ background: data.podTotal ? 'conic-gradient(' + segments.join(',') + ')' : '#eef2f8' }}>
              <div><b>{data.podTotal.toLocaleString()}</b>Pod 总数</div>
            </div>
            <div className="phase-legend">
              {phases.map(p => <div key={p.label}><i className="signal" style={{ background: p.color }} />{p.label}<b>{p.count.toLocaleString()}</b></div>)}
            </div>
          </div>
        </section>
      </div>
      <section className="panel">
        <div className="panel-title">集群信息<Link to={base + 'diagnose'}>巡检诊断 <ArrowRightOutlined /></Link></div>
        <Descriptions size="small" column={{ xs: 1, sm: 1, md: 2, lg: 2, xl: 2, xxl: 2 }} items={[
          { key: 'name', label: '集群名称', children: cluster.name },
          { key: 'server', label: 'API Server', children: <span className="mono">{data.server}</span> },
          { key: 'ctx', label: '当前 Context', children: cluster.currentContext || '–' },
          { key: 'fp', label: '配置指纹', children: <span className="mono">{cluster.kubeconfigFp}</span> },
          { key: 'seen', label: '最近在线时间', children: fmtTime(cluster.lastSeenAt) },
          { key: 'metrics', label: '实时指标', children: data.hasMetrics ? 'metrics-server 可用' : '暂时不可用' },
          { key: 'note', label: '备注', children: cluster.note || '–' },
        ]} />
      </section>
    </div>
  )
}
