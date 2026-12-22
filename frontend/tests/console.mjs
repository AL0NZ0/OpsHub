// Offline browser regression suite. Every asset comes from dist and every API is intercepted.
import { fixtures, exercise, exerciseInventory } from './ansible.mjs'
import { exerciseDiagnosis } from './diagnose.mjs'
import { exerciseElasticsearch } from './elasticsearch.mjs'
import { exerciseInbox } from './alertInbox.mjs'
import { exerciseAlertTargets } from './alertTargets.mjs'
import { exerciseAlertRules } from './alertRules.mjs'
import { exerciseAlertRouting } from './alertRouting.mjs'
import { exerciseAlertSilences } from './alertSilences.mjs'
import { exerciseAlertSilencedFilter } from './alertSilencedFilter.mjs'
import { exerciseSecrets } from './secrets.mjs'
import { exerciseNavigation } from './navigation.mjs'
import { exerciseTopology } from './topology.mjs'
import assert from 'node:assert/strict'
import { mkdir, readFile } from 'node:fs/promises'
import { fileURLToPath } from 'node:url'
import { gzipSync } from 'node:zlib'
import { chromium } from 'playwright-core'

const origin = 'http://opshub.test'
const shots = process.env.OPSHUB_SCREENSHOTS
if (shots) await mkdir(shots, { recursive: true })
const browser = await chromium.launch({
  headless: true,
  channel: process.env.OPSHUB_BROWSER || 'msedge',
})
const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, locale: 'zh-CN', timezoneId: 'Asia/Shanghai' })
const page = await context.newPage()
page.setDefaultTimeout(7000)
const errors = []
const calls = []
const assets = new Map()
page.on('pageerror', e => errors.push(e.message))
const clusters = ['production-east', 'staging', 'lab'].map((name, i) => ({
  id: String(i + 1), name, server: 'https://' + name + '.example.test:6443', status: i === 2 ? 'offline' : 'online',
  nodeCount: [18, 5, 3][i], version: 'v1.30.' + i, currentContext: name + '-admin', kubeconfigFp: 'demo-fingerprint',
  note: ['华东生产环境', '预发布环境', '开发测试'][i], lastSeenAt: '2026-12-16T02:30:00Z',
}))
const ds = { id: 'prom', name: 'Prometheus', type: 'prometheus', url: 'https://prom.example.test', isDefault: true, authType: 'none', extra: {} }
const board = { id: 'board', title: '服务运行概览', folder: '服务监控', uid: 'service', tags: ['Kubernetes'], datasourceId: 'prom' }
const alert = { id: 'a1', source: 'alertmanager', status: 'firing', title: '节点负载过高', severity: 'warning', summary: '最近五分钟负载超出阈值', receivedCount: 2, lastSeenAt: clusters[0].lastSeenAt }
const pod = { name: 'web-0', namespace: 'default', status: 'Running', ready: '1/1', node: 'worker-01', restarts: 0, podIP: '10.0.0.2', createdAt: alert.lastSeenAt }
const data = {
  ...fixtures,
  '/auth/me': {
    id: 'demo', username: 'admin', roleId: 'admin', roleName: '管理员', roleBuiltin: true,
    clusterScope: 'all', clusterIds: [],
    permissions: ['clusters:view', 'clusters:manage', 'k8s:view', 'k8s:operate', 'k8s:exec',
      'ansible:view', 'ansible:manage', 'ansible:run', 'ssh:terminal', 'ssh:read', 'ssh:write', 'alerts:view', 'alerts:manage',
      'dashboards:view', 'dashboards:manage', 'datasources:view', 'datasources:manage',
      'query:view', 'users:manage', 'audit:view'],
  },
  '/auth/login': { token: 'demo-only', user: { username: 'admin' } },
  '/auth/logout': {},
  '/clusters': clusters, '/clusters/1': clusters[0],
  '/clusters/1/k8s/overview': {
    ...clusters[0], nodeTotal: 18, nodeReady: 17, podTotal: 250, podRunning: 211, podPending: 9, podFailed: 3, podSucceeded: 25, podUnknown: 2,
    namespaceCount: 24, deploymentCount: 37, serviceCount: 53, cpuAllocatableMilli: 100000, cpuRequestMilli: 115000,
    memAllocatableBytes: 256 * 2 ** 30, memRequestBytes: 113 * 2 ** 30, hasMetrics: true,
  },
  '/clusters/1/k8s/namespaces': { items: [{ name: 'default' }, { name: 'blue' }, { name: 'green' }] },
  '/clusters/1/k8s/nodes': { items: [{ name: 'worker-01', uid: 'worker-uid', labels: { role: '', 'kubernetes.io/os': 'linux' }, status: 'Ready', roles: 'worker', schedulable: true, cpuCapacityMilli: 4000, memCapacityBytes: 8 * 2 ** 30 }] },
  '/clusters/1/k8s/metrics': { pods: [{ ...pod, cpuMilli: 150, memBytes: 2 ** 26 }], nodes: [] },
  '/clusters/1/k8s/diagnose': { items: [], summary: { total: 0 }, skipped: ['Pod'] },
  '/alert-inbox/unread': { count: 0 },
  '/alerts': { items: [alert], total: 1 }, '/alerts/stats': { total: 1, firing: 1, resolved: 0 },
  '/alerts/ingest-info': { basePath: '/api/v1/alerts/webhook', tokenRequired: true, tokenHeader: 'X-Webhook-Token', tokenQuery: 'token', tokenBearer: true, sources: ['alertmanager', 'nightingale', 'generic'] },
  '/alerts/a1': { ...alert, raw: { sample: 'raw-detail' } }, '/alert-targets': [], '/alert-forward-logs': [],
  '/alert-silences': { items: [], active: 0, now: '2026-12-18T03:00:00Z' },
  '/dashboards': [board], '/datasources': [ds], '/grafana': [],
  '/version': { name: 'OpsHub', version: '1.0.2', buildTime: '2026-12-21T03:00:00Z', commit: 'abc1234' },
  '/system/info': {
    name: 'OpsHub', version: '1.0.2', buildTime: '2026-12-21T03:00:00Z', commit: 'abc1234',
    goVersion: 'go1.27.1', os: 'linux/amd64', now: '2026-12-21T03:30:00Z',
  },
  '/users': [{ id: 'demo', username: 'admin', roleId: 'admin', roleName: 'admin', disabled: false, lastLoginAt: '2026-12-21T02:00:00Z', createdAt: '2026-12-19T00:00:00Z', updatedAt: '2026-12-19T00:00:00Z' }],
  '/roles': [], '/permissions': [],
  '/settings/alert-retention': { retentionDays: 15, defaultDays: 30, minDays: 1, maxDays: 3650 },
  '/dashboards/board': { ...board, data: { ...board,
    templating: { list: [{
      name: 'total', type: 'query', label: '总数', hide: 2, includeAll: false, multi: false,
      query: { query: 'query_result(count(up))' }, regex: '/{} (.*) .*/',
      current: { selected: false, text: '154', value: '154' },
    }] },
    panels: [
    { id: 1, type: 'stat', title: '在线服务 $total', gridPos: { x: 0, y: 0, w: 8, h: 7 }, targets: [{ refId: 'A', expr: 'up' }] },
    { id: 2, type: 'timeseries', title: '趋势', gridPos: { x: 8, y: 0, w: 8, h: 7 }, targets: [{ refId: 'A', expr: 'up' }] },
    {
      id: 3, type: 'piechart', title: '服务器状态', gridPos: { x: 16, y: 0, w: 8, h: 7 },
      fieldConfig: {
        defaults: { color: { mode: 'palette-classic' }, unit: 'none' },
        overrides: [
          { matcher: { id: 'byName', options: 'Down' }, properties: [{ id: 'color', value: { mode: 'fixed', fixedColor: 'dark-red' } }] },
          { matcher: { id: 'byName', options: 'Up' }, properties: [{ id: 'color', value: { mode: 'fixed', fixedColor: 'green' } }] },
        ],
      },
      options: { pieType: 'donut', displayLabels: [], legend: { displayMode: 'table', placement: 'right', showLegend: true, values: ['value'] }, reduceOptions: { calcs: ['last'], fields: '', values: false } },
      targets: [
        { refId: 'A', expr: 'sum(up)', legendFormat: 'Up' },
        { refId: 'B', expr: 'sum(down)', legendFormat: 'Down' },
      ],
    },
  ] } },
  '/datasources/prom/prometheus/metrics': ['up', 'process_cpu_seconds_total'],
  '/datasources/prom/prometheus/labels': ['job', 'instance'], '/datasources/prom/prometheus/metadata': {},
}
let failList = false
let emptyList = false
const wait = ms => new Promise(resolve => setTimeout(resolve, ms))
await page.route('**/*', async route => {
  const req = route.request()
  const url = new URL(req.url())
  if (url.origin !== origin) { errors.push('unexpected network origin ' + url.origin); return route.abort() }
  if (!url.pathname.startsWith('/api/')) {
    const file = req.resourceType() === 'document' ? '/index.html' : url.pathname
    const path = new URL('../dist' + file, import.meta.url)
    if (file.endsWith('.js')) assets.set(file, gzipSync(await readFile(path)).length)
    return route.fulfill({ path: fileURLToPath(path) })
  }
  const path = url.pathname.replace('/api/v1', '')
  calls.push(path + url.search)
  if (path === '/clusters' && failList) return route.fulfill({ status: 503, json: { code: 503, message: '模拟连接失败' } })
  let response = data[path]
  if (path === '/clusters/1/k8s/nodes/worker-01/labels') {
    const body = req.postDataJSON()
    assert.equal(req.method(), 'PATCH')
    assert.deepEqual(body, { uid: 'worker-uid', action: body.action, key: 'ops.example.com/pool', value: 'blue' })
    const labels = data['/clusters/1/k8s/nodes'].items[0].labels
    if (body.action === 'add') labels[body.key] = body.value
    else if (body.action === 'remove') delete labels[body.key]
    else assert.fail('unexpected label action')
    response = { labels }
  }
  if (path === '/ansible/hosts/import' && req.method() === 'POST') response = req.postDataJSON().length
  if (path === '/ansible/jobs' && req.method() === 'POST') response = { id: 127 }
  if (path === '/clusters' && emptyList) response = []
  if (path.endsWith('/logs')) return route.fulfill({ contentType: 'text/plain', body: 'stdout\n应用已就绪' })
  if (path.endsWith('/pods')) {
    const ns = url.searchParams.get('namespace')
    if (ns === 'blue') await wait(550)
    response = { items: ns ? [{ ...pod, name: ns + '-web', namespace: ns }] : [pod, { ...pod, name: 'api-1', status: 'CrashLoopBackOff', restarts: 12 }] }
  } else if (path.includes('/prometheus/query')) {
    const params = req.postDataJSON()
    if (params.expr === 'slow') await wait(650)
    const v = params.expr === 'slow' ? '999' : params.expr === 'sum(down)' ? '104' : '42'
    const end = params.end || params.time
    const metric = params.expr === 'count(up)' ? {} : { job: 'demo' }
    const val = params.expr === 'count(up)' ? '154' : v
    response = { resultType: params.end ? 'matrix' : 'vector', series: [{ metric, points: [{ t: end - 15, v: '20' }, { t: end, v: val }] }], stats: { pointCount: 2, seriesCount: 1, durationMs: 2 } }
  } else if (path.startsWith('/clusters/1/k8s/') && !response) response = { items: [] }
  if (response === undefined) errors.push('missing fixture ' + path)
  return route.fulfill({ json: { code: 0, data: response } })
})

