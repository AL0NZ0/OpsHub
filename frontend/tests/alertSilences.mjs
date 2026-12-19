import assert from 'node:assert/strict'

// 静默列表的三条数据分别覆盖「生效中 / 待生效 / 已结束」，
// 界面必须能一眼区分，否则用户会以为过期的静默还在生效。
export async function exerciseAlertSilences({ page, origin, data, capture }) {
  const path = origin + '/api/v1/alert-silences'
  const now = Date.now()
  const iso = ms => new Date(ms).toISOString()
  const items = [
    {
      id: 's-active', matchers: ['alertname="DiskFull"', 'severity="critical"'],
      startsAt: iso(now - 3600e3), endsAt: iso(now + 45 * 60e3),
      comment: '周末机房割接', createdBy: 'admin', createdAt: iso(now - 3600e3),
    },
    {
      id: 's-pending', matchers: ['cluster=~"prod-.*"'],
      startsAt: iso(now + 3600e3), endsAt: iso(now + 7200e3),
      comment: '计划内重启', createdBy: 'admin', createdAt: iso(now - 60e3),
    },
    {
      id: 's-perm', matchers: ['alertname="ForEver"'], permanent: true,
      startsAt: iso(now - 3600e3), endsAt: iso(now + 9000 * 24 * 3600e3),
      comment: '长期屏蔽测试噪音', createdBy: 'admin', createdAt: iso(now - 3600e3),
    },
    {
      id: 's-expired', matchers: ['alertname="OldOne"'],
      startsAt: iso(now - 7200e3), endsAt: iso(now - 3600e3),
      comment: '上个月演练', createdBy: 'admin', createdAt: iso(now - 7200e3),
    },
  ]
  const permissions = data['/auth/me'].permissions
  const viewport = page.viewportSize()
  const created = []

  await page.route(path + '**', async route => {
    const req = route.request()
    const send = body => route.fulfill({ json: { code: 0, data: body } })
    if (req.method() === 'POST') {
      const body = req.postDataJSON()
      created.push(body)
      const start = body.startsAt || new Date().toISOString()
      // 永久静默既没有 minutes 也没有 endsAt，要单独兜一个远期哨兵，
      // 否则 Date.now() + undefined 得到 NaN，toISOString 会直接抛。
      const end = body.permanent
        ? new Date(Date.now() + 3000 * 365 * 24 * 3600e3).toISOString()
        : body.endsAt || new Date(Date.now() + body.minutes * 60e3).toISOString()
      return send({ id: 's-new', matchers: body.matchers, startsAt: start, endsAt: end, comment: body.comment,
        permanent: body.permanent === true, createdBy: 'admin', createdAt: start })
    }
    if (req.method() === 'DELETE') {
      const id = new URL(req.url()).pathname.split('/').pop()
      const at = items.findIndex(v => v.id === id)
      if (at < 0) return route.fulfill({ status: 404, json: { code: 404, message: '资源不存在' } })
      items.splice(at, 1)
      return send({ ok: true })
    }
    return send({ items, active: items.filter(v => new Date(v.startsAt) <= new Date() && new Date() < new Date(v.endsAt)).length,
      now: new Date().toISOString() })
  })

  try {
    await page.goto(origin + '/alerts')
    await page.getByRole('tab', { name: '静默' }).click()
    const list = page.locator('.psilence')
    await list.locator('.psilence-item').first().waitFor()

    // 「生效中」筛选默认隐藏已结束的，剩两条。
    // 生效中的有三条：普通生效、待生效、永久。
    assert.equal(await list.locator('.psilence-item').count(), 3)
    await list.getByRole('button', { name: /生\s*效\s*中/ }).waitFor()
    await list.getByText('周末机房割接').waitFor()
    await list.getByText('计划内重启').waitFor()
    await list.getByText('待生效').waitFor()
    // 剩余时长要用人话显示，而不是绝对时间。
    assert.match(await list.locator('.psilence-left').first().innerText(), /剩 \d+ 分钟/)
    // 匹配条件按原样展示，用户能核对范围。
    await list.getByText('alertname="DiskFull"').waitFor()
    // 永久静默不能显示 9999 年那个哨兵结束时间，也不能显示倒计时。
    const perm = list.locator('.psilence-item').filter({ hasText: '长期屏蔽测试噪音' })
    await perm.getByText('永久', { exact: true }).waitFor()
    await perm.getByText('长期有效').waitFor()
    await perm.getByText('永久有效').waitFor()
    assert.equal(await perm.getByText(/9999/).count(), 0)
    await capture('alert-silences')

    // 「全部」里能看到已结束那条，并且它的结束按钮是禁用的。
    await list.getByRole('button', { name: /全\s*部/ }).click()
    await list.locator('.psilence-item').nth(3).waitFor()
    await list.getByText('上个月演练').waitFor()
    const expired = list.locator('.psilence-item').filter({ hasText: '上个月演练' })
    await expired.getByText('已结束').first().waitFor()
    assert.equal(await expired.getByRole('button', { name: /已结束/ }).isDisabled(), true)

    // 结束一条静默要有二次确认，避免误点。
    await list.locator('.psilence-item').filter({ hasText: '计划内重启' }).getByRole('button', { name: /结\s*束/ }).first().click()
    await page.getByText('立即恢复通知。静默期间错过的通知不会补发，之后的新告警会正常发送。').waitFor()
    await page.locator('.ant-modal-confirm .ant-btn-primary').click()
    // 提示消息挂在页面顶层而不是列表里；而且按钮文案也叫「静默已结束」，
    // 所以必须限定在 .ant-message 范围内，否则会匹配到那个按钮上。
    await page.locator('.ant-message-notice').getByText('静默已结束').waitFor()
    await list.getByText('计划内重启').waitFor({ state: 'detached' })
    assert.equal(items.length, 3)

    // 新建：默认按分钟静默，并写入匹配条件与原因。
    // 弹窗是一次次 destroy 重建的，locator 必须在每次打开后重新求值，
    // 否则绑在上一轮的 DOM 节点上，重开后会一直等不到「可见且稳定」。
    const modal = () => page.locator('.ant-modal').filter({ hasText: '新建静默' })
    await list.getByText('新建静默').click()
    await modal().getByLabel('匹配条件 1').fill('alertname="HighCPU"')
    await modal().getByRole('button', { name: '1 小时' }).click()
    await modal().getByLabel('静默原因').fill('压测期间')
    await modal().getByRole('button', { name: '开始静默' }).click()
    await page.locator('.ant-message-notice').getByText('静默已创建，命中的告警不再发送通知').waitFor()
    assert.equal(created.length, 1)
    assert.deepEqual(created[0].matchers, ['alertname="HighCPU"'])
    assert.equal(created[0].minutes, 60)
    assert.equal(created[0].comment, '压测期间')
    assert.equal(created[0].startsAt, undefined, '按分钟静默不应传显式起止时间')

    // 永久静默：不传时长也不传结束时间，让后端统一填远期哨兵。
    // 上一条成功的提示还在做进出动画，会顶得弹窗位置不稳，等它消失再开新弹窗。
    await page.locator('.ant-message-notice').first().waitFor({ state: 'hidden' })
    await list.getByText('新建静默').click()
    await modal().getByLabel('匹配条件 1').fill('alertname="Noisy"')
    // Radio.Button 真正的 input 是 opacity:0 的隐藏元素，Playwright 永远等不到它可见，
    // 要点在外层 label 上才会触发 antd 的切换。
    await modal().locator('label.ant-radio-button-wrapper').filter({ hasText: '永久' }).click()
    await modal().getByText('永久静默不会自动失效').waitFor()
    await modal().getByLabel('静默原因').fill('长期屏蔽噪音')
    await modal().getByRole('button', { name: '开始静默' }).click()
    await page.locator('.ant-message-notice').getByText('静默已创建').waitFor()
    assert.equal(created.length, 2)
    assert.equal(created[1].permanent, true)
    assert.equal(created[1].minutes, undefined, '永久静默不应传时长')
    assert.equal(created[1].endsAt, undefined, '永久静默不应传结束时间')

    // 服务端已经会拒掉没有条件的静默，前端先拦一次避免白跑一趟。
    await list.getByText('新建静默').click()
    await modal().getByLabel('匹配条件 1').fill('   ')
    await modal().getByLabel('静默原因').fill('空条件')
    await modal().getByRole('button', { name: '开始静默' }).click()
    await page.getByText('请至少填写一个匹配条件').waitFor()
    assert.equal(created.length, 2)
    // 全是「不等于」的条件会拦下几乎所有告警，界面上要当场提醒。
    await modal().getByLabel('匹配条件 1').fill('severity!="info"')
    await modal().getByText('所有条件都是「不等于」，这条静默会拦下几乎所有告警，请确认范围。').waitFor()
    await modal().locator('.ant-modal-close').click()

    // 只读账号能看到列表但没有新建/结束入口。
    data['/auth/me'].permissions = ['alerts:view']
    await page.goto(origin + '/alerts')
    await page.getByRole('tab', { name: '静默' }).click()
    await list.locator('.psilence-item').first().waitFor()
    assert.equal(await list.getByText('新建静默').count(), 0)
    assert.equal(await list.getByRole('button', { name: /结\s*束/ }).count(), 0)

    // 从告警列表一键静默：必须把后端下发的全部标签带出来（不同环境标签集不同，
    // 只带四五个通用键会让用户拿到一组匹配不到东西的条件），
    // 但十几条铺开会顶掉时长和原因，所以要默认折叠、可展开。
    data['/auth/me'].permissions = permissions
    await page.route(origin + '/api/v1/alerts/a1**', route => route.fulfill({ json: { code: 0, data: {
      ...data['/alerts/a1'],
      silenceHints: [
        'alertname="Deployment可用副本不足"', 'severity="warning"', 'k8s_cluster="prod-online01"',
        'namespace="app-online01"', 'deployment="data-platform-deploy"',
        'pod="web-0"', 'instance="192.0.2.43:8443"',
      ],
    } } }))
    await page.goto(origin + '/alerts')
    // 详情入口是标题按钮，不是整行点击。
    await page.locator('.ant-table-row .resource-name').first().click()
    await page.getByRole('button', { name: '静默此告警' }).click()
    // 告警详情本身也是一个 Modal，必须按标题精确定位静默弹窗，否则会量到详情上的行数。
    const prefilled = page.locator('.ant-modal').filter({ hasText: '新建静默' })
    await prefilled.getByLabel('匹配条件 1').waitFor()
    // 预填条件来自详情接口的 silenceHints，等它回来再断言。
    let first = ''
    for (let i = 0; i < 40; i++) {
      first = await prefilled.getByLabel('匹配条件 1').inputValue()
      if (first) break
      await new Promise(r => setTimeout(r, 100))
    }
    assert.equal(first, 'alertname="Deployment可用副本不足"')
    // 默认只露 3 条，其余折起来。
    assert.equal(await prefilled.locator('.psilence-matcher-row').count(), 3)
    await prefilled.getByText('展开其余 4 个条件').click()
    assert.equal(await prefilled.locator('.psilence-matcher-row').count(), 7)
    // k8s 集群维度用的是 k8s_cluster，不能只带 cluster。
    assert.equal(await prefilled.getByLabel('匹配条件 3').inputValue(), 'k8s_cluster="prod-online01"')
    assert.equal(await prefilled.getByLabel('匹配条件 5').inputValue(), 'deployment="data-platform-deploy"')
    await prefilled.locator('.ant-modal-close').click()
    await page.unroute(origin + '/api/v1/alerts/a1**')
  } finally {
    data['/auth/me'].permissions = permissions
    await page.setViewportSize(viewport)
    await page.unroute(path + '**')
  }
}