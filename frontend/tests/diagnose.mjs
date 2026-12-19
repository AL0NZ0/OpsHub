import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'

const path = '/clusters/1/k8s/diagnose'
const minutesAgo = m => new Date(Date.now() - m * 60000).toISOString()
const crash = {
  severity: 'critical', category: 'Pod', kind: 'Pod', namespace: 'blue', name: 'api-1', resource: 'Pod/blue/api-1',
  node: 'worker-01', container: 'api', objectUID: 'pod-uid-1', message: '反复崩溃重启 · CrashLoopBackOff',
  evidence: '容器 api · 重启 12 次 · 上次退出 exitCode=137 · OOMKilled',
  suggestion: '核对容器内存峰值与 limits.memory，结合节点内存压力和上次日志排查。',
  events: [
    { reason: 'BackOff', count: 29, source: 'kubelet', lastSeen: minutesAgo(1) },
    { reason: 'Unhealthy', count: 6, source: 'kubelet', lastSeen: minutesAgo(4) },
  ],
}
const report = {
  namespace: '', generatedAt: minutesAgo(1), durationMs: 803, skipped: [], recentWarnings: 3,
  summary: { total: 6, critical: 2, warning: 3, info: 1 },
  checks: [
    ['Event', 24, 1], ['Pod', 250, 2], ['Deployment', 37, 1], ['StatefulSet', 6, 0],
    ['DaemonSet', 4, 0], ['Job', 12, 0], ['PVC', 9, 1], ['Node', 18, 1], ['PV', 8, 0],
  ].map(([kind, scanned, issues]) => ({ kind, scanned, issues })),
  items: [
    crash,
    {
      severity: 'critical', category: 'Workload', kind: 'Deployment', namespace: 'green', name: 'gateway', resource: 'Deployment/green/gateway',
      message: 'Deployment 发布超时', evidence: 'Progressing=False · ProgressDeadlineExceeded',
      suggestion: '检查新 ReplicaSet 和对应 Pod 的启动事件、镜像拉取及就绪探针。',
    },
    {
      severity: 'warning', category: 'Node', kind: 'Node', name: 'worker-02', resource: 'Node/worker-02',
      message: '节点磁盘压力', evidence: 'DiskPressure=True · KubeletHasDiskPressure',
      suggestion: '检查 nodefs、imagefs 的空间和 inode 使用量，核对 kubelet 驱逐事件。',
    },
    {
      severity: 'warning', category: 'Storage', kind: 'PVC', namespace: 'blue', name: 'data-0', resource: 'PVC/blue/data-0',
      message: 'PVC 未绑定', evidence: 'phase=Pending', suggestion: '核对 StorageClass 和动态制备事件。',
    },
    {
      severity: 'warning', category: 'Pod', kind: 'Pod', namespace: 'green', name: 'web-2', resource: 'Pod/green/web-2',
      node: 'worker-03', container: 'web', message: '镜像拉取失败 · ImagePullBackOff', evidence: '容器 web · 重启 0 次',
      suggestion: '核对镜像仓库、标签和 imagePullSecrets，并检查节点到仓库的网络。',
    },
    {
      severity: 'info', category: 'Event', kind: 'Pod', namespace: 'default', name: 'index-0', resource: 'Pod/default/index-0',
      message: '近期 Warning · FailedScheduling', evidence: '最近记录 FailedScheduling · 累计 3 次',
      suggestion: '到事件中心核对时间和来源，确认该对象是否已恢复或被替换。',
      events: [{ reason: 'FailedScheduling', count: 3, source: 'default-scheduler', lastSeen: minutesAgo(42) }],
    },
  ],
}

