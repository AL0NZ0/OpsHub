import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'

const sourcePath = '/datasources/es'
const searchPath = sourcePath + '/elasticsearch/search'
const name = '集群系统日志'
const keyword = 'upstream timed out'
// Synthetic syslog records use documentation-only network addresses.
const addresses = { 'edge-03': '192.0.2.3', 'edge-02': '192.0.2.2', 'worker-03': '192.0.2.23', 'worker-07': '192.0.2.27', 'storage-01': '192.0.2.41' }
const lines = [
  ['edge-03', 'nginx', '131', 'upstream timed out while reading response header from upstream, request: GET /api/orders'],
  ['worker-07', 'kubelet', '134', 'SyncLoop ADD source="api" pods=["payments/billing-85d7c9d5f4-4c6ns"]'],
  ['storage-01', 'kernel', '4', 'EXT4-fs (vdb1): mounted filesystem with ordered data mode'],
  ['worker-03', 'containerd', '134', 'StartContainer for payment-worker completed in 27ms'],
  ['edge-02', 'nginx', '131', 'upstream timed out while connecting to upstream, request: GET /api/inventory'],
  ['worker-07', 'systemd', '30', 'Finished Daily Cleanup of Temporary Directories.'],
  ['edge-03', 'chronyd', '46', 'Selected source 192.0.2.125 (time.example.test)'],
  ['worker-03', 'kubelet', '132', 'Readiness probe failed: HTTP probe returned status code 503'],
]

function results({ start, end, keyword = '', field = '', filters = [], size = 100, offset = 0, order = 'desc' }) {
  const intervalMs = 15000
  const first = Math.floor(start / intervalMs) * intervalMs
  const buckets = Array.from({ length: Math.ceil((end - first) / intervalMs) }, (_, i) => ({ time: first + i * intervalMs, count: 0 }))
  const rows = []
  for (let n = 0; n < 300; n++) {
    const time = end - 1000 - n * 2900 - Math.round(Math.sin(n / 8) * 12000)
    if (time < start) break
    const [host, ident, pri, message] = lines[n % lines.length]
    const timestamp = new Date(time).toISOString()
    const source = {
      '@timestamp': timestamp, filebeat_time: new Date(time + 50).toISOString(),
      host, host_ip: addresses[host], ident, message, pri,
      pid: String(1100 + ident.length), time: timestamp, '@version': '1',
    }
    const searchable = field === '*' ? Object.values(source).map(value => String(value)).join(' ')
      : field ? String(source[field] ?? '') : message
    if (!searchable.includes(keyword)) continue
    if (!filters.every(f => (source[f.field] === f.value) !== !!f.exclude)) continue
    buckets[Math.floor((time - first) / intervalMs)].count++
    const index = 'dw_syslog_' + timestamp.slice(0, 10).replaceAll('-', '.')
    rows.push({ id: 'syslog-' + n, index, time, source })
  }
  if (order === 'asc') rows.reverse()
  return { total: rows.length, relation: 'eq', took: 24, intervalMs, buckets, items: rows.slice(offset, offset + size) }
}

