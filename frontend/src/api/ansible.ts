import { request, req } from './client'

export interface Item {
  id: string
  name: string
  version: number
  updatedAt: string
}
export interface Host extends Item {
  username: string
  hostKey?: string
  address: string
  port: number
  group: string
  enabled: boolean
  /** 公钥被自动轮换的最近时间（重装系统后由平台自动更新） */
  keyRotatedAt?: string
  /** 公钥被自动轮换的累计次数（只读，由后端在轮换时累加） */
  keyRotateCount?: number
  /** 跳板机的主机 ID：不直连本机，先连到这台机器再转发。留空表示直连。 */
  jumpHostId?: string | null
  /** 连跳板机时使用的凭据 ID（可与本机凭据不同） */
  jumpCredentialId?: string | null
}
export interface Credential extends Item {
  kind: 'key' | 'password'
}
export interface Playbook extends Item {
  content?: string
  description: string
}

export type State = 'queued' | 'running' | 'success' | 'failed' | 'cancelled' | 'timeout'
export interface Recap {
  ok: number
  changed: number
  failed: number
  unreachable: number
  skipped: number
  rescued: number
  ignored: number
}
export interface Event {
  time: string
  host?: string
  status: string
  task?: string
  message?: string
}
export interface Options {
  forks: number
  timeout: number
  check: boolean
  tags: string
  vars?: Record<string, unknown>
}
export interface Spec extends Options {
  count: number
  playbook: Playbook
  credential: Credential
  hosts: Host[]
}
export interface Job {
  id: number
  state: State
  cancelRequested?: boolean
  spec: Spec
  operator: string
  createdAt: string
  startedAt?: string | null
  finishedAt?: string | null
  report: { message: string; events?: Event[]; hosts?: Record<string, Recap>; dropped?: number }
}
export type Summary = Omit<Job, 'spec'> & { spec: Omit<Spec, 'hosts'> }
interface JobPage { items: Summary[]; total: number; counts: Partial<Record<State, number>> }
export type Catalog = { hosts: Host[]; credentials: Credential[]; playbooks: Playbook[] }
export interface Runtime { available: boolean; knownHosts: boolean }

function collection<T extends Item, Extra = object>(path: string) {
  return {
    list: (signal: AbortSignal) => request<T[]>({ url: path, signal }),
    save: (data: Partial<T> & Extra) => req<T>({ url: data.id ? path + '/' + data.id : path, method: data.id ? 'PUT' : 'POST', data }),
    remove: (item: Item) => req({ url: path + '/' + item.id, method: 'DELETE', params: { version: item.version } }),
  }
}
const hosts = collection<Host, { previousHostKey?: string }>('/ansible/hosts')
const credentials = collection<Credential, { secret?: string; passphrase?: string }>('/credentials')
const playbooks = collection<Playbook>('/ansible/playbooks')
const ref = ({ id, version }: Item) => ({ id, version })

export const automation = {
  hosts, credentials, playbooks,
  importHosts: (data: Omit<Host, 'id' | 'updatedAt' | 'version'>[]) => req<number>({ url: '/ansible/hosts/import', method: 'POST', data }),
  runtime: (signal: AbortSignal) => request<Runtime>({ url: '/ansible/runtime', signal }),
  catalog: async (signal: AbortSignal): Promise<Catalog> => {
    const [h, c, p] = await Promise.all([hosts.list(signal), credentials.list(signal), playbooks.list(signal)])
    return { hosts: h, credentials: c, playbooks: p }
  },
  playbook: (id: string) => req<Playbook>({ url: '/ansible/playbooks/' + id }),
  syntax: (content: string) => req({ url: '/ansible/syntax', method: 'POST', data: { content } }),
  jobs: (page: number, state: string, search: string, signal: AbortSignal) =>
    request<JobPage>({ url: '/ansible/jobs', params: { page, state, search }, signal }),
  job: (id: number, signal?: AbortSignal) => request<Job>({ url: '/ansible/jobs/' + id, signal }),
  submit: ({ hosts, playbook, credential, check, forks, timeout, tags, vars }: Spec) => req<{ id: number; reused?: boolean }>({
    url: '/ansible/jobs', method: 'POST',
    data: { playbook: ref(playbook), credential: ref(credential), hosts: hosts.map(ref), check, forks, timeout, tags, vars },
  }),
  cancel: (id: number) => req({ url: '/ansible/jobs/' + id + '/cancel', method: 'POST' }),
}
