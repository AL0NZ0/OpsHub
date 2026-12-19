import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { Button, Drawer, Select, Space, Switch, Tooltip, message } from 'antd'
import { ClearOutlined, PauseCircleOutlined, PlayCircleOutlined } from '@ant-design/icons'
import { k8sApi } from '../api'

// 限制长期跟随日志时的浏览器内存占用。只裁剪本地显示，不影响服务端日志。
const LOG_WINDOW = 2_000_000
const BATCH_MS = 100

interface Props {
  open: boolean
  onClose: () => void
  clusterId: string
  ns: string
  name: string
  containers: string[]
}

/** Pod 实时日志抽屉：支持容器切换、tail 行数、follow 流式、previous。 */
export default function PodLogDrawer({ open, onClose, clusterId, ns, name, containers }: Props) {
  const [container, setContainer] = useState(containers[0] || '')
  const [tail, setTail] = useState(500)
  const [follow, setFollow] = useState(true)
  const [previous, setPrevious] = useState(false)
  const [timestamps, setTimestamps] = useState(true)
  const [output, setOutput] = useState({ text: '', truncated: false })
  const [running, setRunning] = useState(false)
  const [err, setErr] = useState('')
  const [nonce, setNonce] = useState(0)
  const abortRef = useRef<AbortController | null>(null)
  const boxRef = useRef<HTMLDivElement>(null)

  const pending = useRef('')
  const timer = useRef<number>()
  const atBottom = useRef(true)

  useLayoutEffect(() => {
    const el = boxRef.current
    if (el && atBottom.current) el.scrollTop = el.scrollHeight
  }, [output])

  const flush = () => {
    window.clearTimeout(timer.current)
    timer.current = undefined
    const batch = pending.current
    pending.current = ''
    if (!batch) return
    setOutput(prev => {
      const text = prev.text + batch
      const truncated = prev.truncated || text.length > LOG_WINDOW
      return { text: text.slice(-LOG_WINDOW), truncated }
    })
  }

  const clear = () => {
    pending.current = ''
    atBottom.current = true
    setOutput({ text: '', truncated: false })
  }

  const stop = () => {
    flush()
    abortRef.current?.abort()
    abortRef.current = null
    setRunning(false)
  }

  const start = async (containerOverride?: string, tailOverride?: number) => {
    stop()
    clear()
    setErr('')
    const ac = new AbortController()
    abortRef.current = ac
    setRunning(true)
    try {
      await k8sApi.streamPodLogs(
        clusterId,
        ns,
        name,
        {
          container: (containerOverride ?? container) || undefined,
          tail: tailOverride ?? tail,
          follow,
          previous,
          timestamps,
        },
        (chunk) => {
          if (ac.signal.aborted) return
          pending.current += chunk
          if (pending.current.length > LOG_WINDOW) pending.current = pending.current.slice(-LOG_WINDOW - 1)
          if (timer.current === undefined) timer.current = window.setTimeout(flush, BATCH_MS)
        },
        ac.signal,
      )
    } catch (e: any) {
      if (!ac.signal.aborted && e?.name !== 'AbortError') {
        setErr(e.message || '获取日志失败')
      }
    } finally {
      if (abortRef.current === ac) {
        flush()
        setRunning(false)
        abortRef.current = null
      }
    }
  }

  useEffect(() => {
    if (open) {
      setContainer(containers[0] || '')
      start(containers[0] || '', undefined)
    }
    return () => {
      abortRef.current?.abort()
      abortRef.current = null
      window.clearTimeout(timer.current)
      timer.current = undefined
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, clusterId, ns, name])

  // 切换到「上一次容器日志」等开关后，用最新 state 重启流
  useEffect(() => {
    if (nonce > 0 && open) start()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [nonce])

  return (
    <Drawer
      open={open}
      onClose={() => {
        stop()
        onClose()
      }}
      width={920}
      title={
        <Space size={8}>
          <span>日志 · {ns}/{name}</span>
          {running && <span style={{ color: '#52c41a', fontSize: 12 }}>● 实时</span>}
        </Space>
      }
      destroyOnHidden
    >
      <div className="toolbar" style={{ marginBottom: 12 }}>
        <Select
          size="small"
          style={{ width: 180 }}
          value={container}
          onChange={(v) => {
            setContainer(v)
            start(v, undefined)
          }}
          options={containers.map((c) => ({ value: c, label: c }))}
          placeholder="选择容器"
        />
        <Select
          size="small"
          style={{ width: 120 }}
          value={tail}
          onChange={(v) => {
            setTail(v)
            start(undefined, v)
          }}
          options={[100, 500, 1000, 3000, 10000].map((n) => ({ value: n, label: `最近 ${n} 行` }))}
        />
        <span style={{ fontSize: 12, color: '#86909c' }}>
          实时输出 <Switch size="small" checked={follow} onChange={(v) => { setFollow(v); setNonce((n) => n + 1) }} />
        </span>
        <span style={{ fontSize: 12, color: '#86909c' }}>
          时间戳 <Switch size="small" checked={timestamps} onChange={(v) => { setTimestamps(v); setNonce((n) => n + 1) }} />
        </span>
        <Tooltip title="查看上一次容器退出前的日志（CrashLoop 排障）">
          <span style={{ fontSize: 12, color: '#86909c' }}>
            上一次 <Switch size="small" checked={previous} onChange={(v) => { setPrevious(v); setNonce((n) => n + 1) }} />
          </span>
        </Tooltip>
        <div style={{ marginLeft: 'auto', display: 'flex', gap: 8 }}>
          {running ? (
            <Button size="small" icon={<PauseCircleOutlined />} onClick={stop}>
              停止
            </Button>
          ) : (
            <Button size="small" type="primary" icon={<PlayCircleOutlined />} onClick={() => start()}>
              重新加载
            </Button>
          )}
          <Button
            size="small"
            icon={<ClearOutlined />}
            onClick={() => {
              clear()
              message.success('已清屏')
            }}
          >
            清屏
          </Button>
        </div>
      </div>
      {err && (
        <div style={{ color: '#ff4d4f', marginBottom: 8, fontSize: 13 }}>加载失败：{err}</div>
      )}
      {output.truncated && <div className="page-desc">日志较长，当前窗口仅保留最近 200 万个字符。</div>}
      <div ref={boxRef} className="log-view" style={{ height: 'calc(100dvh - 190px)' }}
        onScroll={e => {
          const el = e.currentTarget
          atBottom.current = el.scrollHeight - el.scrollTop - el.clientHeight < 80
        }}
      >
        {output.text || (running ? '等待日志输出...' : '暂无日志')}
      </div>
    </Drawer>
  )
}
