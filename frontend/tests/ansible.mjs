import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'

const updatedAt = '2026-12-16T03:12:34Z'
const item = { version: 1, updatedAt }
const hosts = ['web-01', 'web-02', 'web-03', 'api-01', 'api-02', 'batch-01'].map((name, i) => ({
  ...item, name, username: 'deploy', group: name.split('-')[0], id: 'h' + i, address: '192.0.2.' + (10 + i), port: 22, enabled: i < 5,
}))
hosts[5].hostKey = 'ssh-ed25519 fixture-public-key'
const playbooks = ['Linux 基线巡检', '应用目录初始化', '采集系统信息', '服务配置检查', '主机连接检查'].map((name, i) => ({
  ...item, id: 'p' + i, version: i + 2, name, description: '示例剧本',
}))
const credentials = [
  { ...item, id: 'k', name: '运维专用', kind: 'key' },
  { ...item, id: 's', name: '测试环境', kind: 'password' },
]
const stats = { ok: 2, changed: 0, failed: 0, skipped: 0, unreachable: 0, rescued: 0, ignored: 0 }
const events = [
  { status: 'play', task: '应用目录初始化' }, { status: 'task', task: 'Gathering Facts' },
  ...hosts.slice(0, 3).map(h => ({ status: 'ok', task: 'Gathering Facts', host: h.name })),
  { status: 'task', task: '创建应用工作目录' },
  ...hosts.slice(0, 3).map((h, i) => ({ status: i === 2 ? 'ok' : 'changed', task: '创建应用工作目录', host: h.name })),
].map((e, i) => ({ ...e, time: new Date(Date.parse(updatedAt) - 200000 - (10 - i) * 1000) }))
const items = ['running', 'success', 'success', 'failed', 'success', 'success', 'cancelled'].map((state, i) => ({
  id: 128 - i, state, operator: 'admin', createdAt: new Date(Date.parse(updatedAt) - i * 215000),
  startedAt: new Date(Date.parse(updatedAt) - i * 215000 + 1000), finishedAt: new Date(Date.parse(updatedAt) - i * 215000 + 12000),
  spec: { hosts: hosts.slice(0, 3), credential: credentials[i % 2], playbook: playbooks[i % 5], check: i === 2 || i === 5, forks: 5, timeout: 600, count: 3, tags: '' },
  report: { hosts: { 'web-01': { ...stats, changed: 1 }, 'web-02': { ...stats, changed: 1 }, 'web-03': stats }, events },
}))
items[0].startedAt = new Date(Date.now() - 7000)
items[0].finishedAt = null
export const fixtures = {
  '/ansible/hosts': hosts, '/ansible/playbooks': playbooks, '/ansible/runtime': { available: true, knownHosts: true },
  '/credentials': credentials, '/ansible/syntax': true,
  '/ansible/jobs': { items, total: 128, counts: { success: 119, failed: 5, running: 1, cancelled: 2, timeout: 1 } },
  '/ansible/jobs/127': items[1],
  '/ansible/jobs/128': items[0],
}

