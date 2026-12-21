import { useState } from 'react'
import { Link, useLocation, useNavigate } from 'react-router-dom'
import { Dropdown, Form, Input, Modal, message, type MenuProps } from 'antd'
import { DeploymentUnitOutlined, KeyOutlined, DownOutlined, LockOutlined, LogoutOutlined, AppstoreOutlined, BellOutlined, DashboardOutlined, DatabaseOutlined, LineChartOutlined, TeamOutlined, FileSearchOutlined } from '@ant-design/icons'
import AlertInbox from '../components/AlertInbox'
import { authApi, systemApi } from '../api'
import { useRemote } from '../hooks'
import { tokenStore } from '../api/client'
import { clearSession, useSession } from '../auth'

interface Props {
  /** 中间插槽：集群工作台放面包屑 */
  children?: React.ReactNode
}

// 一级入口（按权限过滤）
const NAVS = [
  { key: '/', label: '集群管理', icon: <AppstoreOutlined />, perm: 'clusters:view' },
  { key: '/ansible', label: '主机 · Ansible', icon: <DeploymentUnitOutlined />, perm: 'ansible:view' },
  { key: '/alerts', label: '告警中心', icon: <BellOutlined />, perm: 'alerts:view' },
  { key: '/dashboards', label: '可视化大盘', icon: <DashboardOutlined />, perm: 'dashboards:view' },
  { key: '/datasources', label: '数据源', icon: <DatabaseOutlined />, perm: 'datasources:view' },
  { key: '/query', label: '数据查询', icon: <LineChartOutlined />, perm: 'query:view' },
]

export default function Header({ children }: Props) {
  const nav = useNavigate()
  const loc = useLocation()
  const session = useSession()
  const sysInfo = useRemote(session ? 'header-system-info' : null, () => systemApi.info())
  const [pwdOpen, setPwdOpen] = useState(false)
  const [form] = Form.useForm<{ oldPassword: string; newPassword: string; confirm: string }>()
  const [saving, setSaving] = useState(false)
  const username = session?.username || localStorage.getItem('opshub_user') || 'admin'
  const perms = session?.permissions || []
  const allowed = (perm: string) => perms.includes(perm)
  const navs = NAVS.filter((n) => allowed(n.perm))
  const active = navs.find(n => n.key === '/' ? loc.pathname === '/' || loc.pathname.startsWith('/clusters/')
    : loc.pathname === n.key || loc.pathname.startsWith(n.key + '/'))

  const menuItems: MenuProps['items'] = []
  if (allowed('ansible:view')) menuItems.push({ key: 'keys', icon: <KeyOutlined />, label: '凭据管理' })
  if (allowed('users:manage')) menuItems.push({ key: 'users', icon: <TeamOutlined />, label: '用户与权限' })
  if (allowed('audit:view')) menuItems.push({ key: 'audit', icon: <FileSearchOutlined />, label: '审计日志' })
  if (menuItems.length) menuItems.push({ type: 'divider' })
  if (session) menuItems.unshift(
    { key: 'account', disabled: true, label: <span className="account-summary">{username} · {session.roleName}</span> },
    { key: 'version', disabled: true, label: <span className="account-version">OpsHub v{sysInfo.data?.version || '—'}</span> },
    { type: 'divider' },
  )
  menuItems.push({ key: 'pwd', icon: <LockOutlined />, label: '修改密码' })
  menuItems.push({ type: 'divider' })
  menuItems.push({ key: 'logout', icon: <LogoutOutlined />, label: '退出登录', danger: true })

  const onSubmitPwd = async () => {
    if (saving) return
    setSaving(true)
    try {
      const v = await form.validateFields()
      await authApi.changePassword(v.oldPassword, v.newPassword)
      tokenStore.clear()
      clearSession()
      nav('/login', { replace: true })
      message.success('密码已修改，请使用新密码重新登录', 5)
    } catch {
      /* 已提示 */
    } finally {
      setSaving(false)
    }
  }

  return (
    <header className={children ? 'oh-header workspace-header' : 'oh-header'}>
      <Link className="oh-brand" to="/" aria-label="OpsHub 首页">
        <img src="/logo.svg" alt="OpsHub" className="oh-brand-logo-img" width={30} height={30} />
        <span className="oh-brand-name">OpsHub</span>
      </Link>
      {navs.length > 0 && (
        <Dropdown trigger={['click']} menu={{
          items: navs.map(n => ({ key: n.key, icon: n.icon, label: n.label })),
          onClick: ({ key }) => nav(key),
          selectedKeys: active ? [active.key] : [],
        }}>
          <button type="button" className="nav-switch" aria-label="打开主导航" title="切换功能">
            <AppstoreOutlined />
            {!children && <><span>{active?.label || '主导航'}</span><DownOutlined /></>}
          </button>
        </Dropdown>
      )}
      {children ? (
        <nav className="cluster-crumbs" aria-label="当前集群">{children}</nav>
      ) : (
        <nav className="oh-nav" aria-label="主导航">
          {navs.map((n) => (
            <Link key={n.key} to={n.key} aria-current={active === n ? 'page' : undefined} className={`oh-nav-item ${active === n ? 'active' : ''}`}>
              {n.icon}{n.label}
            </Link>
          ))}
        </nav>
      )}
      <div className="oh-header-right">
        {session && <AlertInbox key={session.id} />}
        <Dropdown trigger={['click']}
          menu={{
            items: menuItems,
            onClick: async ({ key }) => {
              if (key === 'keys') nav('/ansible/credentials')
              if (key === 'users') nav('/admin')
              if (key === 'audit') nav('/audit')
              if (key === 'pwd') setPwdOpen(true)
              if (key === 'logout') {
                try { await authApi.logout() } catch { message.warning('服务端未响应，已清除本地登录信息') }
                clearSession()
                nav('/login', { replace: true })
              }
            },
          }}
        >
          <button type="button" className="oh-user" aria-label={username + ' 账户菜单'} title={session ? `${username} · ${session.roleName}` : username}>
            <span className="user-avatar">{username.charAt(0).toUpperCase()}</span>
            <span className="user-name">{username}</span>
            {session && <span className="user-role-tag">{session.roleName}</span>}
            <DownOutlined style={{ fontSize: 10, opacity: 0.7 }} />
          </button>
        </Dropdown>
      </div>

      <Modal title="修改密码" open={pwdOpen} onOk={onSubmitPwd} confirmLoading={saving} onCancel={() => !saving && setPwdOpen(false)} destroyOnHidden>
        <div className="page-desc">修改后所有设备均需使用新密码重新登录。</div>
        <Form form={form} preserve={false} layout="vertical" style={{ marginTop: 12 }}>
          <Form.Item name="oldPassword" label="原密码" rules={[{ required: true, message: '请输入原密码' }]}>
            <Input.Password autoComplete="current-password" />
          </Form.Item>
          <Form.Item name="newPassword" label="新密码" rules={[{ required: true, message: '请输入新密码' }, { min: 8, message: '至少 8 位' }]}>
            <Input.Password autoComplete="new-password" />
          </Form.Item>
          <Form.Item
            name="confirm"
            label="确认新密码"
            dependencies={['newPassword']}
            rules={[
              { required: true, message: '请再次输入新密码' },
              ({ getFieldValue }) => ({
                validator(_, value) {
                  if (!value || getFieldValue('newPassword') === value) return Promise.resolve()
                  return Promise.reject(new Error('两次输入不一致'))
                },
              }),
            ]}
          >
            <Input.Password autoComplete="new-password" />
          </Form.Item>
        </Form>
      </Modal>
    </header>
  )
}
