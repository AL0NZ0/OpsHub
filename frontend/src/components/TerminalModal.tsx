import '@xterm/xterm/css/xterm.css'
import { useEffect, useRef, useState } from 'react'
import { Button, Modal, Select, Space, Tag } from 'antd'
import { ApiOutlined, DisconnectOutlined } from '@ant-design/icons'
import { Terminal } from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
import { k8sApi } from '../api'

interface Props {
  open: boolean
  onClose: () => void
  clusterId: string
  ns: string
  name: string
  containers: string[]
}

/** Web 终端弹窗：WebSocket + xterm.js，支持容器切换与窗口自适应。 */
export default function TerminalModal({ open, onClose, clusterId, ns, name, containers }: Props) {
  const [container, setContainer] = useState(containers[0] || '')
  const [shell, setShell] = useState('/bin/sh')
  const [session, setSession] = useState(0)
  const [connected, setConnected] = useState(false)
  const termHostRef = useRef<HTMLDivElement>(null)
  const wsRef = useRef<WebSocket | null>(null)

  useEffect(() => {
    if (open) {
      setContainer(containers[0] || '')
      setSession(0)
      setConnected(false)
    }
  }, [open, ns, name])

  useEffect(() => {
    if (!open || session === 0 || !termHostRef.current) return
    const host = termHostRef.current
    const term = new Terminal({
      cursorBlink: true,
      fontSize: 13,
      fontFamily: "'SF Mono', Menlo, Consolas, 'Courier New', monospace",
      theme: { background: '#0b1220', foreground: '#d6e2f0', cursor: '#4da3ff', selectionBackground: '#264f78' },
    })
    const fit = new FitAddon()
    term.loadAddon(fit)
    term.open(host)
    try {
      fit.fit()
    } catch {
      /* ignore */
    }
    term.writeln('\x1b[36m正在连接 ' + ns + '/' + name + ' (' + container + ') ...\x1b[0m')

    const ws = new WebSocket(k8sApi.execUrl(clusterId, ns, name, container, shell))
    wsRef.current = ws
    const sendResize = () => {
      if (ws.readyState === WebSocket.OPEN) {
        ws.send(JSON.stringify({ type: 'resize', cols: term.cols, rows: term.rows }))
      }
    }
    ws.onopen = () => {
      setConnected(true)
      try {
        fit.fit()
      } catch {
        /* ignore */
      }
      sendResize()
      term.focus()
    }
    ws.onmessage = (ev) => {
      try {
        const m = JSON.parse(ev.data)
        if (m.type === 'stdout') term.write(m.data)
        else if (m.type === 'error') term.writeln('\r\n\x1b[31m' + (m.data || '会话异常') + '\x1b[0m')
        else if (m.type === 'exit') {
          term.writeln('\r\n\x1b[33m[会话已结束]\x1b[0m')
          setConnected(false)
        }
      } catch {
        term.write(ev.data)
      }
    }
    ws.onerror = () => {
      term.writeln('\r\n\x1b[31m[WebSocket 连接失败，请检查集群连通性或 Pod 状态]\x1b[0m')
      setConnected(false)
    }
    ws.onclose = () => setConnected(false)

    const dataDisp = term.onData((d) => {
      if (ws.readyState === WebSocket.OPEN) ws.send(JSON.stringify({ type: 'input', data: d }))
    })
    const selDisp = term.onSelectionChange(() => {
      const sel = term.getSelection()
      if (sel) navigator.clipboard?.writeText(sel).catch(() => {})
    })
    const onResize = () => {
      try {
        fit.fit()
        sendResize()
      } catch {
        /* ignore */
      }
    }
    window.addEventListener('resize', onResize)
    const ro = new ResizeObserver(onResize)
    ro.observe(host)

    return () => {
      window.removeEventListener('resize', onResize)
      ro.disconnect()
      dataDisp.dispose()
      selDisp.dispose()
      ws.onopen = ws.onmessage = ws.onerror = ws.onclose = null
      if (ws.readyState === WebSocket.OPEN || ws.readyState === WebSocket.CONNECTING) ws.close()
      wsRef.current = null
      term.dispose()
      setConnected(false)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [session, open])

  const disconnect = () => {
    wsRef.current?.close()
    setSession(0)
    setConnected(false)
  }

  return (
    <Modal
      open={open}
      onCancel={onClose}
      title={
        <Space>
          <span>Web 终端 · {ns}/{name}</span>
          {session > 0 && (connected ? <Tag color="success">已连接</Tag> : <Tag>已断开</Tag>)}
        </Space>
      }
      footer={null}
      width={980}
      destroyOnClose
      styles={{ body: { paddingTop: 8 } }}
    >
      <div className="toolbar" style={{ marginBottom: 10 }}>
        <Select
          size="small"
          style={{ width: 200 }}
          value={container}
          disabled={session > 0}
          onChange={setContainer}
          options={containers.map((c) => ({ value: c, label: c }))}
          placeholder="容器"
        />
        <Select
          size="small"
          style={{ width: 140 }}
          value={shell}
          disabled={session > 0}
          onChange={setShell}
          options={['/bin/sh', '/bin/bash', '/bin/ash', '/bin/zsh'].map((s) => ({ value: s, label: s }))}
        />
        {session === 0 ? (
          <Button size="small" type="primary" icon={<ApiOutlined />} onClick={() => setSession(Date.now())} disabled={!container}>
            连接终端
          </Button>
        ) : (
          <Button size="small" danger icon={<DisconnectOutlined />} onClick={disconnect}>
            断开
          </Button>
        )}
        <span style={{ marginLeft: 'auto', fontSize: 12, color: '#86909c' }}>终端内选中文本会自动复制；容器镜像需包含所选 shell</span>
      </div>
      <div style={{ height: 520, background: '#0b1220', borderRadius: 6, padding: 8, overflow: 'hidden' }}>
        {session === 0 ? (
          <div style={{ color: '#5c708a', textAlign: 'center', paddingTop: 200, fontSize: 13 }}>
            选择容器与 shell 后点击「连接终端」
          </div>
        ) : (
          <div ref={termHostRef} style={{ width: '100%', height: '100%' }} />
        )}
      </div>
    </Modal>
  )
}
