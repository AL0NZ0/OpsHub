import { useRemote } from '../hooks'
import { Descriptions, Drawer, Empty, Spin, Table, Tag } from 'antd'
import { k8sApi } from '../api'
import { fmtBytes, fmtMilli, fmtTime, podPhaseColor } from '../utils'
import CopyButton from './CopyButton'

interface BaseProps {
  open: boolean
  onClose: () => void
  clusterId: string
}

function LabelTags({ map }: { map?: Record<string, string> }) {
  const entries = Object.entries(map || {})
  if (!entries.length) return <span style={{ color: '#86909c' }}>-</span>
  return (
    <div style={{ display: 'flex', flexWrap: 'wrap', gap: 4 }}>
      {entries.map(([k, v]) => (
        <Tag key={k} style={{ marginInlineEnd: 0, maxWidth: '100%', whiteSpace: 'normal', wordBreak: 'break-all' }}>
          {k}={v}
        </Tag>
      ))}
    </div>
  )
}

// ---------------- Pod ----------------

/** 容器状态标签：把 state（生命周期）、reason（终止/等待原因）、exitCode 合并为一个明确状态，避免多个标签互相矛盾。 */
function ContainerStateTag({ st }: { st: any }) {
  if (st.state === 'terminated') {
    const code = typeof st.exitCode === 'number' ? st.exitCode : 0
    const ok = code === 0
    const title = `容器状态：terminated${st.reason ? ' · 原因：' + st.reason : ''} · 退出码：${code}`
    return (
      <Tag color={ok ? 'success' : 'error'} title={title}>
        {ok ? '已完成' : st.reason || '已终止'} · exit {code}
      </Tag>
    )
  }
  if (st.state === 'waiting') {
    return <Tag color="gold" title={st.message || undefined}>等待中{st.reason ? ` · ${st.reason}` : ''}</Tag>
  }
  if (st.state === 'running') return <Tag color="green">运行中</Tag>
  return <Tag>{st.state || 'unknown'}</Tag>
}

function ImageCell({ image, okMsg }: { image?: string; okMsg: string }) {
  if (!image) return <span style={{ color: '#86909c' }}>-</span>
  return (
    <div className="image-cell">
      <span className="mono image-cell-text">{image}</span>
      <CopyButton text={image} okMsg={okMsg} tooltip="复制镜像" />
    </div>
  )
}

