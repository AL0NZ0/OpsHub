import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { useOutletContext } from 'react-router-dom'
import type { Cluster } from './api/types'

export function useClusterCtx() {
  return useOutletContext<{ cluster: Cluster; clusterId: string }>()
}

interface Snapshot<T> {
  key: string
  data?: T
  updated?: Date
  error?: string
  loading: boolean
}

/** key 包含影响结果的所有筛选项。切换 key 时立即隔离旧数据，同一范围刷新失败则保留上次结果。 */
export function useRemote<T>(key: string | null, fetcher: (signal: AbortSignal) => Promise<T>, intervalSec = 0) {
  const [snapshot, setSnapshot] = useState<Snapshot<T>>()
  const latest = useRef(fetcher)
  const active = useRef<AbortController>()
  const currentKey = useRef(key)
  useLayoutEffect(() => { latest.current = fetcher })

  const load = useCallback(async (silent = false) => {
    if (key === null || currentKey.current !== key || (silent && active.current)) return
    active.current?.abort()
    const controller = new AbortController()
    active.current = controller
    if (!silent) setSnapshot(prev => ({ ...(prev?.key === key ? prev : {}), key, loading: true }))
    try {
      const data = await latest.current(controller.signal)
      if (!controller.signal.aborted) setSnapshot({ key, data, loading: false, updated: new Date() })
    } catch (e) {
      if (!controller.signal.aborted) {
        const error = e instanceof Error ? e.message : '请求失败'
        setSnapshot(prev => ({ ...(prev?.key === key ? prev : {}), key, loading: false, error }))
      }
    } finally {
      if (active.current === controller) active.current = undefined
    }
  }, [key])

  useLayoutEffect(() => {
    currentKey.current = key
    void load()
    return () => {
      currentKey.current = null
      active.current?.abort()
      active.current = undefined
    }
  }, [key, load])

  useEffect(() => {
    if (!intervalSec || key === null) return
    const refresh = () => {
      if (!document.hidden) void load(true)
    }
    const timer = window.setInterval(refresh, intervalSec * 1000)
    document.addEventListener('visibilitychange', refresh)
    return () => {
      window.clearInterval(timer)
      document.removeEventListener('visibilitychange', refresh)
    }
  }, [intervalSec, key, load])

  const state = snapshot?.key === key ? snapshot : undefined
  return {
    data: state?.data,
    error: state?.error,
    updated: state?.updated,
    loading: state?.loading ?? key !== null,
    reload: useCallback(() => load(), [load]),
  }
}
