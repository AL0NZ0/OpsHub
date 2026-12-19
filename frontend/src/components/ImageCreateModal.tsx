import { useEffect, useState } from 'react'
import { Alert, Form, Input, InputNumber, Modal, Select, message } from 'antd'
import { k8sApi } from '../api'

export type ImageCreateKind = 'deployments' | 'statefulsets' | 'daemonsets' | 'jobs' | 'cronjobs'

interface Props {
  open: boolean
  clusterId: string
  /** 目标工作负载类型（对齐通用控制台规范：无状态/有状态/守护进程集/任务/定时任务 均支持使用镜像创建） */
  kind?: ImageCreateKind
  /** 集群版本，用于选择 CronJob 的 apiVersion（K8s < 1.21 用 batch/v1beta1） */
  clusterVersion?: string
  onClose: () => void
  onCreated?: () => void
  namespaces: string[]
  defaultNamespace?: string
}

interface FormVals {
  name: string
  namespace: string
  replicas: number
  image: string
  schedule?: string
  port?: number | null
  cpu?: string
  memory?: string
}

interface KindCfg {
  k8s: string
  apiVersion: string
  /** 是否有副本数（Deployment / StatefulSet） */
  replicas: boolean
  /** Pod 模板是否需要 restartPolicy: Never（Job / CronJob） */
  restartNever: boolean
  /** 是否需要 Cron 调度表达式（CronJob） */
  cron: boolean
}

function cronJobApiVersion(clusterVersion?: string): string {
  const m = (clusterVersion || '').match(/v?(\d+)\.(\d+)/)
  if (!m) return 'batch/v1'
  return Number(m[1]) === 1 && Number(m[2]) < 21 ? 'batch/v1beta1' : 'batch/v1'
}

function kindCfg(kind: ImageCreateKind, clusterVersion?: string): KindCfg {
  switch (kind) {
    case 'statefulsets':
      return { k8s: 'StatefulSet', apiVersion: 'apps/v1', replicas: true, restartNever: false, cron: false }
    case 'daemonsets':
      return { k8s: 'DaemonSet', apiVersion: 'apps/v1', replicas: false, restartNever: false, cron: false }
    case 'jobs':
      return { k8s: 'Job', apiVersion: 'batch/v1', replicas: false, restartNever: true, cron: false }
    case 'cronjobs':
      return { k8s: 'CronJob', apiVersion: cronJobApiVersion(clusterVersion), replicas: false, restartNever: true, cron: true }
    default:
      return { k8s: 'Deployment', apiVersion: 'apps/v1', replicas: true, restartNever: false, cron: false }
  }
}

/** 生成工作负载 YAML：labels/selector 统一使用 app: <name>，容器名取资源名 */
function buildWorkloadYaml(kind: ImageCreateKind, v: FormVals, clusterVersion?: string): string {
  const cfg = kindCfg(kind, clusterVersion)
  const name = v.name.trim()
  const image = v.image.trim()
  const cpu = (v.cpu || '').trim() || '100m'
  const memory = (v.memory || '').trim() || '128Mi'
  const podLabels = ['      labels:', `        app: ${name}`]
  const container: string[] = [
    '      containers:',
    `        - name: ${name}`,
    `          image: ${image}`,
  ]
  if (v.port) container.push('          ports:', '            - containerPort: ' + v.port)
  container.push(
    '          resources:',
    '            requests:',
    `              cpu: ${cpu}`,
    `              memory: ${memory}`,
  )

  const meta = ['metadata:', `  name: ${name}`, `  namespace: ${v.namespace}`, '  labels:', `    app: ${name}`]

  if (cfg.cron) {
    const schedule = (v.schedule || '').trim() || '*/5 * * * *'
    return [
      `apiVersion: ${cfg.apiVersion}`,
      'kind: CronJob',
      ...meta,
      'spec:',
      `  schedule: ${JSON.stringify(schedule)}`,
      '  jobTemplate:',
      '    spec:',
      '      template:',
      '        metadata:',
      `          labels:`,
      `            app: ${name}`,
      '        spec:',
      '          restartPolicy: Never',
      ...container.map((l) => '    ' + l),
    ].join('\n') + '\n'
  }

  if (cfg.restartNever) {
    return [
      `apiVersion: ${cfg.apiVersion}`,
      'kind: Job',
      ...meta,
      'spec:',
      '  backoffLimit: 3',
      '  template:',
      '    metadata:',
      ...podLabels,
      '    spec:',
      '      restartPolicy: Never',
      ...container,
    ].join('\n') + '\n'
  }

  const lines = [
    `apiVersion: ${cfg.apiVersion}`,
    `kind: ${cfg.k8s}`,
    ...meta,
    'spec:',
  ]
  if (kind === 'statefulsets') lines.push(`  serviceName: ${name}`)
  if (cfg.replicas) lines.push(`  replicas: ${v.replicas}`)
  lines.push(
    '  selector:',
    '    matchLabels:',
    `      app: ${name}`,
    '  template:',
    '    metadata:',
    ...podLabels,
    '    spec:',
    ...container,
  )
  return lines.join('\n') + '\n'
}

