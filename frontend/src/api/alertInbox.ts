import { req, request } from './client'

export interface Notice {
  id: number
  recipient: string
  createdAt: string
  readAt: string | null
  event: string
  payload: {
    receiver: string
    status: string
    truncatedAlerts: number
    alerts: {
      labels: Record<string, string>
      annotations: Record<string, string>
      status: string
      startsAt: string
      endsAt: string
    }[]
  }
}

export const inboxApi = {
  unread: (signal: AbortSignal) => request<{ count: number }>({ url: '/alert-inbox/unread', signal }),
  list: (before: number, unread: boolean, signal: AbortSignal) =>
    request<{ items: Notice[]; hasMore: boolean }>({ url: '/alert-inbox', params: { before, unread: unread ? 1 : 0 }, signal }),
  read: (id: number, through: boolean) => req({ url: '/alert-inbox/read', method: 'POST', data: { id, through } }),
}
