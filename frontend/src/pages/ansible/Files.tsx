import { useEffect, useRef, useState } from 'react'
import { App, Button, Dropdown, Empty, Input, Modal, Progress, Spin } from 'antd'
import { ArrowUpOutlined, DownloadOutlined, FileOutlined, FolderFilled, FolderAddOutlined, HomeOutlined, MoreOutlined, ReloadOutlined, UploadOutlined } from '@ant-design/icons'
import dayjs from 'dayjs'
import { remote, type Entry, type Target } from '../../api/ssh'
import { can } from '../../auth'
import { useRemote } from '../../hooks'
import LoadError from '../../components/LoadError'

const join = (dir: string, name: string) => (dir === '/' ? '' : dir) + '/' + name
const size = (n: number) => n < 1024 ? n + ' B' : n < 1048576 ? (n / 1024).toFixed(1) + ' KB' : (n / 1048576).toFixed(1) + ' MB'

export default function Files({ target }: {target: Target}) {
  const { message, modal } = App.useApp()
  const [path, setPath] = useState('')
  const [input, setInput] = useState('')
  const [query, setQuery] = useState('')
  const [name, setName] = useState('')
  const [editing, edit] = useState<Entry | null>()
  const [saving, setSaving] = useState(false)
  const [transfer, setTransfer] = useState<{ label: string; percent: number }>()
  const uploader = useRef<HTMLInputElement>(null)
  const abort = useRef<AbortController>()
  const write = can('ssh:write')
  const resource = useRemote(path, signal => remote.list(target, path, signal))
  const dir = resource.data?.path
  const items = (resource.data?.items || []).filter(f => f.name.toLowerCase().includes(query.toLowerCase()))
    .sort((a, b) => Number(b.kind === 'dir') - Number(a.kind === 'dir') || a.name.localeCompare(b.name))
  useEffect(() => { setInput(dir || path) }, [dir, path])
  useEffect(() => () => abort.current?.abort(), [])
  function go(next: string) {
    setQuery('')
    const normalized = next.replace(/\/+/g, '/').replace(/(.+)\/$/, '$1')
    if (normalized === path) void resource.reload()
    else setPath(normalized)
  }
  async function change(action: string, item?: Entry) {
    if (!dir) return
    setSaving(true)
    try {
      await remote.change(target, action, join(dir, item?.name || name), action === 'rename' ? name : undefined)
      edit(undefined)
      message.success('操作成功')
      void resource.reload()
    } catch (error) { message.error((error as Error).message) } finally { setSaving(false) }
  }
  async function move(files: File[] | Entry) {
    if (!dir || abort.current) return
    const controller = new AbortController()
    abort.current = controller
    const signal = controller.signal
    let count = 0
    try {
      if (Array.isArray(files)) {
        for (const file of files) {
          if (signal.aborted) return
          if (file.size > 2 * 1024 ** 3) throw Error(file.name + ' 超出单文件 2 GiB 限制')
          const progress = (percent: number) => setTransfer({ label: '上传 ' + (count + 1) + '/' + files.length + ' · ' + file.name, percent })
          progress(0)
          await remote.upload(target, join(dir, file.name), file, signal, progress)
          count++
        }
        message.success('已上传 ' + count + ' 个文件')
      } else {
        const progress = (percent: number) => setTransfer({ label: '下载 · ' + files.name, percent })
        progress(0)
        await remote.download(target, join(dir, files.name), files, signal, progress)
        message.success('下载完成')
      }
    } catch (error) {
      if (signal.aborted || (error as Error).name === 'AbortError') message.info('传输已取消')
      else message.error((count ? '已上传 ' + count + ' 个，后续传输中止。' : '') + (error as Error).message)
    } finally {
      if (Array.isArray(files) && !signal.aborted) void resource.reload()
      abort.current = undefined
      setTransfer(undefined)
    }
  }
  const disabled = !!transfer || !dir || resource.loading
  return <div className="ssh-files" onDragOver={e => e.preventDefault()} onDrop={e => {
    e.preventDefault()
    if (write && !disabled && e.dataTransfer.files.length) void move([...Array.from(e.dataTransfer.files)])
  }}>
    <div className="toolbar">
      <strong>SFTP 文件</strong>
      <Input placeholder="筛选文件" allowClear value={query} onChange={e => setQuery(e.target.value)} style={{ width: 140, marginRight: 'auto' }} />
      {write && <>
        <input type="file" multiple style={{ display: 'none' }} ref={uploader} onChange={e => {
          const list = Array.from(e.target.files || [])
          e.target.value = ''
          if (list.length) void move(list)
        }} />
        <Button disabled={disabled} icon={<FolderAddOutlined />} onClick={() => { setName(''); edit(null) }}>新建目录</Button>
        <Button type="primary" disabled={disabled} icon={<UploadOutlined />} onClick={() => uploader.current?.click()}>上传文件</Button>
      </>}
    </div>
    <div className="ssh-path">
      <Button title="用户主目录" icon={<HomeOutlined />} onClick={() => go('')} />
      <Button title="上一级" icon={<ArrowUpOutlined />} disabled={!dir || dir === '/'} onClick={() => go(dir!.slice(0, dir!.lastIndexOf('/')) || '/')} />
      <Input aria-label="远端路径" value={input} placeholder="输入绝对路径，按回车跳转" onChange={e => setInput(e.target.value)} onPressEnter={() => go(input)} />
      <Button title="刷新目录" icon={<ReloadOutlined />} onClick={() => resource.reload()} />
    </div>
    {transfer && <div><div className="toolbar"><span className="ssh-transfer">{transfer.label}</span><Button size="small" onClick={() => abort.current?.abort()}>取消传输</Button></div><Progress percent={transfer.percent} size="small" /></div>}
    <LoadError {...resource} />
    <div className="ssh-scroll">
      <Spin spinning={resource.loading}>
        <div className="ssh-row ssh-label"><span>文件名</span><span>大小</span><span>权限</span><span>修改时间</span><span>操作</span></div>
        {items.map(f => <div className="ssh-row" key={f.name}>
          <div className="ssh-name" title={f.name}>{f.kind === 'dir'
            ? <button className="auto-link" onClick={() => go(join(dir!, f.name))}><FolderFilled style={{ color: '#ecac36' }} />　{f.name}</button>
            : <span><FileOutlined />　{f.name}{f.kind === 'link' && ' ↗'}</span>}</div>
          <span>{f.kind === 'file' ? size(f.size) : '—'}</span>
          <code>{f.mode}</code><span>{dayjs(f.modified).format('YYYY-MM-DD HH:mm')}</span>
          <div>
            {f.kind === 'file' && <Button disabled={disabled} type="text" title={'下载 ' + f.name} icon={<DownloadOutlined />} onClick={() => move(f)} />}
            {write && <Dropdown trigger={['click']} disabled={disabled} menu={{
              items: [{ key: 'rename', label: '重命名' }, { key: 'remove', label: '删除', danger: true }],
              onClick: ({ key }) => {
                if (key === 'rename') { setName(f.name); edit(f) }
                else modal.confirm({ title: '删除远端文件或空目录？', content: target.host.name + ' · ' + join(dir!, f.name), okText: '确认删除', okButtonProps: { danger: true }, onOk: () => change('remove', f) })
              },
            }}><Button title={'管理 ' + f.name} type="text" icon={<MoreOutlined />} /></Dropdown>}
          </div>
        </div>)}
        {!items.length && !resource.loading && !resource.error && <Empty description={query ? '没有匹配的文件' : '空目录'} />}
      </Spin>
    </div>
    <div className="updated">{items.length} 项　{write ? '可拖入多个文件上传 · 每个最多 2 GiB · 不覆盖同名文件' : '仅浏览与下载'}</div>
    <Modal open={editing !== undefined} title={editing ? '重命名' : '新建目录'} onCancel={() => edit(undefined)}
      confirmLoading={saving} okButtonProps={{ disabled: !name.trim() || /[\\/]/.test(name) || ['.', '..', editing?.name].includes(name) }}
      onOk={() => change(editing ? 'rename' : 'mkdir', editing || undefined)}>
      <Input aria-label="远端名称" value={name} maxLength={255} onChange={e => setName(e.target.value)} />
    </Modal>
  </div>
}
