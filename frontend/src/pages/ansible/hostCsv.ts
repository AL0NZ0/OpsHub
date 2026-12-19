import type { Host } from '../../api/ansible'

export const importLimitKB = 12 * 1024
export const importLimitRows = 1000

type HostFields = Omit<Host, 'id' | 'updatedAt' | 'version'>
const columns = ['name', 'address', 'port', 'group', 'username', 'enabled', 'hostKey'] as const
const template: HostFields[] = [
  { name: 'web-01', address: '192.0.2.10', port: 22, group: 'web', username: 'kylin', enabled: true },
  { name: 'web-02', address: '192.0.2.11', port: 22, group: 'web', username: 'deploy', enabled: false },
]

function csvField(field: string | number | boolean = '') {
  let value = String(field)
  if (/^\s*[=+@-]/.test(value)) value = "'" + value
  return /[",\r\n]/.test(value) ? '"' + value.replace(/"/g, '""') + '"' : value
}

export function downloadHosts(hosts?: HostFields[]) {
  // 只导出清单字段，hostKey 是服务器公钥。
  const lines = (hosts || template).map(host => columns.map(k => csvField(host[k])).join(','))
  const blob = new Blob(['\uFEFF', columns.join(','), '\r\n', lines.join('\r\n'), '\r\n'], { type: 'text/csv;charset=utf-8' })
  const link = document.createElement('a')
  link.href = URL.createObjectURL(blob)
  link.download = hosts ? 'opshub-hosts-' + new Date().toISOString().slice(0, 10) + '.csv' : 'opshub-hosts-template.csv'
  link.click()
  setTimeout(() => URL.revokeObjectURL(link.href), 1000)
}

// 主机字段（含 OpenSSH 公钥）均为单行，兼容 CSV 转义和从表格直接粘贴的制表符。
function splitRow(line: string) {
  const separator = line.includes('\t') ? '\t' : ','
  const fields: string[] = []
  let quoted = false
  let field = ''
  for (let i = 0; i < line.length; i++) {
    const ch = line[i]
    if (ch === '"') {
      if (quoted && line[i + 1] === '"') { field += '"'; i++ }
      else quoted = !quoted
    } else if (!quoted && ch === separator) {
      fields.push(field.trim())
      field = ''
    } else field += ch
  }
  if (quoted) throw Error('引号未闭合')
  fields.push(field.trim())
  return fields
}

export function parseHosts(text: string, login: string, defaultGroup: string) {
  const hosts: HostFields[] = []
  const names = new Set<string>()
  const addresses = new Set<string>()
  let first = true
  let row = 0
  try {
    if (new Blob([text]).size > importLimitKB * 1024) return { hosts: [], error: '文件超过 12 MiB，请拆分后导入' }
    for (const line of text.replace(/^\uFEFF/, '').split(/\r\n?|\n/)) {
      row++
      if (!line.trim()) continue
      if (line.length > 10240) throw Error('单行过长，请检查主机公钥或换行符')
      const fields = splitRow(line)
      const [name, address, port, group, user, status, hostKey] = fields
      if (first) {
        first = false
        if (name === 'name' && address === 'address' && port === 'port') {
          if (fields.some((key, i) => key !== columns[i])) throw Error('表头列顺序不正确，请参考模板')
          continue
        }
      }
      if (hosts.length === importLimitRows) throw Error('每批最多 ' + importLimitRows + ' 台，请拆分文件后再导入')
      if (fields.length > columns.length) throw Error('列数超过 7 列，请参考模板')
      if (!name || !address) throw Error('请填写别名和地址')
      const username = user || login.trim()
      if (!username) throw Error('请填写登录用户，或在上方设置默认登录用户')
      const number = Number(port || '22')
      if (port && (!/^\d+$/.test(port) || number < 1 || number > 65535)) throw Error('端口需为 1–65535 的整数')
      if (status && !/^(true|false|1|0|启用|停用)$/i.test(status)) throw Error('启用状态请填写 true 或 false')
      const endpoint = address.toLowerCase() + ':' + number
      if (names.has(name)) throw Error('别名与前面的记录重复')
      if (addresses.has(endpoint)) throw Error('地址和端口与前面的记录重复')
      names.add(name)
      addresses.add(endpoint)
      hosts.push({ name, address, port: number, group: group || defaultGroup.trim() || 'default', username,
        enabled: !/^(false|0|停用)$/i.test(status), hostKey })
    }
    if (new Blob([JSON.stringify(hosts)]).size > importLimitKB * 1024) throw Error('请求超过 12 MiB，请拆分文件后再导入')
    return { hosts, error: '' }
  } catch (err) {
    return { hosts: [], error: '第 ' + row + ' 行：' + (err as Error).message }
  }
}
