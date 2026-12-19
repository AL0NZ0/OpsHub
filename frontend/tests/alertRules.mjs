import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'

const yaml = `groups:
  - name: web
    interval: 1m
    rules:
      - alert: WebDown
        expr: up{job="web"} == 0
        for: 2m
        keep_firing_for: 30s
        labels:
          severity: critical
        annotations:
          summary: '实例 {{ $labels.instance }} 不可用'
`
const groups = [{ name: 'web', interval: '1m', rules: [{
  alert: 'WebDown', expr: 'up{job="web"} == 0', for: '2m', keep_firing_for: '30s', labels: { severity: 'critical' },
  annotations: { summary: '实例 {{ $labels.instance }} 不可用' },
}] }]

export async function exerciseAlertRules({ page, origin, data, capture }) {
  const path = origin + '/api/v1/alert-rules'
  const updatedAt = '2026-12-18T02:42:00Z'
  const file = {
    id: 'service', name: '应用可用性', enabled: true, datasourceId: 'prom', datasourceName: 'Prometheus', updatedAt,
    groups: [
      ...groups,
      { name: 'workloads', interval: '30s', rules: [
        { alert: 'PodRestarting', expr: 'increase(kube_pod_container_status_restarts_total[10m]) >= 3', for: '2m',
          labels: { severity: 'warning' }, annotations: { summary: '容器 {{ $labels.container }} 频繁重启' } },
        { alert: 'OutOfMemory', expr: 'increase(node_vmstat_oom_kill[5m]) > 0', labels: { severity: 'critical' } },
      ] },
    ],
    states: [
      { group: 'web', alert: 'WebDown', pending: 0, firing: 2, lastEvaluatedAt: updatedAt },
      { group: 'workloads', alert: 'PodRestarting', pending: 1, firing: 0, lastEvaluatedAt: updatedAt },
      { group: 'workloads', alert: 'OutOfMemory', pending: 0, firing: 0, lastEvaluatedAt: updatedAt },
    ],
  }
  const files = [file, { ...file, id: 'lab', name: '预发布环境', enabled: false, groups, states: [] }]
  const pattern = path + '**'
  const policy = origin + '/api/v1/alert-routing'
  const permissions = data['/auth/me'].permissions
  const viewport = page.viewportSize()
  const load = async () => {
    await page.goto(origin + '/alerts')
    await page.getByRole('tab', { name: '告警规则' }).click()
    await page.locator('.prule-file').first().waitFor()
  }
  let preview
  const simulations = []
  await page.route(policy + '**', route => {
    const req = route.request()
    const send = data => route.fulfill({ json: { code: 0, data } })
    if (req.url() === policy && req.method() === 'GET') {
      return send({ enabled: true, config: { route: { receiver: 'oncall' }, receivers: [{ name: 'oncall' }] } })
    }
    if (req.url() !== policy + '/preview') return route.fallback()
    const body = req.postDataJSON()
    simulations.push(body)
    const recipients = body.status === 'firing' ? ['值班工程师', '应用负责人'] : ['值班工程师']
    return send({ recipients, matches: [{ receiver: 'oncall', groupWait: '30s', groupInterval: '5m', repeatInterval: '4h' }] })
  })
  await page.route(pattern, async route => {
    const req = route.request()
    const send = d => route.fulfill({ json: { code: 0, data: d } })
    if (req.method() === 'GET') return send(files)
    if (req.method() === 'DELETE') return send(files.splice(0, 1))
    const body = req.postDataJSON()
    if (req.url() === path + '/convert') {
      if (body.yaml && body.yaml !== yaml) return route.fulfill({ status: 400, json: { message: '模拟规则解析错误' } })
      return send({ yaml, groups })
    }
    if (req.url() === path + '/preview') {
      preview = body
      return send({ results: [{ group: 'web', alert: 'WebDown', total: 1,
        samples: [{ labels: { instance: 'web-02', alertname: 'WebDown', severity: 'critical' }, value: '0', annotations: { summary: '实例 web-02 不可用' } }] }] })
    }
    // 单条规则的开关走 /alert-rules/:id/rules/:group/:alert，body 只有 {enabled}，
    // 不能当成整份文件的编辑处理，否则会把整个文件关掉。
    const toggle = req.url().match(/\/alert-rules\/([^/]+)\/rules\/([^/]+)\/(.+)$/)
    if (toggle) {
      const [, , group, alert] = toggle
      const decoded = decodeURIComponent(alert)
      const rest = (files[0].switches || []).filter(s => !(s.group === group && s.alert === decoded))
      if (!body.enabled) rest.push({ group, alert: decoded, enabled: false, updatedAt })
      files[0] = { ...files[0], switches: rest }
      return send(files[0])
    }
    if (req.method() === 'PUT') files[0] = { ...files[0], ...body }
    else files.unshift({ ...file, ...body, id: 'new', states: [] })
    return send(files[0])
  })
  try {
    await load()
    const list = page.locator('.prule')
    await list.getByText('触发中 2', { exact: true }).waitFor()
    const query = new URL(await list.getByText('查看趋势').first().getAttribute('href'), origin)
    assert.equal(query.searchParams.get('expr'), groups[0].rules[0].expr)
    assert.equal(query.searchParams.get('ds'), 'prom')
    await capture('alert-rules')
    const search = list.getByLabel('搜索告警规则')
    await search.fill('PodRestart')
    assert.equal(await list.locator('.prule-file').count(), 1)
    await search.clear()
    await list.getByText('导入 YAML').click()
    const editor = page.locator('.prule-editor')
    const input = editor.getByLabel('规则 YAML')
    await input.fill('wrong')
    await editor.getByText('图形化').click()
    await editor.getByText('模拟规则解析错误').waitFor()
    assert.equal(await input.inputValue(), 'wrong')
    await input.clear()
    await editor.locator('input[type=file]').setInputFiles({ name: 'web.yaml', mimeType: 'text/yaml', buffer: Buffer.from(yaml) })
    await editor.locator('input[value="web"]').waitFor()
    await editor.getByText('图形化').click()
    await editor.locator('#prule-promql').waitFor()
    assert.equal(await editor.locator('#prule-promql').inputValue(), groups[0].rules[0].expr)
    await capture('alert-rule-editor')
    await editor.getByText('预览结果').click()
    await page.getByText('实例 web-02 不可用').waitFor()
    assert.deepEqual(preview, { datasourceId: 'prom', groups: [{ ...groups[0], labels: {} }] })
    assert.equal(files.length, 2)
    assert.equal(simulations.length, 0)
    await page.getByText('模拟收件人').click()
    await page.getByText('预计通知 值班工程师、应用负责人').waitFor()
    await capture('alert-rule-preview')
    await page.locator('.prule-sample').getByText('恢复', { exact: true }).click()
    await page.getByText('预计通知 值班工程师', { exact: true }).waitFor()
    assert.deepEqual(simulations.map(s => s.status), ['firing', 'resolved'])
    assert.deepEqual(simulations[0].labels, { alertname: 'WebDown', instance: 'web-02', severity: 'critical', source: 'prometheus' })
    await page.locator('.ant-modal:visible .ant-modal-close').click()
    await editor.getByText('添加标签', { exact: true }).click()
    await editor.getByRole('combobox', { name: '标签键 2' }).fill('severity')
    await editor.getByText('保存规则').click()
    await editor.getByText(/键名重复/).waitFor()
    await editor.getByRole('combobox', { name: '标签键 2' }).fill('team')
    await editor.getByLabel('标签值 2').fill('web')
    await editor.getByText('保存规则').click()
    const row = list.locator('.prule-file').first()
    await row.locator('.prule-toggle strong').getByText('web', { exact: true }).waitFor()
    assert.equal(files[0].enabled, false)
    assert.equal(files[0].groups[0].rules[0].labels.team, 'web')
    // 文件级开关在 header 里；规则级开关在 .prule-switch 里，按结构区分最稳，
    // 因为文件名会随编辑变化。
    await row.locator('header').getByRole('switch').click()
    await page.locator('.ant-modal-confirm .ant-btn-primary').click()
    await row.getByText('已启用', { exact: true }).waitFor()
    assert.equal(files[0].updatedAt, updatedAt)

    // 单条规则的开关：只影响这一条，不发确认框、不动 updatedAt，也不进规则 YAML。
    // 第一条规则是 web 组的 WebDown，与文件开关同一个卡片里，靠 .prule-switch 区分。
    const ruleSwitch = row.locator('.prule-switch').first().getByRole('switch')
    const before = files[0].updatedAt
    await ruleSwitch.click()
    await row.getByText('已单独停用，不参与评估').waitFor()
    assert.equal(files[0].updatedAt, before, '单条开关不应改动规则文件版本')
    assert.deepEqual(files[0].switches, [{ group: 'web', alert: 'WebDown', enabled: false, updatedAt }])
    assert.ok(!JSON.stringify(files[0].groups).includes('switches'), '开关不能写进规则 YAML')
    await ruleSwitch.click()
    await ruleSwitch.waitFor()
    assert.deepEqual(files[0].switches, [])
    const download = page.waitForEvent('download')
    await row.getByText('导出 YAML').click()
    assert.equal(await readFile(await (await download).path(), 'utf8'), yaml)
    await row.getByText(/删\s*除/).click()
    await page.locator('.ant-modal-confirm .ant-btn-primary').click()
    await row.locator('.prule-toggle strong').getByText(file.name).waitFor()
    assert.equal(files.length, 2)
    await load()
    await page.setViewportSize({ width: 390, height: 844 })
    await capture('alert-rules-390')
    await list.getByText('新增规则').click()
    await editor.getByText('阈值生成器').waitFor()
    await capture('alert-rule-editor-390')
    await editor.getByText('阈值生成器').click()
    await page.getByLabel('指标或计算表达式').fill('avg(up)')
    await page.getByRole('spinbutton', { name: '阈值' }).fill('0.5')
    await page.getByText('应用条件').click()
    assert.equal(await editor.locator('#prule-promql').inputValue(), '(avg(up)) > 0.5')
    await editor.getByText('添加组', { exact: true }).click()
    assert.equal(await editor.locator('#prule-promql').inputValue(), '')
    await editor.getByText('组内添加规则').click()
    assert.equal(await editor.locator('.prule-child').count(), 3)
    await editor.locator('.prule-child').first().click()
    assert.equal(await editor.locator('#prule-promql').inputValue(), '(avg(up)) > 0.5')
    await page.setViewportSize(viewport)
    data['/auth/me'].permissions = ['alerts:view', 'alerts:manage']
    await load()
    assert.equal(await list.getByText('导入 YAML').count(), 0)
    assert.equal(await list.getByRole('switch').count(), 0)
    assert.equal(await list.getByText('查看趋势').count(), 0)
    assert.equal(await list.getByText('导出 YAML').count(), 2)
  } finally {
    data['/auth/me'].permissions = permissions
    await page.setViewportSize(viewport)
    await page.unroute(pattern)
    await page.unroute(policy + '**')
  }
}
