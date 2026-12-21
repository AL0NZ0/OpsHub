import { useEffect, useMemo, useState } from 'react'
import { Button, Checkbox, Form, Input, InputNumber, Modal, Popconfirm, Radio, Select, Switch, Table, Tabs, Tag, Tooltip, message } from 'antd'
import { PlusOutlined, ReloadOutlined, TeamOutlined, SafetyCertificateOutlined, SettingOutlined, ClearOutlined, DeleteOutlined, EditOutlined } from '@ant-design/icons'
import { adminApi, type Role, type RoleInput, type UserItem } from '../../api/admin'
import { clusterApi, systemApi } from '../../api'
import { useRemote } from '../../hooks'
import LoadError from '../../components/LoadError'
import { tokenStore } from '../../api/client'
import { useNavigate } from 'react-router-dom'
import { clearSession, useSession, loadSession } from '../../auth'
import { fmtTime } from '../../utils'
import './style.css'

export default function Admin() {
  const session = useSession()
  const navigate = useNavigate()
  const [tab, setTab] = useState<'users' | 'roles' | 'settings'>('users')
  const users = useRemote('admin-users', () => adminApi.users())
  const roles = useRemote('admin-roles', () => adminApi.roles())
  const perms = useRemote('admin-perms', () => adminApi.permissions())
  const clusters = useRemote('admin-clusters', () => clusterApi.list())
  const retention = useRemote('admin-alert-retention', () => adminApi.alertRetention())
  const sysInfo = useRemote('admin-system-info', () => systemApi.info())
  const [retentionDays, setRetentionDays] = useState<number | null>(null)
  const [retentionSaving, setRetentionSaving] = useState(false)
  const [pruning, setPruning] = useState(false)
  useEffect(() => {
    if (retention.data) setRetentionDays(retention.data.retentionDays)
  }, [retention.data])

  const permLabel = useMemo(() => {
    const m: Record<string, string> = {}
    for (const g of perms.data || []) for (const it of g.items) m[it.key] = it.label
    return m
  }, [perms.data])
  const clusterName = useMemo(() => {
    const m: Record<string, string> = {}
    for (const c of clusters.data || []) m[c.id] = c.name
    return m
  }, [clusters.data])

  // ---------- 用户 ----------
  const [userForm] = Form.useForm()
  const [userModal, setUserModal] = useState<{ open: boolean; editing: UserItem | null }>({ open: false, editing: null })
  const [userSaving, setUserSaving] = useState(false)

  const openUser = (u: UserItem | null) => {
    userForm.resetFields()
    if (u) {
      userForm.setFieldsValue({ username: u.username, roleId: u.roleId, disabled: u.disabled })
    } else {
      const def = (roles.data || []).find((r) => r.name === 'operator') || (roles.data || []).find((r) => r.name !== 'admin')
      userForm.setFieldsValue({ disabled: false, roleId: def?.id })
    }
    setUserModal({ open: true, editing: u })
  }

  const submitUser = async () => {
    let v: any
    try {
      v = await userForm.validateFields()
    } catch {
      return
    }
    setUserSaving(true)
    try {
      const editing = userModal.editing
      if (editing) {
        await adminApi.updateUser(editing.id, { roleId: v.roleId, disabled: !!v.disabled, ...(v.password ? { password: v.password } : {}) })
        if (editing.id === session?.id && v.password) {
          tokenStore.clear()
          clearSession()
          navigate('/login', { replace: true })
          message.success('密码已重置，请使用新密码重新登录', 5)
          return
        }
        message.success('用户已更新')
        if (editing.id === session?.id) void loadSession(true)
      } else {
        await adminApi.createUser({ username: v.username, password: v.password, roleId: v.roleId })
        message.success('用户已创建')
      }
      setUserModal({ open: false, editing: null })
      void users.reload()
      void roles.reload()
    } catch {
      /* 已提示 */
    } finally {
      setUserSaving(false)
    }
  }

  const removeUser = async (u: UserItem) => {
    try {
      await adminApi.deleteUser(u.id)
      message.success('用户已删除')
      void users.reload()
      void roles.reload()
    } catch {
      /* 已提示 */
    }
  }

  // ---------- 角色 ----------
  const [roleForm] = Form.useForm()
  const [roleModal, setRoleModal] = useState<{ open: boolean; editing: Role | null }>({ open: false, editing: null })
  const [roleSaving, setRoleSaving] = useState(false)
  const [permSel, setPermSel] = useState<string[]>([])
  const [scope, setScope] = useState<'all' | 'selected'>('all')
  const [clusterIds, setClusterIds] = useState<string[]>([])

  const openRole = (r: Role | null) => {
    roleForm.resetFields()
    roleForm.setFieldsValue({ name: r?.name || '', description: r?.description || '' })
    setPermSel(r ? [...r.permissions] : [])
    setScope(r ? r.clusterScope : 'all')
    setClusterIds(r ? [...r.clusterIds] : [])
    setRoleModal({ open: true, editing: r })
  }

  const submitRole = async () => {
    let v: any
    try {
      v = await roleForm.validateFields()
    } catch {
      return
    }
    if (!permSel.length) {
      message.warning('请至少勾选一个权限')
      return
    }
    if (scope === 'selected' && !clusterIds.length) {
      message.warning('请选择可访问的集群')
      return
    }
    const data: RoleInput = {
      name: v.name.trim(),
      description: (v.description || '').trim(),
      permissions: permSel,
      clusterScope: scope,
      clusterIds: scope === 'selected' ? clusterIds : [],
    }
    setRoleSaving(true)
    try {
      if (roleModal.editing) {
        await adminApi.updateRole(roleModal.editing.id, data)
        message.success('角色已更新')
      } else {
        await adminApi.createRole(data)
        message.success('角色已创建')
      }
      setRoleModal({ open: false, editing: null })
      void roles.reload()
      void users.reload()
    } catch {
      /* 已提示 */
    } finally {
      setRoleSaving(false)
    }
  }

  const removeRole = async (r: Role) => {
    try {
      await adminApi.deleteRole(r.id)
      message.success('角色已删除')
      void roles.reload()
    } catch {
      /* 已提示 */
    }
  }

  const reload = () => {
    void users.reload()
    void roles.reload()
    void perms.reload()
    void clusters.reload()
    void retention.reload()
    void sysInfo.reload()
  }

  const saveRetention = async () => {
    if (retentionDays == null || retentionDays < 1 || retentionDays > 3650) {
      message.warning('告警保留天数需在 1–3650 天之间')
      return
    }
    setRetentionSaving(true)
    try {
      const r = await adminApi.updateAlertRetention(Math.round(retentionDays))
      setRetentionDays(r.retentionDays)
      message.success(`告警保留天数已设为 ${r.retentionDays} 天`)
      void retention.reload()
    } catch {
      /* 已提示 */
    } finally {
      setRetentionSaving(false)
    }
  }

  const pruneNow = async () => {
    setPruning(true)
    try {
      const r = await adminApi.pruneAlerts()
      message.success(`已清理 ${r.deletedAlerts} 条告警、${r.deletedForwardLogs} 条转发日志（保留 ${r.retentionDays} 天）`)
      void retention.reload()
    } catch {
      /* 已提示 */
    } finally {
      setPruning(false)
    }
  }

  const userColumns = [
    {
      title: '用户名',
      dataIndex: 'username',
      render: (v: string, u: UserItem) => (
        <span className="admin-user-name">
          {v}
          {u.id === session?.id && <Tag color="blue">当前</Tag>}
        </span>
      ),
    },
    {
      title: '角色',
      dataIndex: 'roleName',
      width: 160,
      render: (v: string) => <Tag color={v === 'admin' ? 'blue' : v === 'operator' ? 'geekblue' : 'default'}>{v || '未分配'}</Tag>,
    },
    {
      title: '状态',
      dataIndex: 'disabled',
      width: 100,
      render: (v: boolean) => (v ? <Tag>已禁用</Tag> : <Tag color="success">启用</Tag>),
    },
    { title: '最近登录', dataIndex: 'lastLoginAt', width: 180, render: (v: string) => fmtTime(v, '从未登录') },
    { title: '创建时间', dataIndex: 'createdAt', width: 180, render: (v: string) => fmtTime(v) },
    {
      title: '操作',
      key: 'op',
      width: 150,
      render: (_: any, u: UserItem) => (
        <div className="admin-actions">
          <Button type="link" size="small" icon={<EditOutlined />} onClick={() => openUser(u)}>
            编辑
          </Button>
          {u.id !== session?.id && (
            <Popconfirm title={`删除用户「${u.username}」？`} description="删除后该账号将无法登录，操作记录仍保留在审计日志中。" okText="删除" okButtonProps={{ danger: true }} onConfirm={() => removeUser(u)}>
              <Button type="link" size="small" danger icon={<DeleteOutlined />}>
                删除
              </Button>
            </Popconfirm>
          )}
        </div>
      ),
    },
  ]

  const roleColumns = [
    {
      title: '角色名称',
      dataIndex: 'name',
      width: 190,
      render: (v: string, r: Role) => (
        <span className="admin-role-name">
          <strong>{v}</strong>
          {r.builtin && <Tag>内置</Tag>}
        </span>
      ),
    },
    { title: '描述', dataIndex: 'description', ellipsis: true, render: (v: string) => v || <span className="admin-dim">—</span> },
    {
      title: '权限',
      dataIndex: 'permissions',
      width: 250,
      render: (v: string[]) => {
        const labels = (v || []).map((k) => (k === '*' ? '全部权限' : permLabel[k] || k))
        return (
          <Tooltip title={labels.join('、')}>
            <span className="admin-perm-tags">
              {labels.slice(0, 3).map((l) => (
                <Tag key={l}>{l}</Tag>
              ))}
              {labels.length > 3 && <Tag>+{labels.length - 3}</Tag>}
            </span>
          </Tooltip>
        )
      },
    },
    {
      title: '集群范围',
      dataIndex: 'clusterScope',
      width: 140,
      render: (v: string, r: Role) =>
        v === 'selected' ? (
          <Tooltip title={r.clusterIds.map((id) => clusterName[id] || id).join('、')}>
            <Tag color="orange">指定 {r.clusterIds.length} 个集群</Tag>
          </Tooltip>
        ) : (
          <Tag color="green">全部集群</Tag>
        ),
    },
    { title: '用户数', dataIndex: 'userCount', width: 80, render: (v: number) => v ?? 0 },
    {
      title: '操作',
      key: 'op',
      width: 170,
      render: (_: any, r: Role) =>
        r.builtin ? (
          <Tooltip title="内置角色权限固定，不可编辑或删除">
            <span className="admin-dim">—</span>
          </Tooltip>
        ) : (
          <div className="admin-actions">
            <Button type="link" size="small" icon={<EditOutlined />} onClick={() => openRole(r)}>
              编辑
            </Button>
            <Popconfirm
              title={`删除角色「${r.name}」？`}
              description={r.userCount > 0 ? '仍有用户使用该角色，需先调整这些用户的角色。' : '删除后不可恢复。'}
              okText="删除"
              okButtonProps={{ danger: true }}
              disabled={r.userCount > 0}
              onConfirm={() => removeRole(r)}
            >
              <Button type="link" size="small" danger icon={<DeleteOutlined />} disabled={r.userCount > 0}>
                删除
              </Button>
            </Popconfirm>
          </div>
        ),
    },
  ]

  const roleOptions = (roles.data || []).map((r) => ({
    value: r.id,
    label: (
      <span>
        {r.name}
        {r.builtin && <span className="admin-dim"> · 内置</span>}
      </span>
    ),
  }))

  return (
    <div className="admin-page">
      <div className="page-head">
        <div>
          <h1 className="page-title">用户与权限</h1>
          <div className="page-desc">管理平台账号、角色与细粒度权限：页面可见性、读写操作、集群控制台与集群范围。</div>
        </div>
        <div className="toolbar">
          <Button icon={<ReloadOutlined />} onClick={reload}>刷新</Button>
          {tab === 'users' && (
            <Button type="primary" icon={<PlusOutlined />} onClick={() => openUser(null)}>新建用户</Button>
          )}
          {tab === 'roles' && (
            <Button type="primary" icon={<PlusOutlined />} onClick={() => openRole(null)}>新建角色</Button>
          )}
        </div>
      </div>

      <Tabs
        className="admin-tabs"
        activeKey={tab}
        onChange={(k) => setTab(k as 'users' | 'roles' | 'settings')}
        items={[
          { key: 'users', label: <span><TeamOutlined /> 用户</span> },
          { key: 'roles', label: <span><SafetyCertificateOutlined /> 角色</span> },
          { key: 'settings', label: <span><SettingOutlined /> 系统设置</span> },
        ]}
      />
      <LoadError {...users} /><LoadError {...roles} /><LoadError {...perms} />

      {tab === 'users' ? (
        <div className="page-card">
          <Table
            rowKey="id"
            size="middle"
            loading={users.loading && !users.data}
            columns={userColumns as any}
            dataSource={users.data || []}
            pagination={{ pageSize: 10, showTotal: (t) => `共 ${t} 个用户`, hideOnSinglePage: true }}
            locale={{ emptyText: '暂无用户' }}
          />
        </div>
      ) : tab === 'roles' ? (
        <div className="page-card">
          <Table
            rowKey="id"
            size="middle"
            loading={roles.loading && !roles.data}
            columns={roleColumns as any}
            dataSource={roles.data || []}
            pagination={false}
            locale={{ emptyText: '暂无角色' }}
          />
        </div>
      ) : (
        <>
          <div className="page-card admin-settings">
            <div className="admin-section-title">
              告警保留清理
              <span className="admin-hint-inline">默认保留 {retention.data?.defaultDays ?? 30} 天 · 后台每 6 小时自动清理</span>
            </div>
            <LoadError {...retention} />
            <div className="admin-hint">
              超过保留天数的告警记录（按最后出现时间判断）及过期转发日志会被清理；仍在触发的告警不会因创建时间早而被删除。多副本部署仅主副本执行，也可手动立即清理。
            </div>
            <div className="admin-settings-row">
              <span className="admin-settings-label">保留天数</span>
              <InputNumber
                min={retention.data?.minDays ?? 1}
                max={retention.data?.maxDays ?? 3650}
                precision={0}
                value={retentionDays ?? undefined}
                onChange={(v) => setRetentionDays(typeof v === 'number' ? v : null)}
                addonAfter="天"
                style={{ width: 190 }}
              />
              <Button type="primary" loading={retentionSaving} disabled={retentionDays == null} onClick={saveRetention}>
                保存设置
              </Button>
              <Popconfirm
                title="立即清理过期告警？"
                description={`将删除 ${retentionDays ?? retention.data?.retentionDays ?? 30} 天前不再出现的告警及过期转发日志，操作不可恢复。`}
                okText="立即清理"
                okButtonProps={{ danger: true }}
                onConfirm={pruneNow}
              >
                <Button danger icon={<ClearOutlined />} loading={pruning}>立即清理</Button>
              </Popconfirm>
            </div>
            <div className="admin-hint admin-settings-current">
              当前生效：<strong>{retention.data?.retentionDays ?? '—'}</strong> 天（允许范围 1–3650 天，保存后立即生效）。
            </div>
          </div>

          <div className="page-card admin-settings admin-system-info">
            <div className="admin-section-title">
              系统信息
              <span className="admin-hint-inline">当前运行版本与构建信息</span>
            </div>
            <LoadError {...sysInfo} />
            <div className="admin-info-grid">
              <div className="admin-info-item">
                <span className="admin-info-label">版本号</span>
                <span className="admin-info-value admin-info-version">
                  <Tag color="blue">v{sysInfo.data?.version || '—'}</Tag>
                </span>
              </div>
              <div className="admin-info-item">
                <span className="admin-info-label">构建时间</span>
                <span className="admin-info-value">{fmtTime(sysInfo.data?.buildTime, '—')}</span>
              </div>
              <div className="admin-info-item">
                <span className="admin-info-label">提交</span>
                <span className="admin-info-value admin-info-mono">{sysInfo.data?.commit || '—'}</span>
              </div>
              <div className="admin-info-item">
                <span className="admin-info-label">Go 版本</span>
                <span className="admin-info-value admin-info-mono">{sysInfo.data?.goVersion || '—'}</span>
              </div>
              <div className="admin-info-item">
                <span className="admin-info-label">运行环境</span>
                <span className="admin-info-value admin-info-mono">{sysInfo.data?.os || '—'}</span>
              </div>
            </div>
            <div className="admin-hint admin-settings-current">
              版本号在构建镜像时通过 <code>VERSION</code> 构建参数注入，升级部署后此处会同步更新。
            </div>
          </div>
        </>
      )}

      <Modal
        title={userModal.editing ? `编辑用户 · ${userModal.editing.username}` : '新建用户'}
        open={userModal.open}
        onOk={submitUser}
        onCancel={() => !userSaving && setUserModal({ open: false, editing: null })}
        confirmLoading={userSaving}
        okText={userModal.editing ? '保存' : '创建'}
        destroyOnHidden
        width={480}
      >
        <Form form={userForm} layout="vertical" className="admin-form" autoComplete="off">
          <Form.Item name="username" label="用户名" rules={[{ required: true, whitespace: true, message: '请输入用户名' }, { min: 3, max: 32, message: '长度 3–32 个字符' }]}>
            <Input placeholder="字母、数字、点、下划线或短横线" disabled={!!userModal.editing} />
          </Form.Item>
          <Form.Item name="roleId" label="角色" rules={[{ required: true, message: '请选择角色' }]}>
            <Select
              options={roleOptions}
              disabled={!!userModal.editing && userModal.editing.id === session?.id}
              placeholder="选择角色"
            />
          </Form.Item>
          <Form.Item
            name="password"
            label={userModal.editing ? '重置密码（可选）' : '初始密码'}
            extra={userModal.editing ? '留空保持原密码，重置后此用户需重新登录' : '至少 8 位，用户登录后可自行修改'}
            rules={userModal.editing ? [{ min: 8, message: '密码至少 8 位' }] : [{ required: true, message: '请输入初始密码' }, { min: 8, message: '密码至少 8 位' }]}
          >
            <Input.Password autoComplete="new-password" placeholder={userModal.editing ? '留空不修改' : '至少 8 位'} />
          </Form.Item>
          {userModal.editing && (
            <Form.Item name="disabled" label="账号状态" valuePropName="checked" tooltip="禁用后该用户无法登录，已签发的会话也会立即失效">
              <Switch checkedChildren="禁用" unCheckedChildren="启用" disabled={userModal.editing.id === session?.id} />
            </Form.Item>
          )}
        </Form>
      </Modal>

      <Modal
        title={roleModal.editing ? `编辑角色 · ${roleModal.editing.name}` : '新建角色'}
        open={roleModal.open}
        onOk={submitRole}
        onCancel={() => !roleSaving && setRoleModal({ open: false, editing: null })}
        confirmLoading={roleSaving}
        okText={roleModal.editing ? '保存' : '创建'}
        width={780}
        destroyOnHidden
      >
        <Form form={roleForm} layout="vertical" className="admin-form">
          <div className="admin-role-fields">
            <Form.Item name="name" label="角色名称" rules={[{ required: true, whitespace: true, message: '请输入角色名称' }, { min: 2, max: 32, message: '长度 2–32 个字符' }]}>
              <Input placeholder="例如：应用运维、只读审计" />
            </Form.Item>
            <Form.Item name="description" label="说明（可选）">
              <Input placeholder="这个角色适用于哪类人员" maxLength={200} />
            </Form.Item>
          </div>

          <div className="admin-section-title">集群可见范围</div>
          <div className="admin-scope-row">
            <Radio.Group value={scope} onChange={(e) => setScope(e.target.value)}>
              <Radio value="all">全部集群</Radio>
              <Radio value="selected">仅指定集群</Radio>
            </Radio.Group>
            {scope === 'selected' && (
              <Select
                mode="multiple"
                className="admin-cluster-select"
                placeholder="选择允许进入的集群"
                value={clusterIds}
                onChange={(v) => setClusterIds(v)}
                options={(clusters.data || []).map((c) => ({ value: c.id, label: c.name }))}
                optionFilterProp="label"
                status={!clusterIds.length ? 'warning' : undefined}
              />
            )}
          </div>
          <div className="admin-hint">「仅指定集群」时，该角色的用户只能在集群管理看到并进入所选集群，控制台 API 同样按此范围校验。</div>

          <div className="admin-section-title">
            功能权限
            <span className="admin-hint-inline">已选 {permSel.length} 项 · 勾选管理/写权限会自动包含对应查看权限</span>
          </div>
          <div className="admin-perm-list">
            {(perms.data || []).map((g) => {
              const keys = g.items.map((i) => i.key)
              const checkedCount = keys.filter((k) => permSel.includes(k)).length
              return (
                <div className="admin-perm-group" key={g.group}>
                  <div className="admin-perm-group-head">
                    <strong>{g.groupLabel}</strong>
                    <Checkbox
                      indeterminate={checkedCount > 0 && checkedCount < keys.length}
                      checked={checkedCount === keys.length && keys.length > 0}
                      onChange={(e) => setPermSel((prev) => (e.target.checked ? Array.from(new Set([...prev, ...keys])) : prev.filter((k) => !keys.includes(k))))}
                    >
                      全选
                    </Checkbox>
                  </div>
                  <div className="admin-perm-items">
                    {g.items.map((item) => (
                      <Checkbox
                        key={item.key}
                        className="admin-perm-item"
                        checked={permSel.includes(item.key)}
                        onChange={(e) => setPermSel((prev) => (e.target.checked ? Array.from(new Set([...prev, item.key])) : prev.filter((k) => k !== item.key)))}
                      >
                        <span className="admin-perm-label">{item.label}<code>{item.key}</code></span>
                        <span className="admin-perm-desc">{item.description}</span>
                      </Checkbox>
                    ))}
                  </div>
                </div>
              )
            })}
          </div>
        </Form>
      </Modal>
    </div>
  )
}
