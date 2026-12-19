import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'

export async function exerciseAlertRouting({ origin, page, data, capture }) {
  const users = [{ id: 'u1', username: 'oncall' }, { id: 'u2', username: 'platform' }]
  const config = {
    route: { receiver: '默认值班', group_by: ['alertname', 'cluster'], group_wait: '30s', group_interval: '5m', repeat_interval: '4h',
      routes: [{ matchers: ['team="platform"'], receiver: '平台组长' }] },
    receivers: [
      { name: '默认值班', webhook_configs: [{ url: 'secret://fixture' }] },
      { name: '平台组长', user_id: 'u2' },
    ],
  }
  let saved = { version: 2, enabled: false, config, users }
  const people = ['值班同事', '平台组长']
  const matches = [{ receiver: '生产值班组', recipients: people, groupBy: [], groupWait: '30s', groupInterval: '5m', repeatInterval: '4h' }]
  const yaml = 'route:\n  receiver: quiet\nreceivers:\n  - name: quiet\n'
  const exported = 'route:\n  receiver: 默认值班\nreceivers:\n  - name: 默认值班\n    webhook_configs:\n      - url: secret://fixture\n'
  const requests = []
  const api = origin + '/api/v1/alert-routing'
  const fixture = async route => {
    const req = route.request()
    const path = req.url().slice(api.length)
    const body = req.postDataJSON()
    requests.push({ path, method: req.method(), body })
    const ok = payload => route.fulfill({ json: { code: 0, data: payload } })
    if (path === '/preview') return ok({ matches, recipients: people })
    if (path === '/export') return ok({ yaml: exported })
    if (path === '/parse') {
      if (body.yaml !== yaml) return route.fulfill({ status: 400, json: { code: 400, message: '策略 YAML 格式错误' } })
      return ok({ route: { receiver: 'quiet' }, receivers: [{ name: 'quiet' }] })
    }
    if (path === '/test') return ok({ recipients: people })
    if (req.method() === 'PUT') saved = { ...body, version: body.version + 1, users }
    return ok(saved)
  }
  const routeUrl = api + '**'
  const permissions = data['/auth/me'].permissions
  const viewport = page.viewportSize()
  const workbench = page.locator('.ar-workbench')
  const modal = page.locator('.ant-modal:visible')
  const drawer = page.locator('.ar-drawer .ant-drawer-content:visible')
  const choose = async (selector, option) => {
    await selector.locator('.ant-select-selector').click()
    await page.locator('.ant-select-dropdown:visible .ant-select-item-option').filter({ hasText: option }).first().click()
  }
  const tab = page.getByRole('tab', { name: '发送策略' })
  await page.route(routeUrl, fixture)
  try {
    await page.goto(origin + '/alerts')
    await tab.click()
    await workbench.getByLabel('编辑通知对象 默认值班').click()
    await modal.getByText('地址已加密保存').waitFor()
    await modal.getByLabel('恢复时通知').last().click()
    await modal.getByText('应用到草稿').click()
    await workbench.getByText('添加个人').click()
    await modal.getByLabel('名称').fill('值班同事')
    await choose(modal, 'oncall')
    await modal.getByText('应用到草稿').click()
    await workbench.getByText('建组').click()
    await modal.getByLabel('名称').fill('生产值班组')
    await choose(modal, people[0])
    await page.locator('.ant-select-dropdown:visible .ant-select-item-option').filter({ hasText: people[1] }).click()
    await modal.locator('.ant-modal-title').click()
    await capture('alert-routing-group')
    await modal.getByText('应用到草稿').click()
    await workbench.locator('.ar-root').getByText('子路由').click()
    await drawer.getByText('添加条件').click()
    await drawer.getByLabel('匹配标签').fill('severity')
    await drawer.getByLabel('匹配值').fill('critical')
    await choose(drawer.locator('.ant-form-item').filter({ hasText: '通知对象' }).last(), '生产值班组')
    await choose(drawer.locator('.ant-form-item').filter({ hasText: '合并方式' }).last(), '合并为一组')
    await capture('alert-route-editor')
    await drawer.getByText('应用到草稿').click()
    await workbench.getByLabel('上移路由 2').click()
    await workbench.getByText('模拟发送').click()
    await drawer.getByText('预览结果').click()
    await drawer.getByText('预计通知 2 人').waitFor()
    const preview = requests.find(r => r.path === '/preview').body
    assert.deepEqual(preview.config.route.routes[0].matchers, ['severity="critical"'])
    assert.deepEqual(preview.config.route.routes[0].group_by, [])
    assert.equal(preview.status, 'firing')
    assert.equal(preview.labels.severity, 'critical')
    assert.deepEqual(preview.config.receivers[0].webhook_configs, [{ url: 'secret://fixture', send_resolved: false }])
    assert.deepEqual(preview.config.receivers.at(-1).members, people)
    assert.equal(preview.config.receivers.at(-2).user_id, 'u1')
    assert.equal(requests.filter(r => r.method === 'PUT' || r.path === '/test').length, 0)
    await capture('alert-route-preview')
    await drawer.locator('.ant-drawer-close').click()
    await workbench.getByLabel('启用发送策略').click()
    await workbench.getByText('保存策略').click()
    await modal.getByText('确认应用').click()
    await workbench.getByText(/当前按路由发送/).waitFor()
    const commit = requests.find(r => r.method === 'PUT').body
    assert.equal(commit.version, 2)
    assert.equal(commit.enabled, true)
    assert.deepEqual(commit.config, preview.config)
    assert(!('users' in commit))
    await page.mouse.move(1, 1)
    await page.locator('.ant-message-notice').first().waitFor({ state: 'hidden' })
    await capture('alert-routing')
    await page.setViewportSize({ width: 390, height: 844 })
    await capture('alert-routing-390')
    await page.setViewportSize(viewport)
    await workbench.getByLabel('更多操作 生产值班组').click()
    await page.getByText('测试发送', { exact: true }).click()
    assert(!requests.some(r => r.path === '/test'))
    await modal.getByText('确认发送').click()
    await page.getByText(/已提交 2 人/).waitFor()
    assert.deepEqual(requests.find(r => r.path === '/test').body, { receiver: '生产值班组', version: 3 })
    await workbench.getByLabel('启用发送策略').click()
    await workbench.getByText('保存策略').click()
    await modal.getByText(/原转发目标将恢复/).waitFor()
    await modal.locator('.ant-modal-confirm-btns button').first().click()
    await workbench.getByLabel('启用发送策略').click()
    await workbench.getByLabel('编辑通知对象 平台组长').click()
    await modal.getByLabel('名称').fill('平台负责人')
    await modal.getByText('应用到草稿').click()
    await workbench.locator('.ar-target').filter({ hasText: '平台负责人' }).waitFor()
    await workbench.getByText('值班同事、平台负责人', { exact: true }).waitFor()
    await workbench.getByText('YAML 导入 / 导出').click()
    const download = page.waitForEvent('download')
    await drawer.getByText('下载 YAML').click()
    assert.equal(await readFile(await (await download).path(), 'utf8'), exported)
    await drawer.getByLabel('发送策略 YAML').fill('invalid:')
    await drawer.getByText('校验配置').click()
    await drawer.getByText('策略 YAML 格式错误').waitFor()
    await drawer.locator('input[type="file"]').setInputFiles({ name: 'alertmanager.yaml', mimeType: 'text/yaml', buffer: Buffer.from(yaml) })
    await drawer.getByText('校验配置').click()
    await drawer.getByText('应用到草稿', { exact: true }).click()
    await page.getByText('替换草稿', { exact: true }).click()
    await workbench.locator('.ar-root').getByText(/quiet/).waitFor()
    assert.equal(requests.filter(r => r.method === 'PUT').length, 1)
    await workbench.getByText('放弃修改').click()
    await modal.locator('.ant-btn-primary').click()
    await workbench.locator('.ar-root').getByText(/默认值班/).waitFor()
    data['/auth/me'].permissions = ['alerts:view']
    const before = requests.length
    await page.goto(origin + '/alerts')
    await page.getByRole('tab', { name: /告警列表/ }).waitFor()
    assert.equal(await tab.count(), 0)
    assert.equal(requests.length, before)
  } finally {
    await page.unroute(routeUrl, fixture)
    data['/auth/me'].permissions = permissions
    await page.setViewportSize(viewport)
  }
}
