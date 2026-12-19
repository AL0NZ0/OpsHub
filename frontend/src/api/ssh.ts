import { request, tokenStore } from './client'
import type { Credential, Host } from './ansible'

export interface Target { host: Host; credential: Credential }
export interface Entry { name: string; kind: 'dir' | 'file' | 'link' | 'special'; size: number; mode: string; modified: string }
export interface Directory { path: string; items: Entry[] }
type Progress = (n: number) => void

function endpoint(t: Target, action: string, path?: string, name?: string) {
  const params = new URLSearchParams({ credential: t.credential.id, credentialVersion: String(t.credential.version), hostVersion: String(t.host.version) })
  if (path) params.set('path', path)
  if (name) params.set('name', name)
  return '/ssh/' + t.host.id + '/' + action + '?' + params
}
export const remote = {
  terminal: (t: Target) => new WebSocket((location.protocol === 'https:' ? 'wss://' : 'ws://') + location.host + '/api/v1' + endpoint(t, 'terminal')),
  list: (t: Target, path: string, signal: AbortSignal) => request<Directory>({ url: endpoint(t, 'list', path), method: 'POST', signal, timeout: 50000 }),
  change: (t: Target, action: string, path: string, name?: string) => request({ url: endpoint(t, action, path, name), method: 'POST' }),
  upload: (t: Target, path: string, data: File, signal: AbortSignal, progress: Progress) =>
    request({ url: endpoint(t, 'upload', path), method: 'POST', headers: { 'Content-Type': 'application/octet-stream' }, data, timeout: 3600000, signal,
      onUploadProgress: e => progress(data.size ? Math.floor(e.loaded / data.size * 99) : 99) }),
  async download(t: Target, path: string, entry: Entry, signal: AbortSignal, progress: Progress) {
    const picker = (window as Window & { showSaveFilePicker?: (o: { suggestedName: string }) => Promise<{ createWritable(): Promise<WritableStream<Uint8Array>> }> }).showSaveFilePicker
    const handle = picker ? await picker.call(window, { suggestedName: entry.name }) : undefined
    if (!handle && entry.size > 512 * 1024 ** 2) throw Error('大文件请使用支持直接写入磁盘的浏览器，并通过 HTTPS 访问')
    const res = await fetch('/api/v1' + endpoint(t, 'download', path), { method: 'POST', headers: { Authorization: 'Bearer ' + tokenStore.get() }, signal })
    if (!res.ok || !res.body) throw Error((await res.json()).message || '下载失败')
    const size = Number(res.headers.get('content-length'))
    if (size !== entry.size) { await res.body.cancel(); throw Error('文件大小发生变化，请刷新目录') }
    let received = 0
    const stream = res.body.pipeThrough(new TransformStream<Uint8Array, Uint8Array>({
      transform(chunk, controller) {
        received += chunk.length
        progress(Math.floor(received / Math.max(1, size) * 100))
        controller.enqueue(chunk)
      },
      flush() { if (received !== size) throw Error('下载中断') },
    }))
    if (handle) return stream.pipeTo(await handle.createWritable(), { signal })
    const url = URL.createObjectURL(await new Response(stream).blob())
    const link = document.createElement('a')
    link.href = url
    link.download = entry.name
    link.click()
    setTimeout(() => URL.revokeObjectURL(url), 60000)
  },
}