const text = s => page.getByText(s, { exact: true }).first()
async function capture(name) {
  await page.waitForTimeout(240)
  const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
  if (overflow > 1) errors.push(name + ' overflow ' + overflow)
  if (shots) await page.screenshot({ path: shots + '/' + name + '.png' })
}
async function visit(path, selector, name) {
  await page.goto(origin + path)
  await page.locator(selector).first().waitFor()
  await capture(name)
}
try {
  await visit('/login', '#password', 'login')
  await page.getByText('OpsHub v1.0.2', { exact: true }).waitFor()
  console.log('Login JS gzip bytes', [...assets.values()].reduce((a, b) => a + b, 0))
  await page.locator('#password').fill('example')
  await page.locator('button[type=submit]').click()
  await page.locator('.cluster-card').first().waitFor()
  await page.mouse.move(1, 1)
  await capture('clusters')
  assert.equal(await page.locator('.cluster-card').count(), 3)
  assert.equal(await page.locator('.oh-nav-item').count(), 6)
  assert(!Array.from(assets.keys()).some(a => /TerminalModal|DashboardView|ResourcePages/.test(a)))
  assets.clear()
  await visit('/', '.cluster-card', 'clusters')
  console.log('Cluster list cold JS gzip bytes', [...assets.values()].reduce((a, b) => a + b, 0))
  await page.getByLabel('搜索集群').fill('华东')
  assert.equal(await page.locator('.cluster-card').count(), 1)
  await page.getByLabel('搜索集群').clear()
  await page.locator('.status-filter button').last().click()
  assert.equal(await page.locator('.cluster-card').count(), 1)
  await page.locator('.status-filter button').first().click()
  failList = true
  await page.locator('.page-head button').first().click()
  await text('模拟连接失败').waitFor()
  assert.equal(await page.locator('.cluster-card').count(), 3)
  failList = false
  await page.locator('.load-error button').click()
  await page.locator('.load-error').waitFor({ state: 'hidden' })
  await text('production-east').click()
  await text('115%').waitFor()
  await page.mouse.move(1, 1)
  await capture('overview')
  await page.locator('a.stat-card').nth(1).click()
  await text('web-0').waitFor()
  await capture('pods')
  assert(calls.some(s => s.includes('scope=pods')))
  await page.locator('.ant-table-row').first().getByRole('button', { name: /日\s*志/ }).click()
  await page.locator('.log-view').filter({ hasText: '应用已就绪' }).waitFor()
  await page.getByRole('button',{name:/清\s*屏/}).click()
  await text('暂无日志').waitFor()
  await page.locator('.ant-drawer-close').click()
  await page.locator('.ant-drawer').waitFor({ state: 'hidden' })
  await page.locator('.ant-table-row .ant-checkbox-input').first().check()
  await text('批量删除').waitFor()
  for (const ns of ['blue', 'green']) {
    await page.locator('.res-ns-select').click()
    await page.locator('.ant-select-item-option[title="' + ns + '"]').click()
  }
  await text('green-web').waitFor()
  await wait(650)
  assert.equal(await text('blue-web').count(), 0)
  assert.equal(await text('批量删除').count(), 0)
  await visit('/clusters/1/nodes', '.ant-table-row', 'nodes')
  assert(calls.some(s => s.includes('scope=nodes')))
  await page.locator('.ant-table-row button').filter({ hasText: '标签' }).click()
  const drawer = page.locator('.ant-drawer').filter({ hasText: '管理节点标签' })
  const key = drawer.getByPlaceholder('ops.example.com/pool')
  await key.fill('role')
  await drawer.getByText('该键已存在，不能重复添加').waitFor()
  await key.fill('ops.example.com/pool')
  await drawer.getByPlaceholder('可留空').fill('blue')
  await drawer.getByText('添加标签').click()
  await text('确认添加').click()
  const labelRow = drawer.locator('tr').filter({ hasText: 'ops.example.com/pool' })
  await labelRow.getByText('blue').waitFor()
  await capture('node-labels')
  await labelRow.getByText('删除').click()
  await text('ops.example.com/pool=blue').waitFor()
  await text('确认删除').click()
  await labelRow.waitFor({ state: 'detached' })
  assert.equal(calls.filter(p => p.endsWith('/worker-01/labels')).length, 2)
  await drawer.getByText('空值').waitFor()
  await visit('/clusters/1/diagnose', '.stat-grid', 'diagnose')
  assert.equal(await text('巡检通过').count(), 0)
  await text('巡检未完成').waitFor()
  await exerciseDiagnosis({ page, capture, text, data })
  await visit('/alerts', '.ant-table-row', 'alerts')
  assert(calls.some(s => s.startsWith('/alerts?') && s.includes('compact=1')))
  assert.equal(calls.filter(s => s === '/alerts/stats').length, 1)
  // 「告警接入地址」必须同时给出地址与「要带 token 的请求头」，否则用户只填 URL 会被 401 静默拒收。
  assert(!calls.includes('/alerts/ingest-info'))
  await page.route('**/api/v1/alerts/ingest-info', route => route.fulfill({ status: 503, json: { code: 503, message: '暂时无法获取接入配置' } }), { times: 1 })
  await text('告警接入地址').click()
  await page.getByText('暂时无法获取接入配置').waitFor()
  assert.equal(await page.getByText('本平台未开启 Webhook 鉴权').count(), 0)
  await page.getByRole('dialog').getByRole('button', { name: /重\s*试/ }).click()
  await page.getByText('本平台已开启 Webhook 鉴权：推送时必须携带 token').waitFor()
  await page.getByText('X-Webhook-Token: <你的 OPSHUB_WEBHOOK_TOKEN>').waitFor()
  await page.getByText(/api\/v1\/alerts\/webhook\/nightingale/).first().waitFor()
  assert(!/grep |[?]token=/.test(await page.locator('.ant-modal:visible').innerText()))
  await capture('alert-ingest')
  await page.locator('.ant-modal-close-x:visible').last().click()
  await page.getByText('本平台已开启 Webhook 鉴权：推送时必须携带 token').waitFor({ state: 'hidden' })
  await text(alert.title).click()
  await page.getByText(/raw-detail/).waitFor()
  await exerciseAlertTargets({ page, origin, capture })
  await exerciseInbox({ page, origin, capture })
  await exerciseAlertRules({ origin, page, data, capture })
  await exerciseAlertRouting({ origin, page, data, capture })
  await exerciseAlertSilences({ origin, page, data, capture })
  await exerciseAlertSilencedFilter({ origin, page, capture })
  await exerciseSecrets({ origin, page, capture })
  await exerciseTopology({ origin, page, capture })
  await visit('/query?ds=prom&expr=up', '.ts-chart', 'query')
  const input = page.locator('textarea.query-input')
  await input.fill('slow')
  await input.press('Escape')
  const started = page.waitForRequest(r => r.url().endsWith('query_range') && r.postDataJSON().expr === 'slow')
  await input.press('Enter')
  await started
  await input.fill('up')
  await input.press('Escape')
  const next = page.waitForResponse(r => r.url().endsWith('query_range') && r.request().postDataJSON().expr === 'up')
  await input.press('Enter')
  await next
  await wait(800)
  assert.equal(new URL(page.url()).searchParams.get('expr'), 'up')
  // 老版本自定义头不回显，保存时必须显式确认覆盖。
  const legacy = { ...ds, extra: { requiresReview: true }, updatedAt: '2026-12-19T10:00:00Z' }
  data['/datasources'] = [legacy]
  await visit('/datasources', '.ds-card', 'legacy-source')
  await page.locator('.ds-card').getByRole('button', { name: /编\s*辑/ }).click()
  const legacyDialog = page.locator('.ant-modal:visible')
  await legacyDialog.locator('#headersText').waitFor()
  await legacyDialog.locator('.ant-modal-footer .ant-btn-primary').click()
  await legacyDialog.getByText('请先确认覆盖已隐藏的配置').waitFor()
  await legacyDialog.locator('#confirmReplaceHidden').check()
  await page.route('**/api/v1/datasources/prom', route => route.fulfill({ json: { code: 0, data: ds } }), { times: 1 })
  const patch = page.waitForRequest(req => req.method() === 'PATCH' && req.url().endsWith('/datasources/prom'))
  await legacyDialog.locator('.ant-modal-footer .ant-btn-primary').click()
  const edited = (await patch).postDataJSON()
  assert.equal(edited.confirmReplaceHidden, true)
  assert.equal(edited.updatedAt, legacy.updatedAt)
  await legacyDialog.waitFor({ state: 'hidden' })
  data['/datasources'] = [ds]
  await exerciseElasticsearch({ origin, page, data, capture, visit })
  await visit('/dashboards/board', '.dash-panel', 'board')
  assert.equal(await page.locator('.dash-panel').count(), 3)
  await text('42').waitFor()
  // query_result(...) 模板变量：按 Grafana 文本格式 + 变量 regex 捕获组求值后替换到面板标题
  await text('在线服务 154').waitFor()
  // piechart：环形图两个扇区、表格图例带 Value 列、固定色覆盖生效、点击图例可隐藏扇区
  const pie = page.locator('[data-panel-type="piechart"]')
  assert.equal(await pie.count(), 1)
  assert.equal(await pie.locator('.dash-pie-plot path').count(), 2)
  const pieLegend = pie.locator('.dash-pie-legend tbody tr')
  assert.equal(await pieLegend.count(), 2)
  assert.equal((await pieLegend.first().innerText()).includes('42'), true)
  assert.equal((await pieLegend.last().innerText()).includes('104'), true)
  const pieColors = await pie.locator('.dash-pie-legend .dash-pie-swatch').evaluateAll(nodes => nodes.map(n => getComputedStyle(n).backgroundColor))
  assert.deepEqual(pieColors, ['rgb(115, 191, 105)', 'rgb(196, 22, 42)'])
  await pieLegend.last().click()
  assert.equal(await pie.locator('.dash-pie-plot path').count(), 1)
  await pieLegend.last().click()
  assert.equal(await pie.locator('.dash-pie-plot path').count(), 2)
  for (const path of ['events', 'workloads/custom', 'network/services', 'config/configmaps', 'storage/pvcs']) {
    await visit('/clusters/1/' + path, '.list-toolbar', path.replace('/', '-'))
  }
  await exercise({ visit, page, capture, text })
  await exerciseNavigation({ page, origin, data, capture })
  // 版本号：账户菜单与「用户与权限 → 系统设置」都能看到后端注入的版本号。
  await page.getByLabel(/账户菜单/).click()
  await page.getByText('OpsHub v1.0.2', { exact: true }).waitFor()
  await page.keyboard.press('Escape')
  await visit('/admin', '.admin-tabs', 'admin')
  await page.getByRole('tab', { name: /系统设置/ }).click()
  await page.locator('.admin-system-info .admin-info-version').getByText('v1.0.2', { exact: true }).waitFor()
  await page.locator('.admin-system-info').getByText('abc1234', { exact: true }).waitFor()
  await page.locator('.admin-system-info').getByText('go1.27.1', { exact: true }).waitFor()
  await capture('admin-system-info')
  const views = [
    ['/ansible', '.auto-history-table .ant-table-row', 'ansible'], ['/ansible?job=127', '.auto-event', 'ansible-log'],
    ['/ansible/hosts', '.ant-table-row', 'ansible-hosts'],
    ['/', '.cluster-card', 'clusters'], ['/alerts', '.ant-table-row', 'alerts'],
    ['/dashboards', '.dash-card', 'dashboards'], ['/datasources', '.ds-card', 'datasources'],
    ['/query?ds=prom&expr=up', '.ts-chart', 'query'], ['/dashboards/board', '.dash-panel', 'board'],
    ['/query?ds=es', '.es-log-row', 'es-logs'],
    ['/clusters/1/overview', '.phase-ring', 'overview'], ['/clusters/1/workloads/pods', '.ant-table-row', 'pods'],
    ['/clusters/1/diagnose', '.ant-table-row', 'diagnose-results'],
    ['/clusters/1/workloads/deployments', '.res-ns-select', 'deployments'],
  ]
  for (const width of [390, 1024]) {
    await page.setViewportSize({ width, height: 844 })
    for (const [path, selector, name] of views) {
      await visit(path, selector, name + '-' + width)
      if (name === 'query') {
        await page.getByRole('tab', { name: '表格' }).click()
        await page.locator('.query-result-card .ant-table-row').first().waitFor()
        await page.getByRole('tab', { name: '图表' }).click()
        await page.locator('.ts-chart').waitFor()
      }
    }
    if (width === 390) {
      await page.getByLabel('打开集群菜单').click()
      await page.locator('.ant-drawer').getByText('集群概览').click()
      await page.locator('.phase-ring').waitFor()
    }
  }
  data['/auth/me'].permissions = ['clusters:view', 'k8s:view']
  await visit('/clusters/1/nodes', '.ant-table-row', 'nodes-readonly')
  assert.equal(await page.locator('.ant-table-row button').filter({ hasText: '标签' }).count(), 0)
  emptyList = true
  await visit('/', '.fleet-empty', 'empty')
  data['/auth/me'].permissions = ['ansible:view', 'ansible:manage']
  await exerciseInventory({ visit, page, capture, text })
  data['/auth/me'].permissions = ['ansible:view']
  await visit('/ansible/hosts', '.ant-table-row', 'ansible-readonly')
  assert.equal(await page.locator('.oh-nav-item').count(), 1)
  for (const label of ['新建执行', '批量导入', '批量导出', '添加主机', '执行所选', '编辑', '删除', 'SSH 终端', '文件']) {
    assert.equal(await page.locator('button').filter({ hasText: label }).count(), 0, label)
  }
  await visit('/ansible?job=127', '.auto-event', 'ansible-readonly-job')
  assert.equal(await text('再次执行').count(), 0)
  assert.deepEqual(errors, [])
  console.log('PASS login, cluster search/filter/retry, overview, namespaces, metrics, diagnosis and report export, alerts (含静默过滤开关), Prometheus and Elasticsearch queries, Ansible workflows, host groups, CSV import/export and responsive layouts')
} catch (error) {
  console.error(page.url(), errors, (await page.locator('body').innerText()).slice(0, 460))
  if (shots) await page.screenshot({ path: shots + '/failed.png' })
  throw error
} finally {
  await browser.close()
}
