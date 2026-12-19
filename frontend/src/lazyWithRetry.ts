import { lazy, type ComponentType } from 'react'

/**
 * 部署后旧页面点懒加载路由会白屏报错，根因是 Vite 给每个 chunk 起了带内容哈希的
 * 文件名，新版本一上线旧文件就被删掉，浏览器里还开着的页面再去 import 旧 chunk
 * 只能拿到 404，整页被 ErrorBoundary 兜成「请刷新页面重新加载」。
 *
 * 这不是代码 bug，而是「常驻页面 + 频繁发布」的必然结果，只能让失败可自愈：
 * 检测到是 chunk 加载失败就自动刷新一次，用户几乎只会看到页面闪一下。
 * 真正的渲染错误不刷新——那会把报错信息刷没，反而更难排查。
 */
const CHUNK_ERROR = /dynamically imported module|Importing a module script failed|error loading dynamically imported module|Loading chunk \d+ failed|Failed to fetch/i

/** 一小时内最多自动刷新 2 次：防止后端持续 404 时陷入刷新死循环。 */
const GUARD_KEY = 'opshub:chunk-reload'
const GUARD_WINDOW = 60 * 60 * 1000
const GUARD_MAX = 2

function canReload(): boolean {
  try {
    const now = Date.now()
    const raw = sessionStorage.getItem(GUARD_KEY)
    const hits: number[] = raw ? JSON.parse(raw) : []
    const recent = hits.filter(t => now - t < GUARD_WINDOW)
    if (recent.length >= GUARD_MAX) return false
    recent.push(now)
    sessionStorage.setItem(GUARD_KEY, JSON.stringify(recent))
    return true
  } catch {
    // sessionStorage 不可用（隐私模式等）时不要因此阻止刷新。
    return true
  }
}

export function isChunkError(e: unknown): boolean {
  const msg = e instanceof Error ? e.message : String(e ?? '')
  return CHUNK_ERROR.test(msg)
}

/**
 * 与 React.lazy 用法一致，区别是 chunk 加载失败时刷新一次页面再试。
 * 刷新后若仍失败（例如后端真的少了文件），会落回 ErrorBoundary 的正常报错，
 * 不会无限刷新。
 */
export function lazyWithRetry<T extends ComponentType<any>>(
  factory: () => Promise<{ default: T }>,
) {
  return lazy(() =>
    factory().catch(err => {
      if (isChunkError(err) && canReload()) {
        // 不做优雅降级：旧 chunk 已经不存在，除了重新拉一份新的没有别的办法。
        window.location.reload()
        // 刷新会中断当前渲染，这里返回一个永不 resolve 的 Promise 让状态保持挂起，
        // 避免刷新前闪一下错误界面。
        return new Promise<{ default: T }>(() => {})
      }
      throw err
    }),
  )
}