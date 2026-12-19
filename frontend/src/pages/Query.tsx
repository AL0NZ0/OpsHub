import { useRemote } from '../hooks'
import LoadError from '../components/LoadError'
import { Suspense, useEffect } from 'react'
import { useNavigate, useSearchParams } from 'react-router-dom'
import { Button, Empty, Select, Spin } from 'antd'
import { ApiOutlined, DatabaseOutlined, PlusOutlined } from '@ant-design/icons'
import { DATASOURCES_EVENT, datasourceApi } from '../api'
import { dsTypeMeta } from '../dsMeta'
import { can } from '../auth'
import PromWorkbench from '../components/PromWorkbench'
import { lazyWithRetry as lazy } from '../lazyWithRetry'

const EsWorkbench = lazy(() => import('../components/EsWorkbench'))
const LokiWorkbench = lazy(() => import('../components/LokiWorkbench'))

/** 按数据源类型挂载工作台，切换类型时移除上一工作台的查询参数。 */
export default function Query() {
  const nav = useNavigate()
  const [sp, setSp] = useSearchParams()
  const result = useRemote('datasources', datasourceApi.list)
  const { loading, reload: load, error: err } = result
  const sources = result.data || []
  const canViewSources = can('datasources:view')
  const canManage = can('datasources:manage')
  useEffect(() => {
    window.addEventListener(DATASOURCES_EVENT, load)
    return () => window.removeEventListener(DATASOURCES_EVENT, load)
  }, [load])

  const urlDs = sp.get('ds') || ''
  const implicitProm = !urlDs && sp.has('expr') && sources.find(s => s.type === 'prometheus')
  const current = sources.find((s) => s.id === urlDs) || implicitProm || sources.find((s) => s.isDefault) || sources[0] || null
  const isES = current?.type === 'elasticsearch'
  const isLoki = current?.type === 'loki'
  const isLog = isES || isLoki

  // 把实际选中的默认数据源写回 URL，便于刷新 / 分享
  useEffect(() => {
    if (current && sp.get('ds') !== current.id) {
      const next = new URLSearchParams(isLog ? undefined : sp)
      next.set('ds', current.id)
      setSp(next, { replace: true })
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [current?.id])

  const selectDs = (id: string) => {
    const next = new URLSearchParams(sources.find(s => s.id === id)?.type === current?.type ? sp : undefined)
    next.set('ds', id)
    setSp(next, { replace: true })
  }

  return (
    <div>
      <div className="page-head">
        <div>
          <h2 className="page-title">
            数据查询 <span className="page-kind">Query</span>
          </h2>
          <div className="page-desc">{isES
            ? '按时间和字段检索 Elasticsearch 日志，查看日志分布和原始记录。'
            : isLoki ? '按时间、标签和关键词检索 Loki 日志，查看日志分布和原始记录。'
              : current ? '用 PromQL 查看指标趋势或瞬时值，支持框选缩放和导出 CSV。' : '选择数据源查询指标或日志。'}</div>
        </div>
        <div className="toolbar">
          {sources.length > 0 && (
            <Select
              style={{ width: 320 }}
              value={current?.id}
              onChange={selectDs}
              showSearch
              optionFilterProp="label"
              prefix={<DatabaseOutlined style={{ color: '#86909c' }} />}
              options={sources.map((s) => ({
                value: s.id,
                label: `${s.name}${s.isDefault ? ' · 默认' : ''} · ${dsTypeMeta(s.type).label}`,
              }))}
              aria-label="选择数据源"
            />
          )}
          {canViewSources && (
            <Button icon={<ApiOutlined />} onClick={() => nav('/datasources')}>
              {canManage ? '管理数据源' : '查看数据源'}
            </Button>
          )}
        </div>
      </div>

      <LoadError {...result} />
      {loading && sources.length === 0 ? (
        <div className="page-card" style={{ textAlign: 'center', padding: 72 }}>
          <Spin />
        </div>
      ) : err && !sources.length ? null : !current ? (
        <div className="page-card">
          <div className="query-no-ds">
            <Empty
              image={Empty.PRESENTED_IMAGE_SIMPLE}
              description={
                <div>
                  <div style={{ fontSize: 15, color: '#1d2129', fontWeight: 500, marginBottom: 4 }}>还没有配置数据源</div>
                  <div style={{ fontSize: 12, color: '#86909c' }}>{canManage ? '接入 Prometheus 查询指标，或接入 Elasticsearch / Loki 检索日志。' : '请联系管理员接入 Prometheus、Elasticsearch 或 Loki。'}</div>
                </div>
              }
            >
              {canManage && (
                <div className="toolbar" style={{ justifyContent: 'center' }}>
                  <Button type="primary" icon={<PlusOutlined />} onClick={() => nav('/datasources?create=1&type=prometheus')}>接入 Prometheus</Button>
                  <Button icon={<PlusOutlined />} onClick={() => nav('/datasources?create=1&type=elasticsearch')}>接入 Elasticsearch</Button>
                  <Button icon={<PlusOutlined />} onClick={() => nav('/datasources?create=1&type=loki')}>接入 Loki</Button>
                </div>
              )}
            </Empty>
          </div>
        </div>
      ) : current.type === 'prometheus' ? (
        <PromWorkbench key={current.id} ds={current} />
      ) : isES ? (
        <Suspense fallback={<div className="page-card page-loading"><Spin /></div>}>
          <EsWorkbench key={`${current.id}/${current.updatedAt}`} ds={current} />
        </Suspense>
      ) : isLoki ? (
        <Suspense fallback={<div className="page-card page-loading"><Spin /></div>}>
          <LokiWorkbench key={`${current.id}/${current.updatedAt}`} ds={current} />
        </Suspense>
      ) : (
        <div className="page-card">
          <div className="query-no-ds">
            <Empty description={`不支持查询 ${dsTypeMeta(current.type).label} 类型的数据源`} />
          </div>
        </div>
      )}
    </div>
  )
}
