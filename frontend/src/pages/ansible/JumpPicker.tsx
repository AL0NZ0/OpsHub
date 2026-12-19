import { useMemo } from 'react'
import { Alert, Form, Select, Tag } from 'antd'
import type { Credential, Host } from '../../api/ansible'

/**
 * JumpPicker 是「经跳板机连接」的统一表单片段。
 *
 * 主机编辑与集群导入共用同一套交互与校验语义：选一台已知主机作为跳板，
 * 再选连它用的凭据（通常与目标机凭据不同）。跳板机本身可以再带跳板，
 * 因此链式连接无需在这里区分——由后端解析链路并防止成环。
 */
export default function JumpPicker({ hosts, credentials, selfId }: {
  hosts: Host[]
  credentials: Credential[]
  /** 编辑主机时传自身 ID，用于从可选项里排除自己 */
  selfId?: string
}) {
  const options = useMemo(() => hosts
    .filter(h => h.id !== selfId)
    .map(h => ({
      value: h.id,
      label: h.name,
      // 停用或不完整的跳板机会在连接时失败，这里先标出来
      disabled: !h.enabled,
      title: `${h.username || '未设置用户'}@${h.address}:${h.port}${h.enabled ? '' : '（已停用）'}`,
    })), [hosts, selfId])

  return (
    <>
      <Form.Item name="jumpHostId" label="经跳板机连接（选填）"
        extra="目标机不能直连时使用：先连到所选主机，再由它转发。留空表示直连。跳板机本身也可以再设跳板，自动串成链路。">
        <Select allowClear showSearch optionFilterProp="label" placeholder="不经过跳板，直连"
          options={options} notFoundContent="主机清单里还没有可用主机" />
      </Form.Item>
      <Form.Item noStyle shouldUpdate={(prev, next) => prev.jumpHostId !== next.jumpHostId}>
        {({ getFieldValue }) => {
          if (!getFieldValue('jumpHostId')) return null
          const picked = hosts.find(h => h.id === getFieldValue('jumpHostId'))
          return <>
            <Form.Item name="jumpCredentialId" label="跳板机登录凭据" rules={[{ required: true, message: '请选择连跳板机用的凭据' }]}
              extra={<>连跳板机用这套凭据，与本机凭据相互独立。没有合适的凭据时请先在「凭据」里导入。</>}>
              <Select placeholder="选择凭据" options={credentials.map(c => ({
                value: c.id,
                label: `${c.name}（${c.kind === 'key' ? '私钥' : '密码'}）`,
              }))} notFoundContent="还没有可用凭据" />
            </Form.Item>
            {picked && (
              <Alert type="info" showIcon style={{ marginBottom: 16 }}
                message={<span>连接路径：平台 → <Tag color="blue">{picked.name}</Tag> → 本机</span>}
                description={picked.jumpHostId ? '所选跳板机自己也有跳板，实际链路会更长，平台会自动串联并检查是否成环。' : undefined} />
            )}
          </>
        }}
      </Form.Item>
    </>
  )
}