export async function exerciseDiagnosis({ page, capture, text, data }) {
  const reload = page.getByRole('button', { name: '重新巡检' })
  const scope = page.getByRole('button', { name: '检查范围' })
  const rows = page.locator('.ant-table-row:visible')
  const crashRow = rows.filter({ hasText: 'CrashLoopBackOff' })
  const drawer = page.locator('.ant-drawer:visible')
  async function closeDrawer() {
    await drawer.locator('.ant-drawer-close').click()
    await drawer.waitFor({ state: 'hidden' })
  }
  data[path] = report
  await reload.click()
  await crashRow.waitFor()
  assert.equal(await text('巡检未完成').count(), 0)
  assert.equal(await rows.count(), report.items.length)
  await capture('diagnose-results')

  await crashRow.getByRole('button', { name: '诊断详情' }).click()
  await drawer.getByText(crash.evidence).waitFor()
  await drawer.getByText(crash.suggestion).waitFor()
  await drawer.getByText('Unhealthy').waitFor()
  assert.match(await drawer.innerText(), /kubelet/)
  await capture('diagnose-detail')
  const eventLink = await drawer.getByRole('link', { name: /事件中心/ }).getAttribute('href')
  const logRequest = page.waitForRequest(req => new URL(req.url()).pathname.endsWith('/pods/blue/api-1/logs'))
  await drawer.getByRole('button', { name: '容器日志' }).click()
  assert.equal(new URL((await logRequest).url()).searchParams.get('container'), crash.container)
  await page.locator('.log-view').filter({ hasText: '应用已就绪' }).waitFor()
  await drawer.filter({ has: page.locator('.log-view') }).last().locator('.ant-drawer-close').last().click()
  await page.locator('.log-view').waitFor({ state: 'hidden' })
  await closeDrawer()

  const severe = page.locator('.stat-grid').getByRole('button', { name: /严重/ })
  await severe.click()
  assert.equal(await rows.count(), report.summary.critical)
  const search = page.getByLabel('搜索关键字')
  await search.fill('OOMKilled')
  await crashRow.waitFor()
  assert.equal(await rows.count(), 1)
  const download = page.waitForEvent('download')
  await page.getByRole('button', { name: '导出报告' }).click()
  const exported = JSON.parse(await readFile(await (await download).path(), 'utf8'))
  assert.deepEqual(exported.items.map(item => item.resource), [crash.resource])
  assert.deepEqual(exported.items[0].events, crash.events)
  await search.clear()
  await severe.click()
  await search.fill('DiskPressure')
  await rows.filter({ hasText: '节点磁盘压力' }).waitFor()
  assert.equal(await rows.count(), 1)
  await search.clear()

  const clean = {
    ...report, items: [], recentWarnings: 0, summary: { total: 0, critical: 0, warning: 0, info: 0 },
    checks: report.checks.map(check => ({ ...check, issues: 0 })),
  }
  data[path] = {
    ...report, generatedAt: minutesAgo(0), items: [{ ...crash, objectUID: 'pod-uid-2' }, report.items[1]],
    summary: { total: 2, critical: 2, warning: 0, info: 0 },
    checks: report.checks.map(check => ({ ...check, issues: ['Pod', 'Deployment'].includes(check.kind) ? 1 : 0 })),
  }
  await reload.click()
  await text('新增 1 项').waitFor()
  await text('持续 1 项').waitFor()
  await text('本次未见 4 项').waitFor()
  await page.getByRole('button', { name: '查看变化' }).click()
  await drawer.getByText('节点磁盘压力').waitFor()
  await drawer.getByText('UID pod-uid-2').waitFor()
  await drawer.getByText('UID pod-uid-1').waitFor()
  assert.equal(await drawer.locator('.ant-table-row').count(), 5)
  await capture('diagnose-changes')
  await closeDrawer()
  data[path] = {
    ...clean, skipped: ['Job'],
    checks: clean.checks.map(check => check.kind === 'Job' ? { ...check, scanned: 0, error: '缺少 list 权限' } : check),
  }
  await reload.click()
  await text('巡检未完成').waitFor()
  assert.equal(await page.locator('.diag-diff').count(), 0)
  assert.equal(await text('巡检通过').count(), 0)
  await scope.click()
  await drawer.getByText('缺少 list 权限').first().waitFor()
  await capture('diagnose-scope')
  await closeDrawer()
  data[path] = clean
  await reload.click()
  await text('巡检通过').waitFor()
  assert.equal(await page.locator('.diag-diff').count(), 0)
  assert.equal(await text('巡检未完成').count(), 0)
  data[path] = { ...report, summary: { ...report.summary, info: 301, total: 306 } }
  await reload.click()
  await page.getByText(/共发现 306 项/).waitFor()
  assert.equal(await page.locator('.diag-diff').count(), 0)

  data[path] = {
    ...report, namespace: 'blue', recentWarnings: 2,
    summary: { total: 2, critical: 1, warning: 1, info: 0 },
    items: report.items.filter(item => item.namespace === 'blue'),
    checks: report.checks.filter(check => !['Node', 'PV'].includes(check.kind))
      .map(({ kind }) => ({ kind, scanned: kind === 'Event' ? 2 : 1, issues: ['Pod', 'PVC'].includes(kind) ? 1 : 0 })),
  }
  await page.locator('.diag-scope .ant-select-selector').click()
  const scoped = page.waitForRequest(req => {
    const url = new URL(req.url())
    return req.method() === 'GET' && url.pathname.endsWith(path) && url.searchParams.get('namespace') === 'blue'
  })
  await page.locator('.ant-select-item-option[title="blue"]').click()
  await scoped
  await page.getByText(/已完成 7 \/ 7 项检查/).waitFor()
  await crashRow.waitFor()
  assert.equal(await rows.count(), 2)
  assert.equal(await page.locator('.diag-diff').count(), 0)
  data[path] = {
    ...clean, namespace: 'blue',
    checks: data[path].checks.map(({ kind }) => ({ kind, scanned: 0, issues: 0 })),
  }
  await reload.click()
  await text('当前范围没有可检查的资源').waitFor()
  assert.equal(await text('巡检通过').count(), 0)
  const eventRequest = page.waitForRequest(req => new URL(req.url()).pathname.endsWith('/k8s/events'))
  await page.goto(new URL(eventLink, page.url()).href)
  const eventParams = new URL((await eventRequest).url()).searchParams
  assert.equal(eventParams.get('namespace'), crash.namespace)
  assert.equal(eventParams.get('type'), 'Warning')
  assert.equal(eventParams.get('objectUID'), crash.objectUID)
  await page.locator('.ant-tag').filter({ hasText: crash.objectUID }).locator('.ant-tag-close-icon').click()
  assert.equal(new URL(page.url()).searchParams.has('objectUID'), false)
  data[path] = report // Also exercise a populated list at tablet and phone widths.
}
