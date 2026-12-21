import assert from 'node:assert/strict'

export async function exerciseAlertTargets({ page, origin, capture }) {
  const target = { id: 'demo', name: '测试转发', url: 'https://gateway.example.test/••••', hasSecret: true, hasHeaders: true,
    filterSeverity: '', filterSource: '', enabled: true, updatedAt: '2026-12-18T03:00:00Z' }
  const urls = '**/api/v1/alert-targets**'
  const saves = []
  const handler = route => {
    const request = route.request()
    if (request.method() === 'PUT') saves.push(request.postDataJSON())
    return route.fulfill({ json: { code: 0, data: request.method() === 'GET' ? [target] : target } })
  }
  await page.route(urls, handler)
  try {
    await page.goto(origin + '/alerts')
    await page.getByRole('tab', { name: '转发目标' }).click()
    const edit = page.locator('.ant-table-row').filter({ hasText: target.name }).getByText('编辑')
    await edit.click()
    const dialog = page.getByRole('dialog', { name: '编辑转发目标' })
    const save = dialog.locator('.ant-modal-footer .ant-btn-primary')
    for (const name of ['url', 'headers', 'secret']) assert.equal(await dialog.locator('#' + name).inputValue(), '')
    await dialog.locator('#name').fill('修改名称')
    await save.click()
    await dialog.waitFor({ state: 'hidden' })
    assert.deepEqual(saves, [{ name: '修改名称', updatedAt: target.updatedAt, enabled: true, filterSeverity: '', filterSource: '' }])
    await edit.click()
    await dialog.locator('#url').fill('https://new.example.test/incoming')
    await save.click()
    await dialog.getByText('请重新填写或清除已保存的密钥').waitFor()
    await dialog.getByText('请重新填写或清除已保存的请求头').waitFor()
    assert.equal(saves.length, 1)
    await capture('alert-target-edit')
    await dialog.getByText('清除已保存的密钥', { exact: true }).click()
    await dialog.getByText('清除已保存的请求头', { exact: true }).click()
    await save.click()
    await dialog.waitFor({ state: 'hidden' })
    assert.equal(saves[1].secret, '')
    assert.deepEqual(saves[1].headers, {})
  } finally {
    await page.unroute(urls, handler)
  }
}