export function PodDetailDrawer({ open, onClose, clusterId, ns, name }: BaseProps & { ns: string; name: string }) {
  const { data, loading, error } = useRemote(open ? [clusterId, ns, name].join('/') : null, signal => k8sApi.podDetail(clusterId, ns, name, signal), 3)
  const disp = data?.displayStatus || data?.phase || ''
  const events = data?.events || []
  const containers = data?.containers || []
  const initContainers = data?.initContainers || []
  const statuses = data?.containerStatuses || []
  const initStatuses = data?.initContainerStatuses || []
  // 初始化容器 + 业务容器统一展示；每个容器一张卡片，合并状态、镜像、运行配置与环境变量，避免重复表格
  const defs = [
    ...initContainers.map((c: any) => ({ ...c, kind: '初始化', kindColor: 'purple' })),
    ...containers.map((c: any) => ({ ...c, kind: '业务', kindColor: 'blue' })),
  ]
  const allStatuses = [
    ...initStatuses.map((c: any) => ({ ...c, kind: '初始化' })),
    ...statuses.map((c: any) => ({ ...c, kind: '业务' })),
  ]
  const images: string[] = Array.from(
    new Set(
      [...(data?.images || []), ...defs.map((c: any) => c.image)].filter((x: any) => typeof x === 'string' && x.trim() !== ''),
    ),
  )
  const statusByName = new Map<string, any>()
  for (const st of allStatuses) statusByName.set(`${st.kind}/${st.name}`, st)
  return (
    <Drawer
      open={open}
      onClose={onClose}
      width={880}
      title={`Pod 详情 · ${ns}/${name}`}
      destroyOnClose
      extra={
        data && images.length > 0 ? (
          <CopyButton
            text={images.join('\n')}
            okMsg={`已复制 ${images.length} 个镜像`}
            tooltip="复制全部镜像（每行一个）"
            type="default"
            size="middle"
          >
            复制全部镜像
          </CopyButton>
        ) : undefined
      }
    >
      {loading ? (
        <div style={{ textAlign: 'center', padding: 80 }}>
          <Spin />
        </div>
      ) : error ? (
        <Empty description={error} />
      ) : data ? (
        <>
          <Descriptions bordered size="small" column={2} items={descriptionItems([
            ['名称', name], ['命名空间', data.namespace],
            [
              '状态',
              <Tag color={podPhaseColor(disp)} title={data.phase && data.phase !== disp ? `Pod 阶段：${data.phase}` : undefined}>
                {disp}
                {data.reason && data.reason !== disp ? ` · ${data.reason}` : ''}
              </Tag>,
            ],
            ['就绪', data.status], ['Pod IP', data.podIP || '-'], ['节点', data.node || '-'],
            ['宿主机 IP', data.hostIP || '-'], ['QoS', data.qos || '-'],
            ['所属控制器', data.owner || '-'], ['ServiceAccount', data.serviceAccount || '-'],
            ['创建时间', fmtTime(data.createdAt)], ['标签', <LabelTags map={data.labels} />],
          ])} />
          <div className="section-title">容器（{defs.length}）</div>
          {defs.length === 0 ? (
            <div className="empty-hint">暂无容器</div>
          ) : (
            <div className="pod-container-list">
              {defs.map((ct: any) => {
                const st = statusByName.get(`${ct.kind}/${ct.name}`)
                const envRows = [
                  ...(ct.env || []).map((e: any) => ({
                    key: `env:${e.name}`,
                    name: e.name,
                    value: e.value || '',
                    source: e.source || '',
                    ref: e.ref || '',
                  })),
                  ...(ct.envFrom || []).map((e: any, i: number) => ({
                    key: `envfrom:${i}`,
                    name: `${e.prefix || ''}*`,
                    value: '',
                    source: `envFrom${e.source ? ' ' + e.source : ''}`,
                    ref: e.ref || '',
                  })),
                ]
                const detailText =
                  st?.state === 'running'
                    ? st.detail
                      ? fmtTime(st.detail)
                      : ''
                    : st?.state === 'waiting'
                      ? st.message
                        ? `${st.reason ? st.reason + '：' : ''}${st.message}`
                        : st.reason || st.detail || ''
                      : st?.state === 'terminated'
                        ? st.message || ''
                        : ''
                return (
                  <div className="pod-container-card" key={`${ct.kind}/${ct.name}`}>
                    <div className="pod-container-head">
                      <Tag color={ct.kindColor} style={{ marginInlineEnd: 0 }}>{ct.kind}</Tag>
                      <span className="pod-container-name">{ct.name}</span>
                      {st ? (
                        <>
                          {st.state === 'running' && <Tag color={st.ready ? 'success' : 'default'}>就绪 {st.ready ? '是' : '否'}</Tag>}
                          <ContainerStateTag st={st} />
                          <span className="pod-container-muted">重启 {st.restartCount}</span>
                        </>
                      ) : (
                        <span className="pod-container-muted">尚未创建容器状态</span>
                      )}
                    </div>
                    <div className="pod-container-row">
                      <span className="pod-container-label">镜像</span>
                      <div className="pod-container-body">
                        <ImageCell image={ct.image} okMsg={`已复制镜像：${ct.name}`} />
                        {st?.imageID && (
                          <div className="pod-image-id mono">
                            <span className="pod-image-id-label">镜像 ID</span>
                            <span className="pod-image-id-text">{st.imageID}</span>
                            <CopyButton text={st.imageID} okMsg="已复制镜像 ID" tooltip="复制镜像 ID" />
                          </div>
                        )}
                      </div>
                    </div>
                    {detailText && (
                      <div className="pod-container-row">
                        <span className="pod-container-label">{st.state === 'running' ? '启动时间' : st.state === 'waiting' ? '等待原因' : '退出信息'}</span>
                        <div className="pod-container-body pod-container-note">{detailText}</div>
                      </div>
                    )}
                    <div className="pod-container-row">
                      <span className="pod-container-label">运行配置</span>
                      <div className="pod-container-body pod-def-meta">
                        <span><i>拉取策略</i>{ct.imagePullPolicy || '-'}</span>
                        <span><i>端口</i>{ct.ports?.length ? ct.ports.join(', ') : '-'}</span>
                        <span><i>CPU 请求/限制</i>{ct.cpuRequest || '-'} / {ct.cpuLimit || '-'}</span>
                        <span><i>内存 请求/限制</i>{ct.memRequest || '-'} / {ct.memLimit || '-'}</span>
                      </div>
                    </div>
                    <div className="pod-env-block">
                      <div className="pod-env-title">环境变量（{envRows.length}）</div>
                      {envRows.length === 0 ? (
                        <div className="pod-container-muted">未配置环境变量</div>
                      ) : (
                        <div className="pod-env-wrap">
                          <Table
                            size="small"
                            rowKey="key"
                            pagination={false}
                            dataSource={envRows}
                            columns={[
                              {
                                title: '变量名',
                                dataIndex: 'name',
                                width: 200,
                                render: (v: string) => <span className="mono env-name">{v}</span>,
                              },
                              {
                                title: '值 / 来源',
                                dataIndex: 'value',
                                render: (v: string, r: any) =>
                                  r.source ? (
                                    <span className="pod-env-source">
                                      <Tag style={{ marginInlineEnd: 6 }}>{r.source}</Tag>
                                      <span className="mono">{r.ref || '-'}</span>
                                    </span>
                                  ) : (
                                    <div className="pod-env-literal">
                                      <span className="mono pod-env-value">{v === '' ? '（空字符串）' : v}</span>
                                      {v !== '' && (
                                        <CopyButton
                                          text={v}
                                          okMsg={`已复制环境变量 ${r.name}`}
                                          tooltip="复制变量值"
                                        />
                                      )}
                                    </div>
                                  ),
                              },
                            ]}
                          />
                        </div>
                      )}
                    </div>
                  </div>
                )
              })}
            </div>
          )}
          {(data.volumes || []).length > 0 && (
            <>
              <div className="section-title">存储卷</div>
              <Table
                size="small"
                rowKey="name"
                pagination={false}
                dataSource={data.volumes}
                columns={[
                  { title: '卷名', dataIndex: 'name' },
                  { title: '来源', dataIndex: 'source' },
                ]}
              />
            </>
          )}
          <div className="section-title">相关事件</div>
          <Table
            size="small"
            rowKey={(_, i) => String(i)}
            pagination={false}
            dataSource={events}
            locale={{ emptyText: '暂无事件' }}
            columns={[
              { title: '类型', dataIndex: 'type', width: 90, render: (v) => <Tag color={v === 'Warning' ? 'red' : 'blue'}>{v}</Tag> },
              { title: '原因', dataIndex: 'reason', width: 140 },
              { title: '消息', dataIndex: 'message' },
              { title: '次数', dataIndex: 'count', width: 60 },
              { title: '最近发生', dataIndex: 'lastSeen', width: 160, render: (v) => fmtTime(v) },
            ]}
          />
        </>
      ) : null}
    </Drawer>
  )
}

