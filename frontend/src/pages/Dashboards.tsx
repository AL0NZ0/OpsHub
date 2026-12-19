import { useRemote } from '../hooks'
import LoadError from '../components/LoadError'
import { can } from '../auth'
import { useEffect, useMemo, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { Button, Drawer, Empty, Form, Input, Modal, Popconfirm, Select, Spin, Tabs, Tag, Upload, message } from 'antd'
import {
  ApiOutlined,
  DeleteOutlined,
  DownloadOutlined,
  EditOutlined,
  FolderOutlined,
  ImportOutlined,
  LineChartOutlined,
  ReloadOutlined,
  SearchOutlined,
  UploadOutlined,
} from '@ant-design/icons'
import dayjs from 'dayjs'
import { dashboardApi, datasourceApi, grafanaApi, type DashboardMeta } from '../api'
import type { GrafanaDashboard, GrafanaInstance } from '../api/types'
import { request } from '../api/client'
import { countPanels, parseDashboardImport, type GfDashboard } from '../grafanaCompat'
import { GrafanaManager } from './GrafanaManage'

function downloadJsonBlob(blob: Blob, filename: string) {
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = filename
  document.body.appendChild(a)
  a.click()
  a.remove()
  window.setTimeout(() => URL.revokeObjectURL(url), 1500)
}

export default function Dashboards() {
  const nav = useNavigate()
  const boards = useRemote('dashboards', dashboardApi.list)
  const sources = useRemote('datasources', datasourceApi.list)
  const list = boards.data || []
  const dsList = (sources.data || []).filter(ds => ds.type === 'prometheus')
  const loading = boards.loading || sources.loading
  const load = () => { void boards.reload(); void sources.reload() }
  const [kw, setKw] = useState('')
  const canManage = can('dashboards:manage')

  // 导入弹窗
  const [importOpen, setImportOpen] = useState(false)
  const [importTab, setImportTab] = useState('paste')
  const [pasteText, setPasteText] = useState('')
  const [folder, setFolder] = useState('')
  const [dsChoice, setDsChoice] = useState('')
  const [importing, setImporting] = useState(false)
  // 从 Grafana 导入
  const [mgrOpen, setMgrOpen] = useState(false)
  const [instances, setInstances] = useState<GrafanaInstance[]>([])
  const [gInstId, setGInstId] = useState('')
  const [gDashList, setGDashList] = useState<GrafanaDashboard[]>([])
  const [gDashLoading, setGDashLoading] = useState(false)
  const [gDashUid, setGDashUid] = useState('')

  // 编辑元数据
  const [editTarget, setEditTarget] = useState<DashboardMeta | null>(null)
  const [editSaving, setEditSaving] = useState(false)
  const [editForm] = Form.useForm()

  const preview = useMemo(() => {
    if (!pasteText.trim()) return null
    try {
      const r = parseDashboardImport(pasteText)
      return { ok: true as const, title: r.dashboard.title || '未命名看板', panels: countPanels(r.dashboard), vars: r.dashboard.templating?.list?.length || 0, folder: r.folderTitle, err: '' }
    } catch (e: any) {
      return { ok: false as const, title: '', panels: 0, vars: 0, folder: '', err: e?.message || '解析失败' }
    }
  }, [pasteText])

  useEffect(() => {
    if (preview?.ok && preview.folder) setFolder(preview.folder)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [pasteText])

  const openImport = () => {
    setImportTab('paste')
    setPasteText('')
    setFolder('')
    setDsChoice('')
    setGDashUid('')
    setImportOpen(true)
  }

  const reloadInstances = () => {
    grafanaApi
      .list()
      .then((ins) => {
        setInstances(ins || [])
        setGInstId((prev) => (prev && ins.some((i) => i.id === prev) ? prev : (ins.find((i) => i.isDefault) || ins[0])?.id || ''))
      })
      .catch(() => setInstances([]))
  }

  useEffect(() => {
    if (!importOpen) return
    reloadInstances()
  }, [importOpen])

  useEffect(() => {
    if (!importOpen || !gInstId) return
    let alive = true
    setGDashLoading(true)
    setGDashList([])
    grafanaApi
      .dashboards(gInstId)
      .then((r) => alive && setGDashList(r.items || []))
      .catch(() => alive && setGDashList([]))
      .finally(() => alive && setGDashLoading(false))
    return () => {
      alive = false
    }
  }, [importOpen, gInstId])

  const doImport = async (payload: { dashboard: GfDashboard; folder: string; source: string }, overwrite = false) => {
    setImporting(true)
    try {
      const res = await dashboardApi.importDash({
        dashboard: payload.dashboard,
        folder: payload.folder,
        source: payload.source,
        datasourceId: dsChoice || undefined,
        overwrite,
      })
      message.success('看板导入成功')
      setImportOpen(false)
      setPasteText('')
      nav(`/dashboards/${res.id}`)
    } catch (e: any) {
      if (e?.status === 409) {
        Modal.confirm({
          title: '已存在相同 uid 的看板',
          content: `${e.message}。覆盖后原看板内容会被本次导入替换。`,
          okText: '覆盖导入',
          cancelText: '取消',
          onOk: () => doImport(payload, true),
        })
      } else {
        message.error(e?.message || '导入失败')
      }
    } finally {
      setImporting(false)
    }
  }

  const importFromPaste = () => {
    let parsed: { dashboard: GfDashboard; folderTitle: string }
    try {
      parsed = parseDashboardImport(pasteText)
    } catch (e: any) {
      message.error(e?.message || 'JSON 解析失败')
      return
    }
    doImport({ dashboard: parsed.dashboard, folder: folder || parsed.folderTitle || '', source: 'import' })
  }

  const importFromGrafana = async () => {
    if (!gInstId || !gDashUid) {
      message.warning('请选择 Grafana 实例和看板')
      return
    }
    setImporting(true)
    try {
      const res: any = await request({
        url: `/grafana/${gInstId}/proxy/api/dashboards/uid/${encodeURIComponent(gDashUid)}`,
        timeout: 60000,
      })
      const dash: GfDashboard | undefined = res?.dashboard
      if (!dash || typeof dash !== 'object') throw new Error('Grafana 返回中没有 dashboard 内容')
      const folderTitle = String(res?.meta?.folderTitle || '')
      setImporting(false)
      await doImport({ dashboard: dash, folder: folderTitle, source: 'grafana' })
    } catch (e: any) {
      setImporting(false)
      message.error(e?.message || '从 Grafana 拉取看板失败')
    }
  }

  const doExport = async (d: DashboardMeta) => {
    try {
      const blob = await dashboardApi.exportRaw(d.id)
      downloadJsonBlob(blob instanceof Blob ? blob : new Blob([JSON.stringify(blob)], { type: 'application/json' }), `${d.uid || 'dashboard'}.json`)
    } catch (e: any) {
      message.error(e?.message || '导出失败')
    }
  }

  const doRemove = async (d: DashboardMeta) => {
    try {
      await dashboardApi.remove(d.id)
      message.success(`已删除看板「${d.title}」`)
      load()
    } catch {
      /* 已提示 */
    }
  }

  const openEdit = (d: DashboardMeta) => {
    setEditTarget(d)
    editForm.setFieldsValue({ title: d.title, folder: d.folder || '', tags: d.tags || [], description: d.description || '', datasourceId: d.datasourceId || '' })
  }

  const saveEdit = async () => {
    if (!editTarget) return
    let v: any
    try {
      v = await editForm.validateFields()
    } catch {
      return
    }
    setEditSaving(true)
    try {
      await dashboardApi.update(editTarget.id, {
        title: v.title,
        folder: v.folder || '',
        tags: v.tags || [],
        description: v.description || '',
        datasourceId: v.datasourceId || '',
      })
      message.success('看板信息已保存')
      setEditTarget(null)
      load()
    } catch {
      /* 已提示 */
    } finally {
      setEditSaving(false)
    }
  }

  const dsName = (id: string | null) => (id ? dsList.find((d) => d.id === id)?.name || '已删除的数据源' : '自动匹配')

  const filtered = useMemo(() => {
    const k = kw.trim().toLowerCase()
    if (!k) return list
    return list.filter((d) => [d.title, d.folder, d.uid, ...(d.tags || [])].join(' ').toLowerCase().includes(k))
  }, [list, kw])

  const groups = useMemo(() => {
    const m = new Map<string, DashboardMeta[]>()
    for (const d of filtered) {
      const f = d.folder || ''
      if (!m.has(f)) m.set(f, [])
      m.get(f)!.push(d)
    }
    return [...m.entries()].sort((a, b) => (a[0] === '' ? 1 : b[0] === '' ? -1 : a[0].localeCompare(b[0])) )
  }, [filtered])

  const dsOptions = [{ value: '', label: '自动匹配 Prometheus 数据源' }, ...dsList.map((d) => ({ value: d.id, label: d.name }))]

  return (
    <div>
      <div className="page-head">
        <div>
          <h2 className="page-title">
            可视化大盘 <span className="page-kind">Visual Dashboards</span>
          </h2>
          <div className="page-desc">
            从 Grafana 实例或 JSON 文件导入看板，使用已接入的数据源查看指标。
          </div>
        </div>
        <div className="toolbar">
          {canManage && (
            <Button icon={<ApiOutlined />} onClick={() => setMgrOpen(true)} className="dash-grafana-mgr-btn">
              Grafana 实例
            </Button>
          )}
          <Button icon={<ReloadOutlined />} onClick={load} loading={loading}>
            刷新
          </Button>
          {canManage && (
            <Button type="primary" icon={<ImportOutlined />} onClick={openImport} className="dash-import-btn">
              导入看板
            </Button>
          )}
        </div>
      </div>

      <div className="page-card">
        <LoadError {...boards} />
        <LoadError {...sources} />
        <div className="dash-list-toolbar">
          <Input
            allowClear
            prefix={<SearchOutlined />}
            placeholder="搜索看板名称 / 文件夹 / 标签 / uid"
            value={kw}
            onChange={(e) => setKw(e.target.value)}
            style={{ width: 320 }}
            aria-label="搜索看板"
          />
          <span className="dash-list-count">共 {list.length} 个看板{kw.trim() ? `，匹配 ${filtered.length} 个` : ''}</span>
        </div>

        {boards.error && !boards.data ? null : loading && !boards.data ? (
          <div className="dash-loading">
            <Spin />
          </div>
        ) : !list.length ? (
          <div className="dash-empty-box">
            <Empty description="还没有看板">
              <div className="dash-empty-actions">
                {canManage && (
                  <Button type="primary" icon={<ImportOutlined />} onClick={openImport}>
                    导入 Grafana 看板 JSON
                  </Button>
                )}
                <div className="dash-empty-hint">
                  支持 Grafana 导出的 <code>{'{ dashboard, meta, __inputs }'}</code> 文件、裸 dashboard JSON；也可以从已接入的 Grafana 实例中直接拉取导入
                </div>
              </div>
            </Empty>
          </div>
        ) : !filtered.length ? (
          <div className="dash-empty-box">
            <Empty description="没有匹配的看板">
              <Button size="small" onClick={() => setKw('')}>
                清除搜索
              </Button>
            </Empty>
          </div>
        ) : (
          groups.map(([folderName, items]) => (
            <div className="dash-folder-block" key={folderName || '__root'}>
              <div className="dash-folder-head">
                <FolderOutlined /> <span>{folderName || '未分组'}</span>
                <span className="dash-folder-count">{items.length}</span>
              </div>
              <div className="dash-card-grid">
                {items.map((d) => (
                  <div className="dash-card" key={d.id} data-uid={d.uid}>
                    <div className="dash-card-head">
                      <LineChartOutlined className="dash-card-icon" />
                      <div className="dash-card-title-wrap">
                        <div className="dash-card-title" title={d.title}>
                          {d.title}
                        </div>
                        <div className="dash-card-uid" title={d.uid}>
                          {d.uid}
                        </div>
                      </div>
                      <Tag className="dash-src-tag" color={d.source === 'grafana' ? 'blue' : undefined}>
                        {d.source === 'grafana' ? '来自 Grafana' : '导入'}
                      </Tag>
                    </div>
                    {d.description && (
                      <div className="dash-card-desc" title={d.description}>
                        {d.description}
                      </div>
                    )}
                    {(d.tags || []).length > 0 && (
                      <div className="dash-card-tags">
                        {(d.tags || []).slice(0, 6).map((t) => (
                          <Tag key={t}>{t}</Tag>
                        ))}
                      </div>
                    )}
                    <div className="dash-card-meta">
                      <div>
                        <span className="dash-card-meta-k">数据源</span>
                        <span>{dsName(d.datasourceId)}</span>
                      </div>
                      <div>
                        <span className="dash-card-meta-k">更新于</span>
                        <span>{dayjs(d.updatedAt).format('YYYY-MM-DD HH:mm')}</span>
                      </div>
                    </div>
                    <div className="dash-card-actions">
                      <Button type="primary" size="small" onClick={() => nav(`/dashboards/${d.id}`)}>
                        打开看板
                      </Button>
                      {canManage && (
                        <>
                          <Button size="small" icon={<EditOutlined />} onClick={() => openEdit(d)}>
                            编辑
                          </Button>
                          <Popconfirm
                            title={`删除看板「${d.title}」？`}
                            description="删除后不可恢复，可重新导入 JSON 恢复"
                            okText="删除"
                            cancelText="取消"
                            okButtonProps={{ danger: true }}
                            onConfirm={() => doRemove(d)}
                          >
                            <Button size="small" danger icon={<DeleteOutlined />}>
                              删除
                            </Button>
                          </Popconfirm>
                        </>
                      )}
                      <Button size="small" icon={<DownloadOutlined />} onClick={() => doExport(d)}>
                        导出 JSON
                      </Button>
                    </div>
                  </div>
                ))}
              </div>
            </div>
          ))
        )}
      </div>

      {/* 导入弹窗 */}
      <Modal open={importOpen} title="导入看板（Grafana 兼容 JSON）" width={760} onCancel={() => !importing && setImportOpen(false)} footer={null} destroyOnHidden>
        <Tabs
          activeKey={importTab}
          onChange={setImportTab}
          items={[
            {
              key: 'paste',
              label: '粘贴 / 上传 JSON',
              children: (
                <div className="dash-import-pane">
                  <div className="dash-import-row">
                    <Upload
                      accept=".json,application/json"
                      showUploadList={false}
                      beforeUpload={(file) => {
                        const r = new FileReader()
                        r.onload = () => setPasteText(String(r.result || ''))
                        r.onerror = () => message.error('读取文件失败')
                        r.readAsText(file)
                        return false
                      }}
                    >
                      <Button icon={<UploadOutlined />}>选择 JSON 文件</Button>
                    </Upload>
                    <span className="dash-import-tip">支持 Grafana 导出的 JSON 文件（含 dashboard / meta / __inputs）或裸 dashboard JSON</span>
                  </div>
                  <Input.TextArea
                    aria-label="看板 JSON"
                    value={pasteText}
                    onChange={(e) => setPasteText(e.target.value)}
                    rows={10}
                    placeholder="在此粘贴 Grafana 看板 JSON…"
                    className="dash-json-input"
                    spellCheck={false}
                  />
                  {preview && (
                    <div className={`dash-import-preview ${preview.ok ? 'ok' : 'bad'}`} data-ok={preview.ok ? '1' : '0'}>
                      {preview.ok ? (
                        <>
                          识别到看板「{preview.title}」 · {preview.panels} 个面板 · {preview.vars} 个变量
                          {preview.folder ? ` · 文件夹「${preview.folder}」` : ''}
                        </>
                      ) : (
                        <>无法解析：{preview.err}</>
                      )}
                    </div>
                  )}
                  <div className="dash-import-fields">
                    <div className="dash-import-field">
                      <label>文件夹（可选）</label>
                      <Input value={folder} onChange={(e) => setFolder(e.target.value)} placeholder="为空则归入「未分组」" aria-label="文件夹" />
                    </div>
                    <div className="dash-import-field">
                      <label>默认数据源</label>
                      <Select value={dsChoice} options={dsOptions} onChange={setDsChoice} popupMatchSelectWidth={false} aria-label="默认数据源" />
                    </div>
                  </div>
                  <div className="dash-import-actions">
                    <Button onClick={() => setImportOpen(false)} disabled={importing}>
                      取消
                    </Button>
                    <Button type="primary" loading={importing} disabled={!preview?.ok} onClick={importFromPaste} className="dash-import-submit">
                      导入看板
                    </Button>
                  </div>
                </div>
              ),
            },
            {
              key: 'grafana',
              label: '从 Grafana 实例导入',
              children: (
                <div className="dash-import-pane">
                  {!instances.length ? (
                    <Empty description="还没有配置 Grafana 实例">
                      <Button type="primary" onClick={() => setMgrOpen(true)}>
                        添加 Grafana 实例
                      </Button>
                    </Empty>
                  ) : (
                    <>
                      <div className="dash-import-field">
                        <label>Grafana 实例</label>
                        <Select
                          value={gInstId || undefined}
                          options={instances.map((i) => ({ value: i.id, label: `${i.name}（${i.baseUrl}）` }))}
                          onChange={(v) => {
                            setGInstId(v)
                            setGDashUid('')
                          }}
                          popupMatchSelectWidth={false}
                          aria-label="Grafana 实例"
                        />
                      </div>
                      <div className="dash-import-field">
                        <label>选择看板</label>
                        <Select
                          value={gDashUid || undefined}
                          loading={gDashLoading}
                          showSearch
                          optionFilterProp="label"
                          placeholder={gDashLoading ? '加载看板列表…' : '搜索并选择看板'}
                          options={gDashList.map((d) => ({ value: d.uid, label: `${d.title}${d.folderTitle ? ' · ' + d.folderTitle : ''}` }))}
                          onChange={setGDashUid}
                          popupMatchSelectWidth={false}
                          aria-label="Grafana 看板"
                        />
                      </div>
                      <div className="dash-import-field">
                        <label>导入后默认数据源</label>
                        <Select value={dsChoice} options={dsOptions} onChange={setDsChoice} popupMatchSelectWidth={false} aria-label="默认数据源" />
                      </div>
                      <div className="dash-import-actions">
                        <Button onClick={() => setImportOpen(false)} disabled={importing}>
                          取消
                        </Button>
                        <Button type="primary" icon={<ImportOutlined />} loading={importing} disabled={!gDashUid} onClick={importFromGrafana} className="dash-import-submit">
                          从 Grafana 导入
                        </Button>
                      </div>
                      <div className="dash-import-tip">通过 OpsHub 已配置的 Grafana Token 以只读方式拉取看板 JSON（不修改 Grafana 上的看板）。</div>
                    </>
                  )}
                </div>
              ),
            },
          ]}
        />
      </Modal>

      {/* Grafana 实例管理（供「从 Grafana 实例导入」使用） */}
      <Drawer
        title="Grafana 实例"
        width={880}
        open={mgrOpen}
        onClose={() => {
          setMgrOpen(false)
          reloadInstances()
        }}
        destroyOnClose
      >
        <GrafanaManager onChanged={reloadInstances} />
      </Drawer>

      {/* 编辑元数据弹窗 */}
      <Modal
        open={!!editTarget}
        title={`编辑看板信息${editTarget ? ' · ' + editTarget.title : ''}`}
        onCancel={() => !editSaving && setEditTarget(null)}
        onOk={saveEdit}
        confirmLoading={editSaving}
        okText="保存"
        cancelText="取消"
        destroyOnHidden
        width={520}
      >
        <Form form={editForm} layout="vertical" className="dash-edit-form">
          <Form.Item name="title" label="标题" rules={[{ required: true, message: '请输入标题' }]}>
            <Input maxLength={200} />
          </Form.Item>
          <Form.Item name="folder" label="文件夹">
            <Input placeholder="为空则归入「未分组」" />
          </Form.Item>
          <Form.Item name="tags" label="标签">
            <Select mode="tags" placeholder="输入后回车添加标签" open={false} />
          </Form.Item>
          <Form.Item name="description" label="说明">
            <Input.TextArea rows={2} maxLength={500} />
          </Form.Item>
          <Form.Item name="datasourceId" label="默认数据源">
            <Select options={dsOptions} popupMatchSelectWidth={false} />
          </Form.Item>
        </Form>
      </Modal>
    </div>
  )
}