/** 使用镜像创建各类工作负载（轻量版）。 */
export default function ImageCreateModal({ open, clusterId, kind = 'deployments', clusterVersion, onClose, onCreated, namespaces, defaultNamespace }: Props) {
  const [form] = Form.useForm<FormVals>()
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')
  const cfg = kindCfg(kind, clusterVersion)

  useEffect(() => {
    if (!open) return
    setError('')
    form.resetFields()
    form.setFieldsValue({
      namespace: defaultNamespace || (namespaces.includes('default') ? 'default' : namespaces[0]) || 'default',
      replicas: 1,
      cpu: '100m',
      memory: '128Mi',
      schedule: cfg.cron ? '*/5 * * * *' : undefined,
    })
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, clusterId, kind])

  const submit = async () => {
    let v: FormVals
    try {
      v = await form.validateFields()
    } catch {
      return
    }
    setSaving(true)
    setError('')
    try {
      const yaml = buildWorkloadYaml(kind, v, clusterVersion)
      const r = await k8sApi.createResource(clusterId, yaml)
      message.success(`已创建 ${cfg.k8s} ${r.namespace}/${r.name}`)
      onCreated?.()
      onClose()
    } catch (e: any) {
      setError(e?.message || '创建失败')
    } finally {
      setSaving(false)
    }
  }

  const hint = `将生成标准 ${cfg.k8s} YAML 并提交到集群${
    cfg.k8s === 'Deployment' || cfg.k8s === 'StatefulSet'
      ? '，创建后可在列表继续编辑 YAML、伸缩或更新镜像'
      : '，创建后可在列表查看详情与编辑 YAML'
  }。`

  return (
    <Modal open={open} onCancel={onClose} onOk={submit} confirmLoading={saving} okText="创建" cancelText="取消" width={620} title={`使用镜像创建 ${cfg.k8s}`} destroyOnClose>
      {error && <Alert type="error" showIcon message={error} style={{ marginBottom: 12 }} />}
      <Form form={form} layout="vertical" style={{ marginTop: 8 }} requiredMark>
        <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: '0 16px' }}>
          <Form.Item
            label="名称"
            name="name"
            rules={[
              { required: true, message: '请输入名称' },
              { pattern: /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/, message: '需为小写字母、数字或 -，且以字母/数字开头结尾' },
            ]}
          >
            <Input placeholder="例如：demo-app" autoComplete="off" />
          </Form.Item>
          <Form.Item label="命名空间" name="namespace" rules={[{ required: true, message: '请选择命名空间' }]}>
            <Select showSearch optionFilterProp="label" options={namespaces.map((n) => ({ value: n, label: n }))} />
          </Form.Item>
        </div>
        <Form.Item label="容器镜像" name="image" rules={[{ required: true, message: '请输入镜像地址' }]}>
          <Input placeholder="例如：nginx:1.27-alpine 或 registry.example.com/app:v1" autoComplete="off" className="mono" />
        </Form.Item>
        {cfg.cron && (
          <Form.Item
            label="调度规则（Cron 表达式）"
            name="schedule"
            rules={[{ required: true, message: '请输入 Cron 表达式' }]}
            extra="例如 */5 * * * * 表示每 5 分钟执行一次；格式：分 时 日 月 周"
          >
            <Input placeholder="*/5 * * * *" className="mono" autoComplete="off" />
          </Form.Item>
        )}
        <div style={{ display: 'grid', gridTemplateColumns: cfg.replicas ? '1fr 1fr 1fr' : '1fr 1fr', gap: '0 16px' }}>
          {cfg.replicas && (
            <Form.Item label="副本数" name="replicas" rules={[{ required: true, message: '请输入副本数' }]}>
              <InputNumber min={0} max={1000} precision={0} style={{ width: '100%' }} />
            </Form.Item>
          )}
          <Form.Item label="容器端口（可选）" name="port">
            <InputNumber min={1} max={65535} precision={0} style={{ width: '100%' }} placeholder="如 80" />
          </Form.Item>
          <Form.Item label="CPU 请求（可选）" name="cpu">
            <Input placeholder="100m" />
          </Form.Item>
        </div>
        <Form.Item label="内存请求（可选）" name="memory">
          <Input placeholder="128Mi" style={{ width: 200 }} />
        </Form.Item>
        <div style={{ fontSize: 12, color: '#86909c' }}>{hint}</div>
      </Form>
    </Modal>
  )
}