export async function exercise({ visit, page, capture, text }) {
  await visit('/ansible', '.auto-history-table .ant-table-row', 'ansible')
  assert(!(await page.locator('.auto-history-table').innerText()).includes('NaN'))
  await page.locator('.auto-link').filter({ hasText: 'Linux 基线巡检' }).first().click()
  const cancelRoute = '**/api/v1/ansible/jobs/128/cancel'
  await page.route(cancelRoute, route => {
    assert.equal(route.request().method(), 'POST')
    items[0].cancelRequested = true
    return route.fulfill({ json: { code: 0, data: true } })
  })
  await text('停止任务').click()
  await text('确认停止').click()
  await page.locator('.auto-detail').getByText('停止中', { exact: true }).waitFor()
  assert(await page.locator('.auto-detail').getByRole('button', { name: '等待停止' }).isDisabled())
  await capture('ansible-cancel')
  await page.unroute(cancelRoute)
  delete items[0].cancelRequested
  await visit('/ansible', '.auto-history-table .ant-table-row', 'ansible')
  await page.locator('.auto-link').filter({ hasText: '应用目录初始化' }).first().click()
  await page.locator('.auto-event.changed').first().waitFor()
  await capture('ansible-log')
  await text('任务视图').click()
  await page.locator('.auto-task-row').first().waitFor()
  await capture('ansible-tasks')
  await text('主机结果').click()
  await page.locator('.auto-detail .ant-table-row').first().waitFor()
  await capture('ansible-results')
  await text('再次执行').click()
  const modal = page.locator('.ant-modal')
  await modal.getByText('核对执行范围').click()
  await modal.getByText('开始预演').waitFor()
  await capture('ansible-confirm')
  await modal.getByText('上一步').click()
  await modal.locator('tr[data-row-key="h1"] input').uncheck()
  await modal.locator('tr[data-row-key="h3"] input').check()
  await modal.getByPlaceholder(/搜索别名、地址/).fill('api')
  await modal.getByText(/还有 2 台已选主机未显示/).waitFor()
  await modal.getByText('只看已选').click()
  assert.equal(await modal.locator('tr[data-row-key]').count(), 3)
  await modal.locator('#variables').fill('-e "ansible_user=kylin ansible_become_user=root"')
  await modal.locator('#credential').click({ force: true })
  await page.locator('.ant-select-item-option').filter({ hasText: '运维专用' }).click()
  await modal.getByText('核对执行范围').click()
  await modal.locator('.auto-review').getByText(/运维专用.*私钥/).waitFor()
  const request = page.waitForRequest(r => r.url().endsWith('/ansible/jobs') && r.method() === 'POST')
  await modal.getByText('开始预演').click()
  const payload = (await request).postDataJSON()
  assert.deepEqual(payload.credential, { id: 'k', version: 1 })
  assert.deepEqual(payload.hosts.map(h => h.id), ['h0', 'h2', 'h3'])
  assert.deepEqual(payload.vars, { ansible_user: 'kylin', ansible_become_user: 'root' })
  assert.equal(payload.check, true)
  await page.locator('.auto-event.changed').first().waitFor()
  await text('再次执行').click()
  await modal.getByText('正式执行', { exact: true }).click()
  await modal.getByText('核对执行范围').click()
  const submit = modal.getByRole('button', { name: '确认正式执行' })
  assert(await submit.isDisabled())
  await modal.getByText(/已核对 3 台目标主机/).click()
  assert(await submit.isEnabled())
  await capture('ansible-live-confirm')
  const runRoute = '**/api/v1/ansible/jobs'
  await page.route(runRoute, route => route.abort('timedout'))
  await submit.click()
  await modal.getByText(/提交结果未确认/).waitFor()
  assert.equal(await submit.count(), 0)
  await page.unroute(runRoute)
  await modal.getByRole('link', { name: '查看执行历史' }).click()
  await modal.waitFor({ state: 'hidden' })
  await page.locator('.auto-link').filter({ hasText: '应用目录初始化' }).first().click()
  await text('再次执行').click()
  await modal.getByText('核对执行范围').click()
  await page.route(runRoute, route => route.fulfill({ json: { code: 0, data: { id: 128, reused: true } } }))
  await modal.getByText('开始预演').click()
  await page.getByText(/相同任务 #128.*未重复创建/).waitFor()
  await page.locator('.auto-detail').getByText(/任务详情\s+#128/).waitFor()
  await page.unroute(runRoute)
  await visit('/ansible/hosts', '.ant-table-row', 'ansible-hosts')
  await page.locator('.ant-table-row .ant-checkbox-input').first().check()
  await page.getByText(/执行所选/).click()
  await modal.getByText(/目标主机 · 已选 1 台/).waitFor()
  await visit('/ansible/credentials', '.ant-table-row', 'credentials')
  await text('导入凭据').click()
  await modal.getByText('登录密码').click()
  await modal.locator('#secret').fill('fixture-only')
  await modal.locator('#name').fill('环境凭据')
  assert.equal(await modal.locator('#username').count(), 0)
  const cred = page.waitForRequest(r => r.url().endsWith('/credentials') && r.method() === 'POST')
  await modal.getByRole('button', { name: '保存凭据' }).click()
  assert.equal((await cred).postDataJSON().kind, 'password')
  await visit('/ansible/playbooks', '.ant-table-row', 'ansible-playbooks')
  await text('新建剧本').click()
  await modal.locator('#name').fill('清单预览')
  await modal.locator('#description').fill('核对本次运行的主机和分组')
  assert.equal(await modal.locator('input[type=file]').isVisible(), false)
  await modal.getByText('语法校验').click()
  await text('Ansible 语法校验通过').waitFor()
  await capture('ansible-editor')
}

// A host manager does not need permission to run playbooks to export inventory.
export async function exerciseInventory({ visit, page, capture, text }) {
  await visit('/ansible/hosts', '.ant-table-row', 'ansible-manager')
  assert.equal(await page.getByText(/执行所选/).count(), 0)
  await text('添加主机').click()
  const modal = page.locator('.ant-modal')
  const picker = modal.locator('#group')
  await picker.click()
  const options = page.locator('.ant-select-item-option:visible')
  await options.getByText('api', { exact: true }).waitFor()
  await capture('ansible-host-groups')
  await options.getByText('web', { exact: true }).click()
  assert.equal(await picker.inputValue(), 'web')
  await picker.fill('new_group')
  await picker.blur()
  assert.equal(await picker.inputValue(), 'new_group')
  await modal.locator('.ant-modal-close').click()

  const header = 'name,address,port,group,username,enabled,hostKey'
  async function download(button) {
    const received = page.waitForEvent('download')
    await button.click()
    const csv = await readFile(await (await received).path(), 'utf8')
    assert.equal(csv.split('\r\n')[0], '\uFEFF' + header)
    return csv
  }
  await page.locator('tr[data-row-key="h5"] input').check()
  await page.getByPlaceholder('搜索别名、IP 或分组').fill('web')
  await text('批量导出').click()
  const filtered = await download(text('导出筛选结果（3 台）'))
  assert.deepEqual(filtered.trim().split('\r\n').slice(1).map(line => line.split(',')[0]), ['web-01', 'web-02', 'web-03'])
  await text('批量导出').click()
  const selected = await download(text('导出已选（1 台）'))
  assert.equal(selected.trim().split('\r\n').length, 2)
  assert(selected.includes('batch-01,192.0.2.15,22,batch,deploy,false,ssh-ed25519 fixture-public-key'))
  await text('批量导出').click()
  const all = await download(text('导出全部（6 台）'))
  assert.equal(all.trim().split('\r\n').length, 7)

  await text('批量导入').click()
  const template = await download(text('下载模板'))
  assert(template.includes('web-01,192.0.2.10,22,web,kylin'))
  const input = modal.locator('textarea')
  await input.fill('duplicate,192.0.2.1,22,web,demo\nduplicate,192.0.2.2,22,web,demo')
  await modal.getByText(/第 2 行.*重复/).waitFor()
  assert(await modal.locator('.ant-btn-primary').isDisabled())
  await modal.locator('input[type="file"]').setInputFiles({ name: 'hosts.csv', mimeType: 'text/csv', buffer: Buffer.from(selected) })
  await modal.getByText(/启用 0 台，停用 1 台/).waitFor()
  await capture('ansible-host-import')
  const posted = page.waitForRequest(r => r.url().endsWith('/ansible/hosts/import') && r.method() === 'POST')
  await modal.getByText('导入 1 台').click()
  assert.deepEqual((await posted).postDataJSON(), [{
    name: 'batch-01', address: '192.0.2.15', port: 22, group: 'batch', username: 'deploy', enabled: false, hostKey: hosts[5].hostKey,
  }])
  await modal.waitFor({ state: 'hidden' })
}
