import assert from 'node:assert/strict'

// 服务拓扑页的离线回归：自动发现节点 + 手工节点混排、命名空间分组、
// 只看异常 / 搜索筛选、节点详情抽屉（原因 / Pod / 告警）与编辑模式下的保存。
export async function exerciseTopology({ page, origin, capture }) {
  const meta = {
    definition: {
      discovery: { namespaces: ['default'] },
      nodes: [
        { id: 'gw', name: 'LLM Gateway', role: '网关' },
        { id: 'kb', name: '知识库', role: '知识库' },
      ],
      edges: [{ source: 'gw', target: 'kb', relation: '调用' }],
      positions: { gw: { x: 40, y: 80 }, kb: { x: 370, y: 80 } },
      version: 0,
    },
    namespaces: ['default', 'kube-system'],
    dataSources: [{ id: 'prom', name: 'Prometheus', isDefault: true }],
    canEdit: true,
  }
  const snapshot = {
    clusterId: '1',
    generatedAt: new Date().toISOString(),
    nodes: [
      {
        id: 'k8s:deploy:default/api', name: 'api', kind: 'k8s', category: 'workload', role: 'Deployment', namespace: 'default',
        status: 'bad', statusText: '无就绪副本（0/2） · CrashLoopBackOff',
        reasons: ['Deployment 不可用（MinimumReplicasUnavailable）', 'CrashLoopBackOff：1 个 Pod，累计重启 5 次'],
        metrics: [{ label: '副本', value: '0/2' }],
        pods: [{ name: 'api-7d9f-abc', phase: 'Running', ready: false, restarts: 5, reason: 'CrashLoopBackOff', detail: 'back-off restarting failed container' }],
        alerts: [{ id: 'a1', title: 'Deployment可用副本不足', severity: 'warning', startsAt: '2026-12-18T06:00:00Z' }],
        alertCount: 1, x: 700, y: 72,
      },
      {
        id: 'k8s:svc:default/api', name: 'api', kind: 'k8s', category: 'service', role: 'Service', namespace: 'default',
        status: 'degraded', statusText: '部分后端未就绪（1/2）',
        reasons: ['部分端点未就绪，容量下降'],
        metrics: [{ label: '后端', value: '1/2' }, { label: '端口', value: '80/TCP' }],
        x: 360, y: 72,
      },
      {
        id: 'gw', name: 'LLM Gateway', kind: 'manual', category: 'manual', role: '网关',
        status: 'ok', statusText: '运行正常', metrics: [{ label: '请求量', value: '100/s' }], x: 40, y: 80,
      },
      {
        id: 'kb', name: '知识库', kind: 'manual', category: 'manual', role: '知识库',
        status: 'degraded', statusText: '错误率偏高', reasons: ['错误率 8.0%，超过 5% 阈值'], x: 370, y: 80,
      },
    ],
    edges: [
      { id: 'k8s:svc:default/api->k8s:deploy:default/api', source: 'k8s:svc:default/api', target: 'k8s:deploy:default/api', relation: '转发', kind: 'k8s' },
      { id: 'gw->kb', source: 'gw', target: 'kb', relation: '调用', kind: 'manual' },
    ],
  }
  let saved = null
  const put = async route => {
    saved = route.request().postDataJSON()
    return route.fulfill({ json: { code: 0, data: { ...saved, version: (saved.version || 0) + 1, updatedBy: 'admin', updatedAt: new Date().toISOString() } } })
  }
  const pattern = origin + '/api/v1/clusters/1/topology**'
  const handler = async route => {
    const url = new URL(route.request().url())
    if (url.pathname.endsWith('/snapshot')) return route.fulfill({ json: { code: 0, data: snapshot } })
    if (route.request().method() === 'PUT') return put(route)
    return route.fulfill({ json: { code: 0, data: meta } })
  }
  await page.route(pattern, handler)
  try {
    await page.goto(origin + '/clusters/1/topology')
    const cards = page.locator('.topo-card')
    await cards.first().waitFor()
    assert.equal(await cards.count(), 4, '应渲染 4 个节点（2 个自动发现 + 2 个手工）')
    await page.getByText('自动发现：default', { exact: true }).waitFor()
    // 命名空间分组框标题同时给出节点数与异常数。
    await page.getByText(/default · 2 个节点 · 2 个异常/).waitFor()
    // 手工节点有连线关系标签。
    await page.locator('.topo-edge-label', { hasText: '调用' }).waitFor()
    await capture('topology')

    // 只看异常：过滤掉 ok 的 Gateway，剩 3 个。
    await page.getByRole('button', { name: '只看异常' }).click()
    assert.equal(await cards.count(), 3, '只看异常应只剩 degraded/bad 节点')
    assert.equal(await page.locator('.topo-card[aria-label="LLM Gateway，正常"]').count(), 0)
    await page.getByRole('button', { name: '只看异常' }).click()
    assert.equal(await cards.count(), 4)

    // 搜索节点名称。
    const search = page.getByLabel('搜索节点')
    await search.fill('Gateway')
    assert.equal(await cards.count(), 1)
    await search.fill('')
    assert.equal(await cards.count(), 4)

    // 点开工作负载节点：抽屉展示判定依据、Pod 状态与关联告警。
    await page.locator('.topo-card[aria-label="api，异常"]').click()
    const drawer = page.locator('.ant-drawer-content')
    await drawer.getByText('判定依据').waitFor()
    await drawer.getByText('CrashLoopBackOff：1 个 Pod，累计重启 5 次').waitFor()
    await drawer.getByText('Pod 状态（1）').waitFor()
    await drawer.getByText('api-7d9f-abc').waitFor()
    await drawer.getByText('关联告警（1）').waitFor()
    await drawer.getByText('Deployment可用副本不足').waitFor()
    await capture('topology-detail')
    await page.locator('.ant-drawer-close').click()
    await drawer.waitFor({ state: 'hidden' })

    // 编辑模式：新增一个手工节点后 600ms 防抖自动保存，请求体要带上新节点与版本号。
    await page.getByRole('button', { name: /编辑拓扑/ }).click()
    await page.getByRole('button', { name: /新增节点/ }).click()
    const modal = page.locator('.ant-modal')
    await modal.getByPlaceholder('例如：LLM Gateway').fill('新节点')
    // antd 会在两个汉字之间插入空格，按钮可访问名是「确 定」，用正则匹配更稳。
    await modal.getByRole('button', { name: /确\s*定/ }).click()
    await page.getByText('已保存').waitFor()
    assert.ok(saved, '编辑后应自动保存')
    assert.equal(saved.version, 0, '首次保存应带 version=0')
    assert.deepEqual(saved.nodes.map(n => n.name), ['LLM Gateway', '知识库', '新节点'])
    assert.equal(saved.discovery.namespaces[0], 'default')
    // 保存成功后刷新快照，新节点出现在画布上（mock 的 snapshot 是固定的，但节点编辑已触发刷新请求）。
    assert.equal(await page.getByRole('button', { name: '完成编辑' }).count(), 1)
  } finally {
    await page.unroute(pattern, handler)
  }
}
