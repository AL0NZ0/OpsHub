import { request, req } from './client'
import type { AlertSilence } from './types'

export interface SilenceList {
  items: AlertSilence[]
  active: number
  now: string
}

export interface SilenceDraft {
  matchers: string[]
  /** 主线用法：从此刻起静默多少分钟。与 startsAt/endsAt 二选一。 */
  minutes?: number
  /** 永久静默：忽略 minutes/endsAt，后端用远期结束时间表示。 */
  permanent?: boolean
  /** 计划内变更：显式起止时间（RFC3339）。 */
  startsAt?: string
  endsAt?: string
  comment: string
}

const url = '/alert-silences'
export const silenceApi = {
  list: (signal?: AbortSignal) => request<SilenceList>({ url, signal }),
  create: (data: SilenceDraft) => req<AlertSilence>({ url, method: 'POST', data }),
  remove: (id: string) => req<{ ok: boolean }>({ url: `${url}/${id}`, method: 'DELETE' }),
}

/** 静默状态：已生效 / 待生效 / 已过期。列表和标签用同一套判断，避免各处口径不一。 */
export function silenceState(s: AlertSilence, now: number): 'active' | 'pending' | 'expired' {
  const start = new Date(s.startsAt).getTime()
  const end = new Date(s.endsAt).getTime()
  if (now < start) return 'pending'
  return now < end ? 'active' : 'expired'
}

/** 剩余时长的人话描述，列表里比绝对时间更好用。永久静默不显示倒计时。 */
export function humanizeLeft(endsAt: string, now: number, permanent?: boolean): string {
  if (permanent) return '长期有效'
  const ms = new Date(endsAt).getTime() - now
  if (ms <= 0) return '已结束'
  const min = Math.floor(ms / 60000)
  if (min < 60) return `剩 ${min} 分钟`
  const hour = Math.floor(min / 60)
  if (hour < 24) return `剩 ${hour} 小时${min % 60 ? ` ${min % 60} 分` : ''}`
  return `剩 ${Math.floor(hour / 24)} 天${hour % 24 ? ` ${hour % 24} 小时` : ''}`
}