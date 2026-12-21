import assert from 'node:assert/strict'

// 告警列表默认不显示被静默的告警，开关打开后全部显示。
// 这条行为由后端按 showSilenced 参数控制，前端只负责传参和展示隐藏条数，
// 所以这里断言的重点是「开关切换后请求参数变了」和「界面上的条数/标记对得上」。
export async function exerciseAlertSilencedFilter({ page, origin, capture }) {
  const pattern = origin + '/api/v1/alerts**'
  const mk = (id, title, silenced) => ({
    id, source: 'prometheus', status: 'firing', severity: 'warning',
    title, summary: title + ' 的摘要', receivedCount: 1,
    startsAt: '2026-12-18T06:00:00Z', lastSeenAt: '2026-12-18T06:30:00Z',
    labels: { alertname: title, severity: 'warning' }, annotations: {},
    ...(silenced ? { silence: { id: 's-' + id, comment: '机房割接', endsAt: '2026-12-18T12:00:00Z', permanent: false } } : {}),
  })
  const all = [
    mk('1', 'NodeDiskFull', false),
    mk('2', 'PodCrashLoop', true),
    mk('3', 'CpuHigh', true),
  ]
  // 记录每次列表请求带的 showSilenced 参数，用来证明开关真的透传到了后端。
  const calls = []

  const handler = async route => {
    const url = new URL(route.request().url())
    if (url.pathname.endsWith('/stats')) {
      return route.fulfill({ json: { code: 0, data: { total: 3, firing: 3, resolved: 0 } } })
    }
    const showSilenced = url.searchParams.get('showSilenced')
    calls.push(showSilenced)
    const visible = showSilenced ? all : all.filter(a => !a.silence)
    return route.fulfill({ json: { code: 0, data: {
      items: visible, total: visible.length, limit: 20, offset: 0,
      hiddenSilenced: showSilenced ? 0 : all.filter(a => a.silence).length,
    } } })
  }
  await page.route(pattern, handler)
  try {
    await page.goto(origin + '/alerts')
    const list = page.locator('.ant-table-row')
    await list.first().waitFor()

    // 默认只看到未静默的那条，被静默的两条不出现。
    assert.equal(await list.count(), 1, '默认应只显示未静默的告警')
    // 摘要列也含标题文字，按行定位避免 strict mode 命中多个元素。
    await list.filter({ hasText: 'NodeDiskFull' }).waitFor()
    assert.equal(await list.filter({ hasText: 'PodCrashLoop' }).count(), 0, '被静默的告警默认不该出现')
    // 隐藏条数要告诉用户，否则会以为告警丢了。
    await page.getByText('显示已静默（隐藏 2 条）').waitFor()
    await capture('alert-silenced-hidden')

    // 打开开关：三条全出来，被静默的带「已静默」标记。
    const toggle = page.getByRole('switch', { name: '显示已静默的告警' })
    await toggle.click()
    await list.filter({ hasText: 'PodCrashLoop' }).waitFor()
    assert.equal(await list.count(), 3, '打开开关后应显示全部告警')
    const silencedRow = list.filter({ hasText: 'PodCrashLoop' })
    await silencedRow.getByText('已静默').waitFor()
    // 打开后不再显示隐藏条数。
    await page.getByText('显示已静默', { exact: true }).waitFor()
    assert.equal(await page.getByText(/隐藏 \d+ 条/).count(), 0, '显示已静默后不该再报隐藏数')
    await capture('alert-silenced-shown')

    // 参数确实透传了：关着时没带 showSilenced，打开后带 1。
    assert.ok(calls.includes(null) || calls.some(c => c === null || c === undefined || c === ''), '默认请求不该带 showSilenced')
    assert.ok(calls.includes('1'), '打开开关后请求应带 showSilenced=1')

    // 关回去要恢复只显示 1 条，并且分页回到第一页（页面切换时传参正确即可）。
    await toggle.click()
    await list.filter({ hasText: 'PodCrashLoop' }).waitFor({ state: 'hidden' })
    // 切换筛选条件会先卸载旧行。等新请求的结果与计数出现后再断言，避免把加载中读成空列表。
    await list.filter({ hasText: 'NodeDiskFull' }).waitFor()
    await page.getByText('显示已静默（隐藏 2 条）').waitFor()
    assert.equal(calls.at(-1), null)
    assert.equal(await list.count(), 1, '关掉开关后应恢复隐藏')
  } finally {
    await page.unroute(pattern, handler)
  }
}
