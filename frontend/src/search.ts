export interface LabelFilter {
  key: string
  value: string
}

export interface SearchState {
  field: string
  keyword: string
  labelFilters: LabelFilter[]
}

export function emptySearch(field = 'name'): SearchState {
  return { field, keyword: '', labelFilters: [] }
}

function toText(v: any): string {
  if (v === undefined || v === null) return ''
  if (typeof v === 'string') return v
  if (typeof v === 'number' || typeof v === 'boolean') return String(v)
  if (Array.isArray(v)) return v.map(toText).filter(Boolean).join(' ')
  return JSON.stringify(v)
}

/** 按搜索字段从行对象中提取可匹配文本；支持常见云平台风格的 名称/命名空间/标签/镜像/状态/IP 等字段。 */
function fieldText(r: any, field: string): string {
  switch (field) {
    case 'all':
      return toText(r)
    case 'labels':
      return r.labels ? Object.entries(r.labels).map(([k, v]) => `${k}=${v}`).join(' ') : ''
    case 'image':
      return [toText(r.image), toText(r.images), toText(r.initImages)].filter(Boolean).join(' ')
    case 'status':
      return [r.status, r.phase, r.state, r.reason, r.type].filter(Boolean).join(' ')
    case 'ip':
      return [r.podIP, r.hostIP, r.clusterIP, r.internalIP, r.externalIP, r.address].filter(Boolean).join(' ')
    case 'object':
      return [r.objectKind, r.objectName].filter(Boolean).join('/')
    case 'keys':
      return toText(r.keys)
    case 'versions':
      return [r.storageVersion, ...(r.servedVersions || []), ...(r.versions || [])].filter(Boolean).join(' ')
    case 'name':
      return toText(r.name)
    case 'namespace':
      return toText(r.namespace)
    default:
      return toText(r[field])
  }
}

/**
 * 统一资源搜索：关键字支持空格分词（AND，忽略大小写）+ 标签过滤（key=value 精确匹配，AND）。
 * 统一交互行为：字段下拉选择匹配范围，标签过滤独立叠加。
 */
export function filterRows<T extends Record<string, any>>(rows: T[], s: SearchState): T[] {
  const tokens = s.keyword.trim().toLowerCase().split(/\s+/).filter(Boolean)
  const lfs = s.labelFilters.filter((f) => f.key.trim() !== '')
  if (!tokens.length && !lfs.length) return rows
  const field = s.field || 'name'
  return rows.filter((r) => {
    for (const lf of lfs) {
      const labels = r.labels || {}
      const k = lf.key.trim()
      if (!(k in labels)) return false
      const want = lf.value.trim()
      if (want !== '' && String(labels[k]) !== want) return false
    }
    if (!tokens.length) return true
    const text = fieldText(r, field).toLowerCase()
    return tokens.every((t) => text.includes(t))
  })
}

export function hasActiveSearch(s: SearchState): boolean {
  return s.keyword.trim() !== '' || s.labelFilters.some((f) => f.key.trim() !== '')
}
