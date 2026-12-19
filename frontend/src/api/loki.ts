import { request } from './client'

export interface LokiLabelFilter {
  label: string
  value: string
  exclude?: boolean
}

export interface LokiSearchRequest {
  start: number
  end: number
  keyword?: string
  mode?: 'phrase' | 'all' | 'any'
  filters?: LokiLabelFilter[]
  size?: number
  offset?: number
  order?: 'asc' | 'desc'
}

export interface LokiLog {
  id: string
  stream: Record<string, string>
  time: number
  line: string
}

export interface LokiSearchResult {
  total: number
  relation: string
  took: number
  intervalMs: number
  buckets: { time: number; count: number }[]
  items: LokiLog[]
  query: string
  warnings?: string[]
}

export const lokiApi = {
  search: (id: string, data: LokiSearchRequest, signal?: AbortSignal) =>
    request<LokiSearchResult>({
      url: `/datasources/${id}/loki/search`,
      method: 'POST', data, signal, timeout: 305000,
    }),
  labels: (id: string, signal?: AbortSignal) =>
    request<string[]>({
      url: `/datasources/${id}/loki/labels`,
      signal, timeout: 60000,
    }),
  labelValues: (id: string, name: string, signal?: AbortSignal) =>
    request<string[]>({
      url: `/datasources/${id}/loki/label/${encodeURIComponent(name)}/values`,
      signal, timeout: 60000,
    }),
}
