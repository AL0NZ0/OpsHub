import { useEffect, useRef, useState } from 'react'
import { Alert, Button, Drawer, Empty, Grid, Modal, Segmented, Select, Tag } from 'antd'
import { ApiOutlined, ClearOutlined, CodeOutlined, DisconnectOutlined, FolderOpenOutlined, KeyOutlined, ReloadOutlined } from '@ant-design/icons'
import { Terminal } from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
import '@xterm/xterm/css/xterm.css'
import { Link } from 'react-router-dom'
import type { Credential, Host } from '../../api/ansible'
import { remote, type Target } from '../../api/ssh'
import { can } from '../../auth'
import Files from './Files'
import './remote.css'

function Shell({ target, reselect }: {target: Target; reselect: () => void}) {
  const element = useRef<HTMLDivElement>(null)
  const term = useRef<Terminal>()
  const [state, setState] = useState('连接中')
  const [reason, setReason] = useState('')
  const [attempt, setAttempt] = useState(0)
  useEffect(() => {
    const container = element.current!
    const terminal = new Terminal({ fontSize: 14, cursorBlink: true, scrollback: 8000, fontFamily: 'Menlo, Consolas, monospace', theme: { background: '#0c1829', foreground: '#e1eaf7', cursor: '#62d5c3' } })
    term.current = terminal
    const fit = new FitAddon()
    terminal.loadAddon(fit)
    terminal.open(container)
    let alive = true
    let ready = false
    let ws: WebSocket | undefined
    const resize = () => {
      if (!alive || !container.clientWidth || !container.clientHeight) return
      fit.fit()
      if (ready && ws?.readyState === 1) ws.send(JSON.stringify({ rows: terminal.rows, cols: terminal.cols }))
    }
    const observer = new ResizeObserver(resize)
    observer.observe(container)
    const encoder = new TextEncoder()
    terminal.onData(data => { if (ready && ws?.readyState === 1) ws.send(encoder.encode(data)) })
    setState('连接中')
    setReason('')
    const start = setTimeout(() => {
      ws = remote.terminal(target)
      ws.binaryType = 'arraybuffer'
      ws.onmessage = ({ data }) => {
        if (!alive) return
        if (typeof data !== 'string') { terminal.write(new Uint8Array(data)); return }
        const event = JSON.parse(data)
        if (event.type === 'ready') {
          ready = true
          setState('已连接')
          resize()
          terminal.focus()
        } else setReason(event.message)
      }
      ws.onclose = () => {
        if (!alive) return
        setReason(prev => prev || (ready ? '终端会话已断开' : '连接失败，请确认平台登录状态与 WebSocket 代理配置'))
        ready = false
        setState('已断开')
      }
    }, 0)
    return () => { alive = false; clearTimeout(start); observer.disconnect(); ws?.close(); terminal.dispose() }
  }, [target, attempt])
  return <div className="ssh-shell">
    <div className="toolbar">
      <CodeOutlined /> SSH 终端
      <Tag color={state === '已连接' ? 'success' : state === '连接中' ? 'processing' : 'default'}>{state}</Tag>
      <Button size="small" style={{ marginLeft: 'auto' }} icon={<ClearOutlined />} onClick={() => term.current?.clear()}>清屏</Button>
      {state === '已断开' && <Button size="small" icon={<ReloadOutlined />} onClick={() => setAttempt(n => n + 1)}>重新连接</Button>}
    </div>
    {reason && <Alert showIcon type="warning" message={<span style={{ overflowWrap: 'anywhere' }}>{reason}</span>}
      action={state === '已断开' && <Button size="small" onClick={reselect}>更换凭据</Button>} />}
    <div className="ssh-screen"><div ref={element} /></div>
  </div>
}

interface Props {
  host: Host
  credentials: Credential[]
  initial: string
  close: () => void
}

export default function Remote({ host, credentials, initial, close }: Props) {
  const [id, setID] = useState<string>()
  const [target, setTarget] = useState<Target>()
  const [mode, setMode] = useState(initial)
  const [shell, setShell] = useState(false)
  const [files, setFiles] = useState(false)
  const wide = Grid.useBreakpoint().lg
  const view = mode === 'split' && !wide ? 'term' : mode
  const credential = credentials.find(c => c.id === id)
  function select(next: string) {
    setMode(next)
    if (next !== 'files') setShell(true)
    if (next !== 'term') setFiles(true)
  }
  function reselect() {
    if (files) { leave(false); return }
    setTarget(undefined)
    setShell(false)
  }
  function leave(exit: boolean) {
    if (!target) { close(); return }
    Modal.confirm({ title: '结束本次连接？', content: '终端和未完成的传输将中断。', okText: '断开连接', onOk() {
      setTarget(undefined); setShell(false); setFiles(false)
      if (exit) close()
    } })
  }
  return <Drawer open className="ssh-drawer" width={target ? '100%' : 480} title={<span>{host.name}　<small>{host.address} · {host.port}</small></span>}
    onClose={() => leave(true)} maskClosable={!target}
    extra={target && <Button danger icon={<DisconnectOutlined />} onClick={() => leave(false)}>断开</Button>}>
    {!target ? <div className="ssh-connect">
      <h3>{initial === 'term' ? <CodeOutlined /> : <FolderOpenOutlined />}　{initial === 'term' ? '连接 SSH 终端' : '打开 SFTP 文件管理'}</h3>
      <div className="page-desc">登录用户 {host.username || '待设置，请先编辑主机'} · 主机组 {host.group} · {host.hostKey ? '校验已保存的主机公钥；若机器重装导致公钥变化，凭据验证通过后平台会自动更新' : '首次连接自动记住未知主机公钥，后续变更将拦截'}</div>
      {credentials.length ? <>
        <p><KeyOutlined /> 选择平台凭据</p>
        <Select showSearch optionFilterProp="label" placeholder="搜索凭据名称" style={{ width: '100%' }} value={id} onChange={setID}
          options={credentials.map(c => ({ value: c.id, label: c.name + (c.kind === 'key' ? ' · SSH 私钥' : ' · 登录密码') }))} />
        <Alert showIcon type="info" message="本次操作将使用所选账号的远端权限。平台记录连接与文件操作，不保存终端输入输出。" />
        <Button type="primary" block icon={<ApiOutlined />} disabled={!credential || !host.username} onClick={() => {
          if (credential) { setTarget({ host, credential }); select(initial) }
        }}>确认连接</Button>
      </> : <Empty description="暂无可用凭据">{can('ansible:manage') && <Link onClick={close} to="/ansible/credentials">导入凭据</Link>}</Empty>}
    </div> : <div className="ssh-workspace">
      <div className="toolbar">
        <strong>{host.username}@{host.name}</strong><span className="updated">{target.credential.name} · v{target.credential.version}</span>
        {can('ssh:terminal') && can('ssh:read') && <Segmented value={view} onChange={select} options={[
          { label: '终端', value: 'term', icon: <CodeOutlined /> }, { label: '文件', value: 'files', icon: <FolderOpenOutlined /> },
          ...(wide ? [{ label: '分屏', value: 'split' }] : []),
        ]} />}
      </div>
      <div className={'ssh-panels ssh-' + (view === 'files' ? 'view-files' : view)}>
        {shell && <Shell target={target} reselect={reselect} />}
        {files && <Files target={target} />}
      </div>
    </div>}
  </Drawer>
}
