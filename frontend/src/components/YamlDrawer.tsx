import { useEffect, useState } from 'react'
import { Alert, Button, Drawer, Input, Space, Spin, Tooltip, message } from 'antd'
import { CopyOutlined, EditOutlined, ReloadOutlined, SaveOutlined } from '@ant-design/icons'
import { k8sApi } from '../api'

interface Props {
  open: boolean
  onClose: () => void
  clusterId: string
  kind: string
  ns?: string
  name: string
  title?: string
  readOnly?: boolean
  /** 打开后直接进入编辑态（对应列表里的「编辑」操作） */
  autoEdit?: boolean
  /** 自定义资源（CRD 实例）时传入 group/version/plural，走 /k8s/custom 接口 */
  custom?: { group: string; version: string; plural: string }
  onSaved?: () => void
}

/** 通用 YAML 查看/编辑抽屉：保存时带 resourceVersion 冲突检测。 */
export default function YamlDrawer({ open, onClose, clusterId, kind, ns, name, title, readOnly, autoEdit, custom, onSaved }: Props) {
  const [yaml, setYaml] = useState('')
  const [original, setOriginal] = useState('')
  const [loading, setLoading] = useState(false)
  const [saving, setSaving] = useState(false)
  const [editing, setEditing] = useState(false)
  const [conflict, setConflict] = useState(false)
  const [error, setError] = useState('')

  const load = async () => {
    setLoading(true)
    setError('')
    setConflict(false)
    try {
      const res = custom
        ? await k8sApi.customGetYaml(clusterId, custom.group, custom.version, custom.plural, ns, name)
        : await k8sApi.getYaml(clusterId, kind, ns, name)
      setYaml(res.yaml)
      setOriginal(res.yaml)
    } catch (e: any) {
      setError(e.message || '加载失败')
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => {
    if (open) {
      setEditing(!!autoEdit)
      load()
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, clusterId, kind, ns, name])

  const save = async () => {
    setSaving(true)
    setError('')
    try {
      const res = custom
        ? await k8sApi.customPutYaml(clusterId, custom.group, custom.version, custom.plural, ns, name, yaml)
        : await k8sApi.putYaml(clusterId, kind, ns, name, yaml)
      setYaml(res.yaml)
      setOriginal(res.yaml)
      setEditing(false)
      setConflict(false)
      message.success('已保存并生效')
      onSaved?.()
    } catch (e: any) {
      if (e?.status === 409) setConflict(true)
      setError(e.message || '保存失败')
    } finally {
      setSaving(false)
    }
  }

  const dirty = yaml !== original

  return (
    <Drawer
      open={open}
      onClose={() => {
        if (dirty && editing) {
          if (!window.confirm('YAML 尚未保存，确定关闭？')) return
        }
        onClose()
      }}
      width={780}
      title={title || `YAML · ${ns ? ns + '/' : ''}${name}`}
      destroyOnClose
      extra={
        <Space>
          <Tooltip title="复制 YAML">
            <Button icon={<CopyOutlined />} onClick={() => navigator.clipboard?.writeText(yaml).then(() => message.success('已复制'))} />
          </Tooltip>
          <Button icon={<ReloadOutlined />} onClick={load} loading={loading}>
            重新加载
          </Button>
          {!readOnly &&
            (editing ? (
              <>
                <Button
                  onClick={() => {
                    setYaml(original)
                    setEditing(false)
                  }}
                >
                  取消
                </Button>
                <Button type="primary" icon={<SaveOutlined />} loading={saving} disabled={!dirty} onClick={save}>
                  保存
                </Button>
              </>
            ) : (
              <Button type="primary" icon={<EditOutlined />} onClick={() => setEditing(true)} disabled={loading || !!error}>
                编辑
              </Button>
            ))}
        </Space>
      }
    >
      {conflict && (
        <Alert
          type="warning"
          showIcon
          style={{ marginBottom: 12 }}
          message="资源在编辑期间已被修改（resourceVersion 冲突）"
          description="请点击右上角「重新加载」获取最新 YAML，合并你的改动后再保存。"
        />
      )}
      {error && !conflict && <Alert type="error" showIcon style={{ marginBottom: 12 }} message={error} />}
      {loading ? (
        <div style={{ textAlign: 'center', padding: 80 }}>
          <Spin />
        </div>
      ) : (
        <Input.TextArea
          className="yaml-editor"
          value={yaml}
          readOnly={!editing}
          spellCheck={false}
          onChange={(e) => setYaml(e.target.value)}
          style={{ height: 'calc(100vh - 160px)', padding: 14, resize: 'none' }}
        />
      )}
    </Drawer>
  )
}