// ---------------- Node ----------------

export function NodeDetailDrawer({ open, onClose, clusterId, name }: BaseProps & { name: string }) {
  const { data, loading, error } = useRemote(open ? [clusterId, name].join('/') : null, signal => k8sApi.node(clusterId, name, signal))
  return (
    <Drawer open={open} onClose={onClose} width={780} title={`节点详情 · ${name}`} destroyOnClose>
      {loading ? (
        <div style={{ textAlign: 'center', padding: 80 }}>
          <Spin />
        </div>
      ) : error ? (
        <Empty description={error} />
      ) : data ? (
        <>
          <Descriptions
            bordered
            size="small"
            column={2}
            items={descriptionItems([
              ['名称', data.name], ['状态', <Tag color={data.status === 'Ready' ? 'success' : 'error'}>{data.status}</Tag>],
              ['角色', data.roles], ['可调度', data.schedulable ? '是' : '否（已禁止调度）'],
              ['Kubelet 版本', data.version], ['容器运行时', data.containerRuntime],
              ['操作系统', data.os], ['内核版本', data.kernelVersion], ['架构', data.architecture],
              ['CPU 容量', fmtMilli(data.cpuCapacityMilli)], ['内存容量', fmtBytes(data.memCapacityBytes)],
              ['可分配 CPU', fmtMilli(data.cpuAllocatableMilli)], ['可分配内存', fmtBytes(data.memAllocatableBytes)],
              ['Pod 容量', data.podCapacity], ['创建时间', fmtTime(data.createdAt)],
            ])}
          />
          <div className="section-title">地址</div>
          <Table
            size="small"
            rowKey="type"
            pagination={false}
            dataSource={data.addresses || []}
            columns={[
              { title: '类型', dataIndex: 'type', width: 140 },
              { title: '地址', dataIndex: 'address' },
            ]}
          />
          {(data.taints || []).length > 0 && (
            <>
              <div className="section-title">污点</div>
              <Table
                size="small"
                rowKey={(_, i) => String(i)}
                pagination={false}
                dataSource={data.taints}
                columns={[
                  { title: 'Key', dataIndex: 'key' },
                  { title: 'Value', dataIndex: 'value' },
                  { title: 'Effect', dataIndex: 'effect', width: 120 },
                ]}
              />
            </>
          )}
          <div className="section-title">状态条件</div>
          <Table
            size="small"
            rowKey="type"
            pagination={false}
            dataSource={data.conditions || []}
            columns={[
              { title: '类型', dataIndex: 'type', width: 150 },
              { title: '状态', dataIndex: 'status', width: 90, render: (v) => <Tag color={v === 'True' ? 'success' : v === 'False' ? 'error' : 'default'}>{v}</Tag> },
              { title: '原因', dataIndex: 'reason', width: 160 },
              { title: '消息', dataIndex: 'message', ellipsis: true },
            ]}
          />
          <div className="section-title">标签</div>
          <LabelTags map={data.labels} />
        </>
      ) : null}
    </Drawer>
  )
}

