import { useEffect, useState } from 'react'
import { Alert, Input, Modal, Select, message } from 'antd'
import { k8sApi } from '../api'
import { YAML_TEMPLATES, applyDefaultNamespace, templateByKey } from '../yamlTemplates'

interface Props {
  open: boolean
  clusterId: string
  onClose: () => void
  onCreated?: () => void
  defaultNamespace?: string
  title?: string
  /** 打开时预填的 YAML（例如自定义资源的 apiVersion/kind 骨架） */
  initialYaml?: string
  /** 模板下拉默认选中项 */
  presetKey?: string
}

/** 使用 YAML 创建资源：支持任意 K8s 资源（含 CRD 实例），后端按 apiVersion/kind 解析并创建。 */
export default function YamlCreateModal({ open, clusterId, onClose, onCreated, defaultNamespace, title, initialYaml, presetKey }: Props) {
  const [yaml, setYaml] = useState('')
  const [tplKey, setTplKey] = useState('deployment')
  const [error, setError] = useState('')
  const [saving, setSaving] = useState(false)
  const isCustomPreset = !!initialYaml

  useEffect(() => {
    if (!open) return
    const tpl = templateByKey(presetKey)
    setTplKey(tpl.key)
    setYaml(initialYaml || applyDefaultNamespace(tpl.yaml, defaultNamespace))
    setError('')
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, clusterId])

  const submit = async () => {
    if (!yaml.trim()) {
      setError('请填写 YAML 内容')
      return
    }
    setSaving(true)
    setError('')
    try {
      const r = await k8sApi.createResource(clusterId, yaml)
      message.success(`已创建 ${r.kind} ${r.namespace ? r.namespace + '/' : ''}${r.name}`)
      onCreated?.()
      onClose()
    } catch (e: any) {
      setError(e?.message || '创建失败')
    } finally {
      setSaving(false)
    }
  }

  return (
    <Modal
      open={open}
      onCancel={onClose}
      onOk={submit}
      confirmLoading={saving}
      okText="创建"
      cancelText="取消"
      width={760}
      title={title || '使用 YAML 创建资源'}
      destroyOnClose
    >
      {error && <Alert type="error" showIcon message={error} style={{ marginBottom: 12 }} />}
      {!isCustomPreset && (
        <div style={{ display: 'flex', alignItems: 'center', gap: 10, marginBottom: 10 }}>
          <span style={{ color: '#4e5969', fontSize: 13 }}>从模板开始</span>
          <Select
            style={{ width: 280 }}
            value={tplKey}
            options={YAML_TEMPLATES.map((t) => ({ value: t.key, label: t.label }))}
            onChange={(v) => {
              setTplKey(v)
              setYaml(applyDefaultNamespace(templateByKey(v).yaml, defaultNamespace))
              setError('')
            }}
          />
          <span style={{ color: '#86909c', fontSize: 12 }}>选择模板会覆盖当前编辑内容</span>
        </div>
      )}
      <Input.TextArea
        className="yaml-editor"
        value={yaml}
        spellCheck={false}
        onChange={(e) => setYaml(e.target.value)}
        style={{ height: 420, padding: 14, resize: 'none' }}
      />
      <div style={{ marginTop: 10, fontSize: 12, color: '#86909c' }}>
        创建会直接作用于真实集群：后端按 apiVersion / kind 解析资源类型并提交，metadata.name 必填；命名空间级资源默认使用 default。
      </div>
    </Modal>
  )
}
