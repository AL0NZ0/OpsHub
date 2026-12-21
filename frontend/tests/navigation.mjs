import assert from 'node:assert/strict'

async function exerciseSession(page, origin, capture) {
  await page.route('**/api/v1/auth/me', route => route.fulfill({
    status: 503, json: { code: 503, message: '登录服务暂不可用' },
  }), { times: 1 })
  await page.goto(origin + '/clusters/1/nodes')
  await page.getByText('无法加载登录信息').waitFor()
  assert(await page.evaluate(() => !!localStorage.getItem('opshub_token')))
  await capture('session-retry')
  await page.getByRole('button', { name: /重\s*试/ }).click()
  await page.locator('.workspace-main .ant-table-row').first().waitFor()

  // 用同源独立页触发真正的 storage 事件，不加载其他资源。
  const other = await page.context().newPage()
  try {
    await other.route('**/*', route => route.fulfill({ contentType: 'text/html', body: '<title>fixture</title>' }))
    await other.goto(origin + '/mock-tab')
    const reloaded = page.waitForRequest(req => req.url() === origin + '/api/v1/auth/me')
    await other.evaluate(() => localStorage.setItem('opshub_token', 'mock-replacement'))
    assert.equal((await reloaded).headers().authorization, 'Bearer mock-replacement')
    await page.locator('.cluster-card').first().waitFor()
    await other.evaluate(() => localStorage.removeItem('opshub_token'))
    await page.waitForURL(origin + '/login')
    await page.locator('#password').fill('Example-5678')
    await page.locator('button[type=submit]').click()
    await page.locator('.cluster-card').first().waitFor()
  } finally {
    await other.close()
  }
}

export async function exerciseNavigation({ page, origin, data, capture }) {
  const original = { ...data['/auth/me'] }
  const clusters = data['/clusters']
  const viewport = page.viewportSize()
  const catalog = []
  const trackCatalog = req => {
    const path = new URL(req.url()).pathname
    if (/\/(ansible\/(hosts|playbooks)|credentials)$/.test(path)) catalog.push(path)
  }
  const home = async () => {
    await page.goto(origin + '/')
    await page.locator('.cluster-card').first().waitFor()
  }
  const cards = page.locator('.cluster-card')
  page.on('request', trackCatalog)
  try {
    await exerciseSession(page, origin, capture)
    await home()
    await page.getByLabel('搜索集群', { exact: true }).fill('华东 v1.30')
    assert.equal(await cards.count(), 1)
    await page.getByText('清除筛选', { exact: true }).click()
    await page.locator('.fleet-query .ant-select').click()
    await page.getByText('异常优先', { exact: true }).click()
    assert.equal(await cards.first().getAttribute('data-status'), 'offline')
    await capture('fleet-priority')
    assert.deepEqual(catalog, [])
    await page.getByLabel('production-east 更多操作').click()
    await page.getByRole('menuitem', { name: /事件中心/ }).click()
    await page.waitForURL(origin + '/clusters/1/events')
    const search = page.getByLabel('搜索集群菜单')
    await search.fill('svc')
    await search.press('Enter')
    await page.waitForURL(origin + '/clusters/1/network/services')
    await page.locator('.list-toolbar').first().waitFor()

    // 模拟受限账号，切换时保留资源路由、丢弃上一个集群的筛选参数。
    data['/auth/me'] = { ...original, clusterScope: 'selected', clusterIds: ['1', '2'] }
    data['/clusters/2'] = data['/clusters'][1]
    data['/clusters/2/k8s/nodes'] = { items: [] }
    data['/clusters/2/k8s/metrics'] = { nodes: [], pods: [] }
    await page.goto(origin + '/clusters/1/nodes?from=old')
    await page.getByLabel(/切换集群/).click()
    await page.locator('.cluster-choices a').first().waitFor()
    assert.equal(await page.locator('.cluster-choices a').count(), 2)
    await capture('switch-clusters')
    await page.getByLabel('查找其他集群').fill('预发布')
    await page.locator('.cluster-choices a').click()
    await page.waitForURL(origin + '/clusters/2/nodes')
    await page.getByLabel(/切换集群，当前为 staging/).waitFor()
    await page.goto(origin + '/clusters/3/overview')
    await page.getByText('无权访问该集群', { exact: true }).waitFor()

    data['/auth/me'] = { ...original, permissions: ['clusters:view'] }
    await page.setViewportSize({ width: 360, height: 740 })
    await home()
    assert.equal(await cards.getByRole('link').count(), 0)
    assert.equal(await cards.getByRole('button').count(), 0)
    await page.getByLabel('打开主导航').click()
    assert.equal(await page.getByRole('menuitem').count(), 1)
    await capture('mobile-navigation')
    assert.deepEqual(catalog, [])

    // 仅能管理集群的账号修改备注时，不能覆盖既有跳板机和凭据。
    data['/auth/me'] = { ...original, permissions: ['clusters:view', 'clusters:manage'] }
    data['/clusters'] = [{ ...clusters[0], jumpHostId: 'jump', jumpCredentialId: 'jump-credential' }]
    await home()
    await page.getByLabel('production-east 更多操作').click()
    await page.getByRole('menuitem', { name: /编辑/ }).click()
    await page.getByText('将保留当前跳板机和登录凭据。').waitFor()
    await page.locator('#note').fill('更新备注')
    const update = page.waitForRequest(req => req.method() === 'PATCH' && req.url().endsWith('/clusters/1'))
    await page.locator('.ant-modal-footer .ant-btn-primary:visible').click()
    const payload = (await update).postDataJSON()
    assert.equal(payload.jumpHostId, 'jump')
    assert.equal(payload.jumpCredentialId, 'jump-credential')
    assert.equal(payload.note, '更新备注')
    await page.getByText('集群已更新', { exact: true }).waitFor()
    assert.deepEqual(catalog, [])

    data['/clusters'] = clusters
    data['/auth/me'] = original
    data['/auth/password'] = {}
    await home()
    await page.getByLabel(/账户菜单/).click()
    await page.getByRole('menuitem', { name: /修改密码/ }).click()
    await page.locator('#oldPassword').fill('Example-1234')
    await page.locator('#newPassword').fill('Example-5678')
    await page.locator('#confirm').fill('Example-5678')
    await page.locator('.ant-modal-footer .ant-btn-primary:visible').click()
    await page.waitForURL(origin + '/login')
    assert.equal(await page.evaluate(() => localStorage.getItem('opshub_token')), null)
    await page.getByText('密码已修改，请使用新密码重新登录').waitFor()
    await page.locator('#password').fill('Example-5678')
    await page.locator('button[type=submit]').click()
    await cards.first().waitFor()
  } finally {
    page.off('request', trackCatalog)
    data['/clusters'] = clusters
    data['/auth/me'] = original
    delete data['/auth/password']
    delete data['/clusters/2']
    delete data['/clusters/2/k8s/nodes']
    delete data['/clusters/2/k8s/metrics']
    await page.setViewportSize(viewport)
  }
}
