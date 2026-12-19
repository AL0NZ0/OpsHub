import assert from 'node:assert/strict'

// Secret 列表不展示任何解密后的值，只有点击「数据」才按需拉取明文并在抽屉里展示。
export async function exerciseSecrets({ page, origin, capture }) {
  const pattern = origin + '/api/v1/clusters/1/k8s/secrets**'
  const plain = 's3cr3t-value-123'
  const requests = []
  const handler = async route => {
    const req = route.request()
    const url = new URL(req.url())
    requests.push(url.pathname)
    if (url.pathname.endsWith('/secrets')) {
      return route.fulfill({ json: { code: 0, data: { items: [{
        namespace: 'default', name: 'db-credentials', type: 'Opaque', dataCount: 2,
        keys: ['password', 'username'], createdAt: '2026-12-18T02:00:00Z', age: '2h',
      }] } } })
    }
    if (url.pathname.endsWith('/secrets/default/db-credentials/data')) {
      return route.fulfill({ json: { code: 0, data: {
        kind: 'Secret', namespace: 'default', name: 'db-credentials', type: 'Opaque', immutable: false,
        entries: [
          { key: 'password', value: plain, binary: false, bytes: plain.length, source: 'data' },
          { key: 'username', value: 'ops-admin', binary: false, bytes: 8, source: 'data' },
        ],
      } } })
    }
    return route.fulfill({ json: { code: 0, data: {} } })
  }
  await page.route(pattern, handler)
  try {
    await page.goto(origin + '/clusters/1/config/secrets')
    const row = page.locator('.ant-table-row').filter({ hasText: 'db-credentials' })
    await row.first().waitFor()

    // 列表只出现 key 名，不出现任何值。
    const listText = await page.locator('.ant-table-tbody').innerText()
    assert.ok(listText.includes('password') && listText.includes('username'), '列表应展示 key 名')
    assert.equal(listText.includes(plain), false, '列表不能展示 Secret 明文')
    assert.equal(listText.includes('ops-admin'), false, '列表不能展示 Secret 明文')
    assert.equal(await page.getByText(plain).count(), 0, '列表 DOM 不该出现明文')
    // 列表接口响应本身也不带 dataPreview 明文。
    assert.ok(requests.some(p => p.endsWith('/k8s/secrets')), '应请求 Secret 列表接口')
    assert.equal(requests.some(p => p.endsWith('/data')), false, '未点击前不应请求明文数据接口')
    await capture('secret-list')

    // 点「数据」才拉取明文并在抽屉展示。
    await row.getByRole('button', { name: /数\s*据/ }).click()
    const drawer = page.locator('.ant-drawer').filter({ hasText: '保密字典数据' })
    await drawer.waitFor()
    await drawer.getByText(plain, { exact: true }).waitFor()
    await drawer.getByText('Base64 已解码为明文').waitFor()
    assert.equal(requests.some(p => p.endsWith('/secrets/default/db-credentials/data')), true, '点击后应请求数据接口')
    await capture('secret-data')
    await page.locator('.ant-drawer-close').click()
    await page.locator('.ant-drawer').waitFor({ state: 'hidden' })
  } finally {
    await page.unroute(pattern, handler)
  }
}
