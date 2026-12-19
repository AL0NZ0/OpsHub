import { request } from './client'

export interface AlertRoute {
  receiver?: string
  matchers?: string[]
  continue?: boolean
  group_by?: string[]
  group_wait?: string
  group_interval?: string
  repeat_interval?: string
  routes?: AlertRoute[]
}

export interface Receiver {
  name: string
  members?: string[]
  user_id?: string
  send_resolved?: boolean
  webhook_configs?: { url: string; send_resolved?: boolean }[]
}

export interface RoutingConfig {
  route: AlertRoute
  receivers: Receiver[]
}

export interface RoutingPolicy {
  version: number
  enabled: boolean
  config: RoutingConfig
}

export interface RoutingSnapshot extends RoutingPolicy {
  users: { id: string; username: string }[]
}

export interface RoutingPreview {
  matches: {
    receiver: string
    recipients: string[]
    groupBy: string[]
    groupWait: string
    groupInterval: string
    repeatInterval: string
  }[]
  recipients: string[]
}

const url = '/alert-routing'
export const routingApi = {
  get: (signal?: AbortSignal) => request<RoutingSnapshot>({ url, signal }),
  save: ({ version, enabled, config }: RoutingPolicy) =>
    request<RoutingSnapshot>({ url, method: 'PUT', data: { version, enabled, config } }),
  parse: (yaml: string) => request<RoutingConfig>({ url: url + '/parse', method: 'POST', data: { yaml } }),
  export: (config: RoutingConfig) => request<{ yaml: string }>({ url: url + '/export', method: 'POST', data: { config } }),
  preview: (config: RoutingConfig, labels: Record<string, string>, status: 'firing' | 'resolved') =>
    request<RoutingPreview>({ url: url + '/preview', method: 'POST', data: { config, labels, status } }),
  test: (receiver: string, version: number) =>
    request<{ recipients: string[] }>({ url: url + '/test', method: 'POST', data: { receiver, version } }),
}
