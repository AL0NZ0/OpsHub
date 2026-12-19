import { useState } from 'react'
import { Button, Drawer, Table, Tag } from 'antd'
import { HistoryOutlined } from '@ant-design/icons'
import type { Diagnosis, DiagIssue } from '../../api/types'
import { fmtTime } from '../../utils'
import { SeverityTag } from './IssueDrawer'

function problemKey(row: DiagIssue) {
  return JSON.stringify([row.resource, row.objectUID, row.container, row.severity, row.message])
}

function problems(report: Diagnosis) {
  return new Map(report.items.filter(row => row.severity !== 'info').map(row => [problemKey(row), row]))
}

function complete(report: Diagnosis) {
  return report.checks?.some(check => check.scanned > 0) && !report.skipped?.length && report.summary.total === report.items.length
}

// A missing finding can also mean the object was deleted or replaced.
export default function DiagnosisChanges({ previous, current }: { previous: Diagnosis; current: Diagnosis }) {
  const [open, setOpen] = useState(false)
  if (previous === current || previous.namespace !== current.namespace || !complete(previous) || !complete(current)) return null
  const before = problems(previous)
  const after = problems(current)
  const added = Array.from(after.values()).filter(row => !before.has(problemKey(row)))
  const missing = Array.from(before.values()).filter(row => !after.has(problemKey(row)))
  const ongoing = after.size - added.length
  const changes = [...added, ...missing]
  return (
    <div className="diag-diff">
      <HistoryOutlined /> 与上次巡检相比
      <strong>新增 {added.length} 项</strong>
      <span>持续 {ongoing} 项</span>
      <span>本次未见 {missing.length} 项</span>
      {!!changes.length && <Button type="link" onClick={() => setOpen(true)}>查看变化</Button>}
      <Drawer open={open} destroyOnHidden width={600} title="巡检变化" onClose={() => setOpen(false)}>
        <div className="diag-coverage">
          <strong>{fmtTime(previous.generatedAt)} → {fmtTime(current.generatedAt)}</strong>
          <p>仅对比两次完整巡检的严重和警告项。对象删除、重建或故障表现变化都可能使原问题消失，仍需核实是否恢复。</p>
          <Table size="small" dataSource={changes} rowKey={problemKey} pagination={{ defaultPageSize: 10, hideOnSinglePage: true }}
            columns={[
              { title: '变化', width: 88, render: (_, row) => after.has(problemKey(row)) ? <Tag color="blue">新增</Tag> : <Tag>本次未见</Tag> },
              { title: '资源与异常', render: (_, row) => <>
                <div className="diag-name"><SeverityTag level={row.severity} />{row.message}</div>
                <div className="diag-meta">{row.resource}{row.container && ` · ${row.container}`}</div>
                {row.objectUID && <div className="diag-meta">UID {row.objectUID}</div>}
                <div className="diag-meta">{row.evidence}</div>
              </> },
            ]} />
        </div>
      </Drawer>
    </div>
  )
}
