import assert from 'node:assert/strict'

export async function exerciseInbox({ page, origin, capture }) {
  const pattern = origin + '/api/v1/alert-inbox**'
  const items = ['ApiLatencyHigh', 'DiskFull'].map((name, i) => ({
    id: 2 - i, recipient: '值班同事', createdAt: '2026-12-18T06:42:21Z', readAt: null, event: 'alert',
    payload: {
      receiver: '生产值班组', status: i ? 'resolved' : 'firing', truncatedAlerts: 0,
      alerts: [{
        labels: { alertname: name, severity: 'critical', instance: 'edge-02' },
        annotations: { summary: i ? '磁盘占用已低于 85%' : '网关 P99 延迟持续 5 分钟超过 1 秒' },
        startsAt: '2026-12-18T06:35:00Z', endsAt: '2026-12-18T06:42:20Z', status: i ? 'resolved' : 'firing',
      }],
    },
  }))
  const inbox = async route => {
    const req = route.request()
    const url = new URL(req.url())
    const unread = items.filter(i => !i.readAt)
    let data = { items: url.searchParams.get('unread') === '1' ? unread : items, hasMore: false }
    if (url.pathname.endsWith('/unread')) data = { count: unread.length }
    if (url.pathname.endsWith('/read')) {
      const { id, through } = req.postDataJSON()
      assert.equal(req.method(), 'POST')
      assert.equal(id, 2)
      for (const n of items) if (n.id === id || through) n.readAt = '2026-12-18T08:00:00Z'
      data = { ok: true }
    }
    await route.fulfill({ json: { code: 0, data } })
  }
  await page.route(pattern, inbox)
  try {
    await page.goto(origin + '/alerts')
    await page.getByRole('button', { name: '我的通知' }).click()
    const drawer = page.locator('.ant-drawer:visible')
    await drawer.getByText('ApiLatencyHigh', { exact: false }).first().waitFor()
    await drawer.getByText('查看明细').first().click()
    await drawer.getByText('instance=edge-02').first().waitFor()
    await capture('alert-inbox')
    await drawer.getByRole('button', { name: '标为已读', exact: true }).first().click()
    await drawer.getByText('未读', { exact: true }).click()
    await drawer.getByText('ApiLatencyHigh', { exact: false }).first().waitFor({ state: 'hidden' })
    await drawer.getByText('全部', { exact: true }).click()
    await drawer.getByText('全部标为已读').click()
    await drawer.getByText('未读', { exact: true }).click()
    await drawer.getByText('没有未读通知').waitFor()
    assert(items.every(i => i.readAt))
  } finally { await page.unroute(pattern, inbox) }
}
