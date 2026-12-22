import { request } from './client'

export interface ESFilter {
  field: string
  value: string
  exclude?: boolean
}

export interface ESSearchRequest {
  start: number
  end: number
  keyword?: string
  mode?: 'phrase' | 'all' | 'any'
  /** 搜索字段：空=数据源消息字段，'*'=全部字段（多字段），其他为字段名 */
  field?: string
  filters?: ESFilter[]
  size?: number
  offset?: number
  order?: 'asc' | 'desc'
}

export interface ESLog {
  id: string
  index: string
  time: number
  source: Record<string, unknown>
}

export interface ESSearchResult {
  total: number
  relation: 'eq' | 'gte'
  took: number
  intervalMs: number
  buckets: { time: number; count: number }[]
  items: ESLog[]
  warnings?: string[]
}

export const esApi = {
  search: (id: string, data: ESSearchRequest, signal?: AbortSignal) =>
    request<ESSearchResult>({
      url: `/datasources/${id}/elasticsearch/search`,
      method: 'POST', data, signal, timeout: 305000,
    }),
}