export async function exerciseElasticsearch({ origin, page, data, capture, visit }) {
  const api = origin + '/api/v1'
  const parsed = (path, method) => page.waitForRequest(r => r.url() === api + path && r.method() === method)
  const search = () => parsed(searchPath, 'POST').then(r => r.postDataJSON())
  const key = Buffer.from('demo:fixture-only').toString('base64')
  await page.route(url => url.origin === origin && url.pathname.startsWith('/api/v1/datasources'), async route => {
    const req = route.request()
    const path = req.url().slice(api.length)
    const send = result => route.fulfill({ json: { code: 0, data: result } })
    if (path === '/datasources' && req.method() === 'POST') {
      const { secret, ...config } = req.postDataJSON()
      const es = { ...config, id: 'es', hasSecret: !!secret }
      data['/datasources'].push(es)
      return send(es)
    }
    if (path === sourcePath && req.method() === 'PATCH') {
      const es = data['/datasources'].find(ds => ds.id === 'es')
      const { secret, ...changes } = req.postDataJSON()
      Object.assign(es, changes, { hasSecret: !!secret || es.hasSecret })
      return send(es)
    }
    if (path === sourcePath + '/test') return send({ ok: true, indexPattern: 'dw_syslog_*', message: '索引可读' })
    if (path === searchPath) {
      const params = req.postDataJSON()
      if (params.keyword === 'Readiness') await new Promise(resolve => setTimeout(resolve, 650))
      if (params.keyword === 'simulate-timeout') return route.fulfill({ status: 502, json: { code: 502, message: '模拟日志查询超时' } })
      return send(results(params))
    }
    return route.fallback()
  })

  await visit('/datasources', '.ds-card', 'sources-before-es')
  await page.locator('.list-toolbar').getByText('新增数据源').click()
  const modal = page.locator('.ant-modal:visible')
  const select = async (id, label) => {
    await modal.locator('.ant-select-selector').filter({ has: page.locator('#' + id) }).click()
    await page.locator('.ant-select-dropdown:visible .ant-select-item-option').filter({ hasText: label }).click()
  }
  await select('type', 'Elasticsearch')
  await modal.locator('#name').fill(name)
  await modal.locator('#url').fill('https://logs.example.test:9200')
  await select('authType', 'API Key')
  const pattern = modal.locator('#indexPattern')
  assert.equal(await pattern.inputValue(), 'dw_syslog_*')
  assert.equal(await modal.locator('#timeField').inputValue(), '@timestamp')
  assert.equal(await modal.locator('#messageField').inputValue(), 'message')
  await capture('es-source-form')
  await modal.locator('#secret').fill(key)
  await pattern.fill('*')
  await modal.locator('.ant-modal-footer .ant-btn-primary').click()
  await modal.locator('.ant-form-item').filter({ has: page.locator('#indexPattern') }).locator('.ant-form-item-explain-error').waitFor()
  await pattern.fill('dw_syslog_*')
  const create = parsed('/datasources', 'POST')
  await modal.locator('.ant-modal-footer .ant-btn-primary').click()
  const body = (await create).postDataJSON()
  assert.equal(body.type, 'elasticsearch')
  assert.equal(body.authType, 'apikey')
  assert.equal(body.secret, key)
  assert.equal(body.extra.indexPattern, 'dw_syslog_*')
  assert.equal(body.extra.timeField, '@timestamp')
  assert.equal(body.extra.messageField, 'message')
  assert(!JSON.stringify(body.extra).includes(key))
  const card = page.locator('[data-ds-name="' + name + '"]')
  await card.waitFor()
  const test = parsed(sourcePath + '/test', 'POST')
  await card.getByText('测试连接').click()
  await test
  await page.getByText(/连接成功.*索引可读/).waitFor()
  await card.getByRole('button', { name: /编\s*辑/ }).click()
  assert.equal(await modal.locator('#secret').inputValue(), '')
  await modal.locator('#note').fill('系统日志 · 保留 7 天')
  const save = parsed(sourcePath, 'PATCH')
  await modal.locator('.ant-modal-footer .ant-btn-primary').click()
  assert(!('secret' in (await save).postDataJSON()))
  await card.getByText('系统日志 · 保留 7 天').waitFor()
  await capture('es-sources')

  const initial = search()
  await card.getByText('日志查询').click()
  const params = await initial
  assert.equal(params.end - params.start, 15 * 60000)
  assert.equal(params.size, 100)
  assert(!('indexPattern' in params))
  const rows = page.locator('.es-log-row')
  await rows.first().waitFor()
  await page.locator('.ant-message-notice').first().waitFor({ state: 'hidden' })
  await page.mouse.move(1, 1)
  await capture('es-logs')
  const next = search()
  await page.locator('.es-workbench .ant-pagination-next button').click()
  const second = await next
  assert.equal(second.offset, 100)
  assert.equal(second.start, params.start)
  assert.equal(second.end, params.end)
  const input = page.locator('input[aria-label="日志关键词"]')
  const slow = search()
  await input.fill('Readiness')
  await input.press('Enter')
  assert.equal((await slow).keyword, 'Readiness')
  const latest = search()
  await input.fill(keyword)
  await input.press('Enter')
  const fast = await latest
  assert.equal(fast.keyword, keyword)
  assert.equal(fast.offset ?? 0, 0)
  assert.equal(fast.mode, 'phrase')
  await page.waitForTimeout(800)
  await rows.first().waitFor()
  assert.equal(await rows.count(), results(fast).items.length)
  assert.equal(await rows.filter({ hasNotText: keyword }).count(), 0)
  assert(!new URL(page.url()).searchParams.has('keyword'))
  assert(!decodeURIComponent(page.url().replaceAll('+', ' ')).includes(keyword))
  assert(!await page.evaluate(term => JSON.stringify(localStorage).includes(term), keyword))

  await rows.first().locator('.es-message').click()
  const drawer = page.locator('.ant-drawer:visible')
  const include = drawer.getByRole('button', { name: '包含 host', exact: true })
  await include.waitFor()
  await capture('es-log-detail')
  await drawer.getByRole('tab', { name: '原始 JSON' }).click()
  const raw = JSON.parse(await drawer.locator('.es-raw').innerText())
  assert.equal(raw._source.host, 'edge-03')
  assert.equal(raw._source.ident, 'nginx')
  assert.match(raw._index, /^dw_syslog_/)
  const contextQueries = []
  const recordSearch = req => {
    if (req.url() === api + searchPath && req.method() === 'POST') contextQueries.push(req.postDataJSON())
  }
  page.on('request', recordSearch)
  await drawer.getByRole('tab', { name: '同主机上下文' }).click()
  await drawer.locator('.es-context-row[aria-current="true"]').waitFor()
  page.off('request', recordSearch)
  assert.equal(contextQueries.length, 2)
  assert.deepEqual(contextQueries.map(q => q.order).sort(), ['asc', 'desc'])
  for (const q of contextQueries) {
    assert.equal(q.end - q.start, 60000)
    assert(!q.keyword)
    assert.equal(q.filters.length, 1)
    assert.equal(q.filters[0].field, 'host_ip')
    assert.equal(q.filters[0].value, raw._source.host_ip)
  }
  await capture('es-context')
  await drawer.getByRole('tab', { name: /字段/ }).click()
  const scoped = search()
  await include.click()
  const filtered = await scoped
  assert.equal(filtered.filters.length, 1)
  assert.equal(filtered.filters[0].field, 'host')
  assert.equal(filtered.filters[0].value, 'edge-03')
  assert(!filtered.filters[0].exclude)
  assert.equal(filtered.keyword, keyword)
  await rows.filter({ hasText: 'edge-02' }).first().waitFor({ state: 'hidden' })
  await capture('es-logs-filtered')
  const download = page.waitForEvent('download')
  await page.getByRole('button', { name: '导出本页' }).click()
  const content = await readFile(await (await download).path(), 'utf8')
  const logs = content.trim().split('\n').map(line => JSON.parse(line))
  assert.equal(logs.length, results(filtered).items.length)
  assert(logs.every(row => row.source.host === 'edge-03' && row.source.message.includes(keyword)))

  const zoom = search()
  await page.locator('.es-bar:enabled').nth(10).click()
  const focused = await zoom
  assert(focused.end > focused.start && focused.end - focused.start < filtered.end - filtered.start)
  assert.deepEqual(focused.filters, filtered.filters)
  const restore = search()
  await page.getByRole('button', { name: '还原时间' }).click()
  const restored = await restore
  assert.equal(restored.end - restored.start, filtered.end - filtered.start)
  await rows.first().waitFor()

  // 搜索字段：默认消息字段，可切换为全部字段（multi_match）或具体字段
  const fieldSelect = page.locator('.es-workbench .es-field-select')
  const pickField = async text => {
    await fieldSelect.locator('.ant-select-selector').click()
    const option = page.locator('.ant-select-dropdown:visible .ant-select-item-option').filter({ hasText: text })
    await option.click()
  }
  assert.match(await fieldSelect.innerText(), /消息字段（message）/)
  const wildcardQuery = search()
  await pickField('全部字段（多字段）')
  const wildcarded = await wildcardQuery
  assert.equal(wildcarded.field, '*')
  assert.equal(wildcarded.keyword, keyword)
  assert.equal(wildcarded.mode, 'phrase')
  await input.fill('nginx')
  const wildcardSearch = search()
  await input.press('Enter')
  const wildcardResult = await wildcardSearch
  assert.equal(wildcardResult.field, '*')
  assert.equal(wildcardResult.keyword, 'nginx')
  await page.waitForTimeout(400)
  await rows.first().waitFor()
  assert.equal(await rows.count(), results(wildcardResult).items.length)
  assert(await rows.count() > 0)
  await capture('es-field-multifield')
  await input.fill('edge-03')
  const hostSearch = search()
  await input.press('Enter')
  await hostSearch
  const fieldQuery = search()
  await pickField(/^host$/)
  const fieldResult = await fieldQuery
  assert.equal(fieldResult.field, 'host')
  assert.equal(fieldResult.keyword, 'edge-03')
  await page.waitForTimeout(400)
  await rows.first().waitFor()
  assert.equal(await rows.count(), results(fieldResult).items.length)
  assert(await rows.count() > 0)
  await capture('es-field-single')
  const defaultValue = search()
  await pickField('消息字段（message）')
  const defaulted = await defaultValue
  assert.equal(defaulted.field, '')
  await page.locator('.es-results .ant-empty').waitFor()
  await input.fill('simulate-timeout')
  await input.press('Enter')
  await page.getByText('模拟日志查询超时').waitFor()
  assert.equal(await rows.count(), 0)
  await input.fill('does-not-match')
  await input.press('Enter')
  await page.locator('.es-results .ant-empty').waitFor()
  assert(await page.getByRole('button', { name: '导出本页' }).isDisabled())

  const permissions = data['/auth/me'].permissions
  data['/auth/me'].permissions = ['datasources:view']
  await visit('/datasources', '[data-ds-name="' + name + '"]', 'es-sources-readonly')
  assert.equal(await card.getByRole('button', { name: /编\s*辑|删\s*除|日志查询|测试连接/ }).count(), 0)
  data['/auth/me'].permissions = ['query:view']
  await visit('/query?ds=es', '.es-log-row', 'es-query-readonly')
  assert.equal(await page.getByRole('button', { name: /管理数据源|查看数据源/ }).count(), 0)
  data['/auth/me'].permissions = permissions
}
