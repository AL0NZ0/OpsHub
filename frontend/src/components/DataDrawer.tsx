import { useEffect, useState } from 'react'
import { Alert, Button, Drawer, Empty, Space, Spin, Tag, Tooltip, message } from 'antd'
import { CopyOutlined, EyeInvisibleOutlined, EyeOutlined, ReloadOutlined } from '@ant-design/icons'
import { k8sApi, type ResourceData, type ResourceDataEntry } from '../api'
import { fmtBytes } from '../utils'

interface Props {
  open: boolean
  onClose: () => void
  clusterId: string
  kind: 'configmaps' | 'secrets'
  ns: string
  name: string
}

const MASK = '••••••••••••'

function copyText(text: string, okMsg: string) {
  const fallback = () => {
    const ta = document.createElement('textarea')
    ta.value = text
    ta.style.position = 'fixed'
    ta.style.opacity = '0'
    document.body.appendChild(ta)
    ta.select()
    let ok = false
    try {
      ok = document.execCommand('copy')
    } catch {
      ok = false
    }
    document.body.removeChild(ta)
    if (ok) message.success(okMsg)
    else message.warning('复制失败，请手动选择文本复制')
  }
  if (navigator.clipboard?.writeText) {
    navigator.clipboard.writeText(text).then(() => message.success(okMsg)).catch(fallback)
  } else {
    fallback()
  }
}

/** ConfigMap / Secret 数据抽屉：直接展示解码后的 key/value（Secret 的 base64 自动转明文，二进制条目展示 base64 原文）。 */
export default function DataDrawer({ open, onClose, clusterId, kind, ns, name }: Props) {
  const isSecret = kind === 'secrets'
  const [data, setData] = useState<ResourceData | null>(null)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [masked, setMasked] = useState(false)

  const load = async () => {
    setLoading(true)
    setError('')
    try {
      setData(await k8sApi.resourceData(clusterId, kind, ns, name))
    } catch (e: any) {
      setError(e?.message || '加载失败')
      setData(null)
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => {
    if (open) {
      setMasked(false)
      load()
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, clusterId, kind, ns, name])

  const entries: ResourceDataEntry[] = data?.entries || []
  const hasText = entries.some((e) => !e.binary)

  const copyAll = () => {
    if (!entries.length) return
    const text = entries.map((e) => `${e.key}=${e.binary ? e.base64 || '' : e.value}`).join('\n')
    copyText(text, '已复制全部数据')
  }

  const renderValue = (e: ResourceDataEntry) => {
    if (e.binary) {
      return <pre className="data-entry-value mono">{masked ? MASK : e.base64 || ''}</pre>
    }
    if (e.value === '') {
      return <div className="data-entry-value data-empty-val">（空字符串）</div>
    }
    return <pre className="data-entry-value mono">{masked ? MASK : e.value}</pre>
  }

  return (
    <Drawer
      open={open}
      onClose={onClose}
      width={720}
      destroyOnClose
      title={`${isSecret ? '保密字典数据' : '配置项数据'} · ${ns}/${name}`}
      extra={
        <Space size={8}>
          {entries.length > 0 && (
            <Button icon={masked ? <EyeOutlined /> : <EyeInvisibleOutlined />} onClick={() => setMasked((v) => !v)}>
              {masked ? '显示值' : '隐藏值'}
            </Button>
          )}
          {entries.length > 0 && (
            <Button icon={<CopyOutlined />} onClick={copyAll}>
              复制全部
            </Button>
          )}
          <Tooltip title="重新加载">
            <Button icon={<ReloadOutlined />} onClick={load} loading={loading} aria-label="重新加载数据" />
          </Tooltip>
        </Space>
      }
    >
      {error && <Alert type="error" showIcon style={{ marginBottom: 12 }} message={error} />}
      {loading && !data ? (
        <div style={{ textAlign: 'center', padding: 80 }}>
          <Spin />
        </div>
      ) : !error ? (
        <>
          <div className="data-drawer-meta" data-testid="data-meta">
            {isSecret ? <Tag color="blue">Base64 已解码为明文</Tag> : <Tag color="blue">已展示实际内容</Tag>}
            <span>共 {entries.length} 项</span>
            {data?.type && <Tag>{data.type}</Tag>}
            {data?.immutable && <Tag>不可变</Tag>}
          </div>
          <div className="data-drawer-tip">
            {isSecret
              ? 'Secret 的 data 在集群中以 Base64 存储，以下为解码后的明文；二进制内容保留 Base64 原文展示。请注意敏感信息保护。'
              : '以下为 ConfigMap 的实际内容；binaryData 中的二进制内容保留 Base64 原文展示。'}
          </div>
          {entries.length === 0 ? (
            <Empty description="该资源没有数据" />
          ) : (
            entries.map((e) => (
              <div className="data-entry" key={e.key}>
                <div className="data-entry-head">
                  <span className="data-entry-key mono">{e.key}</span>
                  {e.source === 'binaryData' && <Tag style={{ margin: 0 }}>binaryData</Tag>}
                  {e.binary ? (
                    <Tag style={{ margin: 0 }}>二进制 · {fmtBytes(e.bytes)}</Tag>
                  ) : (
                    <span className="data-entry-size">{e.bytes} 字节</span>
                  )}
                  {hasText && (
                    <Tooltip title="复制值">
                      <Button
                        size="small"
                        type="text"
                        icon={<CopyOutlined />}
                        style={{ marginLeft: 'auto' }}
                        aria-label={`复制 ${e.key} 的值`}
                        onClick={() => copyText(e.binary ? e.base64 || '' : e.value, `已复制 ${e.key} 的值`)}
                      />
                    </Tooltip>
                  )}
                </div>
                {renderValue(e)}
              </div>
            ))
          )}
        </>
      ) : null}
    </Drawer>
  )
}
