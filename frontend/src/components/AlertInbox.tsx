import { useState } from 'react'
import { Badge, Button, Drawer, Empty, Segmented, Space, Spin, Tag, Typography } from 'antd'
import { InboxOutlined, ReloadOutlined } from '@ant-design/icons'
import { inboxApi } from '../api/alertInbox'
import { useRemote } from '../hooks'
import { fmtTime } from '../utils'
import LoadError from './LoadError'
import './alert-inbox.css'

export default function AlertInbox() {
  const [open, setOpen] = useState(false)
  const [onlyUnread, setOnlyUnread] = useState(false)
  const [pages, setPages] = useState([0])
  const [busy, setBusy] = useState(false)
  const count = useRemote('unread', inboxApi.unread, 30)
  const before = pages[pages.length - 1]
  const list = useRemote(open ? String(before) + onlyUnread : null, signal => inboxApi.list(before, onlyUnread, signal))
  const items = list.data?.items || []
  const refresh = () => {
    void count.reload()
    if (before) setPages([0])
    else void list.reload()
  }
  const mark = async (id: number, through = false) => {
    setBusy(true)
    try {
      await inboxApi.read(id, through)
      await Promise.all([count.reload(), list.reload()])
    } catch { /* API 已显示失败原因 */ }
    finally { setBusy(false) }
  }
  return (
    <>
      <Badge count={count.data?.count || 0} size="small" offset={[-3, 3]}>
        <Button type="text" icon={<InboxOutlined style={{ fontSize: 19 }} />} aria-label="我的通知"
          title="我的通知" onClick={() => { setPages([0]); setOpen(true); void count.reload() }} />
      </Badge>
      <Drawer open={open} title="我的通知" width={510} onClose={() => setOpen(false)}
        extra={<Button type="text" icon={<ReloadOutlined />} onClick={refresh} loading={list.loading} aria-label="刷新通知" />}>
        <div className="inbox-actions">
          <Segmented value={onlyUnread ? 'unread' : 'all'} options={[{ label: '全部', value: 'all' }, { label: '未读', value: 'unread' }]}
            onChange={key => { setOnlyUnread(key === 'unread'); setPages([0]) }} />
          {!before && <Button type="link" disabled={!items.length || !count.data?.count} loading={busy}
            onClick={() => void mark(items[0].id, true)}>全部标为已读</Button>}
        </div>
        <LoadError {...list} />
        {list.loading && !list.data && <Spin />}
        {!list.loading && !list.error && !items.length && <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={onlyUnread ? '没有未读通知' : '暂无通知'} />}
        {items.map(({ id, createdAt, readAt, payload, recipient, event }) => {
          const primary = payload.alerts[0]
          const firing = payload.status === 'firing'
          return (
            <article className="inbox-notice" key={id}>
              <div className="inbox-meta">
                <Tag color={event === 'test' ? 'blue' : firing ? 'red' : 'green'}>{event === 'test' ? '测试' : firing ? '触发中' : '已恢复'}</Tag>
                {fmtTime(createdAt)}
                {!readAt && <Button type="link" size="small" disabled={busy} onClick={() => void mark(id)}>标为已读</Button>}
              </div>
              <h4>{!readAt && <Badge status="processing" />} {primary.labels.alertname || '告警通知'}</h4>
              <div>{primary.annotations.summary || primary.annotations.description || primary.labels.instance}</div>
              <Typography.Text type="secondary">
                {payload.receiver === recipient ? recipient : payload.receiver + ' → ' + recipient} · {payload.alerts.length + payload.truncatedAlerts} 条告警
              </Typography.Text>
              <details>
                <summary>查看明细</summary>
                {payload.alerts.map((a, index) => (
                  <section key={index}>
                    <strong>{a.labels.alertname} · {a.status === 'firing' ? '触发' : '恢复'}</strong>
                    <div>{fmtTime(a.status === 'firing' ? a.startsAt : a.endsAt)}</div>
                    <div>{Object.entries(a.labels).map(([k, v]) => <Tag key={k}>{k}={v}</Tag>)}</div>
                    {Object.entries(a.annotations).map(([k, v]) => <div key={k}>{k} · {v}</div>)}
                  </section>
                ))}
                {!!payload.truncatedAlerts && <div>另有 {payload.truncatedAlerts} 条未展示</div>}
              </details>
            </article>
          )
        })}
        <Space>
          {!!before && <Button onClick={() => setPages(pages.slice(0, -1))}>上一页</Button>}
          {list.data?.hasMore && <Button onClick={() => setPages([...pages, items[items.length - 1].id])}>下一页</Button>}
        </Space>
      </Drawer>
    </>
  )
}