// ---------------- Deployment ----------------

export function DeploymentDetailDrawer({ open, onClose, clusterId, ns, name }: BaseProps & { ns: string; name: string }) {
  const { data, loading, error } = useRemote(open ? [clusterId, ns, name].join('/') : null, signal => k8sApi.deploymentDetail(clusterId, ns, name, signal))
  return (
    <Drawer open={open} onClose={onClose} width={820} title={`Deployment 详情 · ${ns}/${name}`} destroyOnClose>
      {loading ? (
        <div style={{ textAlign: 'center', padding: 80 }}>
          <Spin />
        </div>
      ) : error ? (
        <Empty description={error} />
      ) : data ? (
        <>
          <Descriptions
            bordered
            size="small"
            column={2}
            items={descriptionItems([
              ['名称', data.name], ['命名空间', data.namespace],
              ['状态', <Tag color={data.status === 'Running' ? 'success' : 'processing'}>{data.status}</Tag>],
              ['副本数', data.ready], ['最新版本', data.revision || '-'], ['更新策略', data.strategy],
              ['已暂停', data.paused ? '是' : '否'], ['创建时间', fmtTime(data.createdAt)],
            ])}
          />
          <div className="section-title">容器</div>
          <Table
            size="small"
            rowKey="name"
            pagination={false}
            dataSource={data.containers || []}
            columns={[
              { title: '容器', dataIndex: 'name' },
              { title: '镜像', dataIndex: 'image', ellipsis: true },
              { title: '端口', dataIndex: 'ports', render: (v: string[]) => (v?.length ? v.join(', ') : '-') },
              { title: 'CPU 请求/限制', render: (_: any, r: any) => `${r.cpuRequest || '-'} / ${r.cpuLimit || '-'}` },
              { title: '内存请求/限制', render: (_: any, r: any) => `${r.memRequest || '-'} / ${r.memLimit || '-'}` },
            ]}
          />
          <div className="section-title">状态条件</div>
          <Table
            size="small"
            rowKey="type"
            pagination={false}
            dataSource={data.conditions || []}
            columns={[
              { title: '类型', dataIndex: 'type', width: 140 },
              { title: '状态', dataIndex: 'status', width: 80, render: (v) => <Tag color={v === 'True' ? 'success' : 'default'}>{v}</Tag> },
              { title: '原因', dataIndex: 'reason', width: 150 },
              { title: '消息', dataIndex: 'message', ellipsis: true },
            ]}
          />
          <div className="section-title">关联 Pod（{data.pods?.length || 0}）</div>
          <Table
            size="small"
            rowKey="name"
            pagination={false}
            dataSource={data.pods || []}
            locale={{ emptyText: '暂无 Pod' }}
            columns={[
              { title: 'Pod 名称', dataIndex: 'name' },
              {
                title: '状态',
                dataIndex: 'phase',
                width: 140,
                render: (v, r: any) => {
                  const ds = r.status || v
                  return (
                    <Tag color={podPhaseColor(ds)} title={v && v !== ds ? `Pod 阶段：${v}` : undefined}>
                      {ds}
                    </Tag>
                  )
                },
              },
              { title: '就绪', dataIndex: 'ready', width: 70 },
              { title: '重启', dataIndex: 'restarts', width: 60 },
              { title: '节点', dataIndex: 'node', ellipsis: true },
            ]}
          />
        </>
      ) : null}
    </Drawer>
  )
}

function descriptionItems(pairs: [string, any][]): any[] {
  return pairs.map(([label, children], i) => ({ key: `${i}`, label, children }))
}
