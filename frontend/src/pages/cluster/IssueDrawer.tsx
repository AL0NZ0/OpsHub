import { useState } from 'react'
import { Button, Drawer, Tag } from 'antd'
import { Link } from 'react-router-dom'
import { ClockCircleOutlined, ExportOutlined, FileSearchOutlined, ReadOutlined } from '@ant-design/icons'
import type { DiagIssue } from '../../api/types'
import CopyButton from '../../components/CopyButton'
import { NodeDetailDrawer, PodDetailDrawer, DeploymentDetailDrawer } from '../../components/DetailDrawers'
import PodLogDrawer from '../../components/PodLogDrawer'
import YamlDrawer from '../../components/YamlDrawer'
import { fmtTime } from '../../utils'

const labels = {
  critical: { color: 'error', text: '严重' },
  warning: { color: 'warning', text: '警告' },
  info: { color: 'processing', text: '提示' },
}
const yamlKinds: Record<string, string> = {
  StatefulSet: 'statefulsets', DaemonSet: 'daemonsets', Job: 'jobs', PVC: 'pvcs', PV: 'pvs',
}

export function SeverityTag({ level }: { level: DiagIssue['severity'] }) {
  return <Tag color={labels[level].color}>{labels[level].text}</Tag>
}

function eventLink(clusterId: string, row: DiagIssue) {
  const kind = row.kind === 'PV' ? 'PersistentVolume' : row.kind === 'PVC' ? 'PersistentVolumeClaim' : row.kind
  const params = new URLSearchParams({ type: 'Warning', object: `${kind}/${row.name}` })
  if (row.namespace) params.set('namespace', row.namespace)
  if (row.objectUID) params.set('objectUID', row.objectUID)
  return `/clusters/${clusterId}/events?${params}`
}

interface Props {
  issue: DiagIssue
  clusterId: string
  incomplete: boolean
  onClose: () => void
}

export default function IssueDrawer({ issue, clusterId, incomplete, onClose }: Props) {
  const [view, setView] = useState<'resource' | 'logs' | 'node'>()
  const { namespace: ns, name, kind, container, node, events } = issue
  const props = { open: true, onClose: () => setView(undefined), clusterId, name }
  const current = issue.category !== 'Event'
  const yamlKind = yamlKinds[kind]
  const canInspect = current && (kind === 'Node' || kind === 'Pod' || kind === 'Deployment' || !!yamlKind)
  return (
    <Drawer title="诊断详情" width={540} open onClose={onClose}>
      <div className="diag-issue">
        <div className="diag-title"><SeverityTag level={issue.severity} />{issue.message}</div>
        <div className="diag-ref">{issue.resource}<CopyButton text={issue.resource} /></div>
        {issue.objectUID && <div className="diag-meta">UID {issue.objectUID}</div>}
        {(node || container) && <div className="diag-meta">
          {node && <>所在节点 <Button type="link" size="small" onClick={() => setView('node')}>{node}</Button></>}
          {container && <> 容器 {container}</>}
        </div>}
        <h4>诊断证据</h4>
        <div className="diag-evidence">{issue.evidence || issue.message}</div>
        <h4>处理建议</h4>
        <p>{issue.suggestion}</p>
        <h4>关联事件 <span>近 1 小时 · 最多 3 条 Warning</span></h4>
        {!!events?.length && <div className="diag-events">{events.map((event, index) =>
          <div key={index}>
            <div><strong>{event.reason}</strong><span>累计 {event.count} 次</span></div>
            <div className="diag-meta"><ClockCircleOutlined /> {fmtTime(event.lastSeen)} {event.source && ` · ${event.source}`}</div>
          </div>
        )}</div>}
        {incomplete ? <p className="diag-warn">事件读取不完整，请核对检查范围。</p>
          : !events?.length && <p className="diag-meta">近 1 小时未关联到该对象的 Warning。</p>}
        <div className="diag-links">
          {canInspect && <Button icon={<FileSearchOutlined />} onClick={() => setView('resource')}>
            {yamlKind ? '查看 YAML' : '资源详情'}
          </Button>}
          {current && kind === 'Pod' && container &&
            <Button icon={<ReadOutlined />} onClick={() => setView('logs')}>容器日志</Button>}
          {name && <Link to={eventLink(clusterId, issue)} target="_blank" rel="noopener noreferrer">事件中心 <ExportOutlined /></Link>}
        </div>
        {canInspect && <p className="diag-meta">资源详情和日志按名称读取实时数据，资源可能已更新。</p>}
      </div>
      {view === 'resource' && kind === 'Node' && <NodeDetailDrawer {...props} />}
      {view === 'resource' && kind === 'Pod' && ns && <PodDetailDrawer {...props} ns={ns} />}
      {view === 'resource' && kind === 'Deployment' && ns && <DeploymentDetailDrawer {...props} ns={ns} />}
      {view === 'resource' && yamlKind && <YamlDrawer {...props} kind={yamlKind} ns={ns} readOnly />}
      {view === 'node' && node && <NodeDetailDrawer {...props} name={node} />}
      {view === 'logs' && ns && container && <PodLogDrawer {...props} ns={ns} containers={[container]} />}
    </Drawer>
  )
}
