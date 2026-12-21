import { useEffect, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { Button, Form, Input, message } from 'antd'
import { ArrowRightOutlined, LockOutlined, UserOutlined } from '@ant-design/icons'
import { authApi, systemApi } from '../api'
import { tokenStore } from '../api/client'
import { firstAllowedPath, getSession, loadSession } from '../auth'

export default function Login() {
  const nav = useNavigate()
  const [loading, setLoading] = useState(false)
  const [version, setVersion] = useState('')
  useEffect(() => {
    systemApi.version().then((r) => setVersion(r.version || '')).catch(() => {})
  }, [])

  const onFinish = async (v: { username: string; password: string }) => {
    setLoading(true)
    try {
      const res = await authApi.login(v.username, v.password)
      tokenStore.set(res.token)
      localStorage.setItem('opshub_user', res.user.username)
      await loadSession(true)
      nav(firstAllowedPath(getSession()), { replace: true })
    } catch (e: any) {
      message.error(e?.message || '登录失败')
    } finally {
      setLoading(false)
    }
  }

  return (
    <main className="login-page">
      <section className="login-left">
        <div className="login-brand"><img src="/logo.svg" alt="" width={38} /> OpsHub</div>
        <div className="login-copy">
          <h1>云原生运维平台</h1>
          <p>统一管理集群与主机，追踪告警，查看指标与日志。</p>
        </div>
        <svg aria-hidden="true" viewBox="0 0 620 320" className="login-network">
          <defs>
            <linearGradient id="plane" x1="0" y1="0" x2="1" y2="1">
              <stop stopColor="#76caff" stopOpacity=".72" /><stop offset="1" stopColor="#255edf" stopOpacity=".5" />
            </linearGradient>
            <linearGradient id="edge">
              <stop stopColor="#2670ed" /><stop offset="1" stopColor="#183d92" />
            </linearGradient>
            <g id="server">
              <path d="M-67 0v17L0 53l67-36V0" fill="url(#edge)" stroke="#639fff" />
              <path d="M0 36v17l67-36V0" fill="#192f75" opacity=".65" />
              <path d="M-67 0 0-36 67 0 0 36Z" fill="url(#plane)" stroke="#9cdcff" strokeWidth="1.4" />
              <path d="m-56 14 14 8" stroke="#acffff" strokeWidth="3" strokeLinecap="round" />
              <circle cx="56" cy="14" r="2.4" fill="#5cffe4" />
            </g>
            <g id="stack">
              <use href="#server" y="42" /><use href="#server" y="21" /><use href="#server" />
              <path d="M-24 0 0-13 24 0 0 13Z" stroke="#fff" strokeWidth="2" fill="none" />
            </g>
          </defs>
          <g stroke="#619ce5" strokeWidth="1" fill="none" opacity=".45">
            <path d="m20 137 290 153 290-153L310 0Z M20 171l250 131 M600 171 350 302 M20 103 231 4 M600 103 389 4" />
          </g>
          <path d="M113 157v30l197 100 197-100v-30M113 157l197-94 197 94M310 63v224" stroke="#72c9ff" strokeWidth="2" fill="none" />
          <g fill="#fff" stroke="#339eff" strokeWidth="4">
            <circle cx="186" cy="224" r="6" /><circle cx="451" cy="215" r="6" /><circle cx="310" cy="287" r="6" />
          </g>
          <use href="#stack" x="113" y="103" /><use href="#stack" x="507" y="103" />
          <g transform="translate(310 90) scale(1.55)"><use href="#stack" /></g>
        </svg>
      </section>
      <section className="login-right">
        <div className="login-box">
          <div className="login-brand"><img src="/logo.svg" alt="" width={34} /> OpsHub</div>
          <h2>登录运维平台</h2>
          <div className="sub">使用管理员账号进入 OpsHub</div>
          <Form layout="vertical" onFinish={onFinish} size="large" initialValues={{ username: 'admin' }}>
            <Form.Item name="username" label="用户名" rules={[{ required: true, whitespace: true, message: '请输入用户名' }]}>
              <Input prefix={<UserOutlined />} placeholder="用户名" autoComplete="username" />
            </Form.Item>
            <Form.Item name="password" label="密码" rules={[{ required: true, message: '请输入密码' }]}>
              <Input.Password prefix={<LockOutlined />} placeholder="密码" autoComplete="current-password" />
            </Form.Item>
            <Button type="primary" htmlType="submit" loading={loading} block>
              登录 <ArrowRightOutlined />
            </Button>
          </Form>
          {version && <div className="login-version">OpsHub v{version}</div>}
        </div>
      </section>
    </main>
  )
}
