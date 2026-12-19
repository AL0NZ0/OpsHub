/**
 * PromQL 表达式的自动补全引擎（对齐 Grafana / 夜莺查询编辑器）：
 * - 指标名上下文（任意表达式位置，不在 {} 内）：匹配指标名
 * - 标签名上下文（up{|}、up{job=...,|}）：匹配标签名
 * - 标签值上下文（up{job=|、up{job="|、up{job=~"|）：匹配该标签的取值
 * - 匹配规则：大小写不敏感的「连续子串优先 + 顺序子序列模糊」，命中下标返回给界面高亮
 * - 上下文约束：字符串内、标签匹配器内不会误弹指标名；[5m] 时长、数字开头 token、# 注释行不触发
 */

export interface AcMatch {
  name: string
  /** 命中字符在候选项中的下标（升序，连续命中会连续出现） */
  indices: number[]
}

export interface AcResult {
  items: AcMatch[]
  /** 截断前的命中总数 */
  total: number
}

export type CompletionKind = 'metric' | 'labelName' | 'labelValue' | 'none'

export interface CompletionCtx {
  kind: CompletionKind
  /** 光标左侧正在输入的标识符/前缀 */
  token: string
  /** 需要被替换的片段起止下标 */
  start: number
  end: number
  valid: boolean
  /** labelValue 上下文：所属标签名 */
  labelName?: string
  /** labelValue 上下文：是否已位于引号内 */
  quoted?: boolean
  /** 光标是否处于引号字符串内（用于括号自动闭合的上下文判断） */
  inString: boolean
  braceDepth: number
}

const IDENT_CHAR = /[A-Za-z0-9_:]/
const LABEL_IDENT_CHAR = /[A-Za-z0-9_]/
/** 标签名 + 匹配符，如 `job=` / `job =~`（右侧尚未开始输入值） */
const MATCHER_OP = /^\s*([A-Za-z_][A-Za-z0-9_]*)\s*(=~|!~|!=|=)\s*$/
/** 标签名 + 匹配符 + 未加引号的值前缀，如 `job=no` / `job=~node|` */
const UNQUOTED_VALUE = /^\s*([A-Za-z_][A-Za-z0-9_]*)\s*(=~|!~|!=|=)\s*([^\s,}"'`]*)$/

function noneCtx(inString: boolean, braceDepth: number): CompletionCtx {
  return { kind: 'none', token: '', start: 0, end: 0, valid: false, inString, braceDepth }
}

export function completionContext(text: string, caret: number): CompletionCtx {
  const pos = Math.max(0, Math.min(caret, text.length))

  // 单遍扫描光标之前的文本：跟踪引号字符串、花括号深度与当前标签片段起点
  let braceDepth = 0
  let inString = false
  let quoteChar = ''
  let quoteStart = -1
  let segStart = -1
  let escaped = false
  for (let i = 0; i < pos; i++) {
    const c = text[i]
    if (inString) {
      if (escaped) {
        escaped = false
        continue
      }
      if (c === '\\') {
        escaped = true
        continue
      }
      if (c === quoteChar) {
        inString = false
        quoteChar = ''
        quoteStart = -1
      }
      continue
    }
    if (c === '"' || c === "'" || c === '`') {
      inString = true
      quoteChar = c
      quoteStart = i
      escaped = false
      continue
    }
    if (c === '{') {
      braceDepth++
      if (braceDepth === 1) segStart = i + 1
      continue
    }
    if (c === '}') {
      if (braceDepth > 0) braceDepth--
      if (braceDepth === 0) segStart = -1
      continue
    }
    if (c === ',' && braceDepth === 1) segStart = i + 1
  }

  // 1) 光标处于引号字符串内
  if (inString) {
    if (braceDepth > 0 && segStart >= 0 && quoteStart >= segStart) {
      const before = text.slice(segStart, quoteStart)
      const m = MATCHER_OP.exec(before)
      if (m) {
        return {
          kind: 'labelValue',
          token: text.slice(quoteStart + 1, pos),
          start: quoteStart + 1,
          end: pos,
          valid: true,
          labelName: m[1],
          quoted: true,
          inString: true,
          braceDepth,
        }
      }
    }
    return noneCtx(true, braceDepth)
  }

  // 2) 光标处于 {...} 标签匹配器内
  if (braceDepth > 0) {
    if (segStart < 0) segStart = 0
    const seg = text.slice(segStart, pos)

    // 2a) 已输入匹配符：补全标签值（支持未加引号直接输入，选中时自动包引号）
    const uv = UNQUOTED_VALUE.exec(seg)
    if (uv) {
      const afterOp = uv[3]
      return {
        kind: 'labelValue',
        token: afterOp,
        start: pos - afterOp.length,
        end: pos,
        valid: true,
        labelName: uv[1],
        quoted: false,
        inString: false,
        braceDepth,
      }
    }

    // 2b) 标签片段只含空白或标签名前缀：补全标签名
    let ls = pos
    while (ls > segStart && LABEL_IDENT_CHAR.test(text[ls - 1])) ls--
    const token = text.slice(ls, pos)
    let le = pos
    while (le < text.length && LABEL_IDENT_CHAR.test(text[le])) le++
    const lead = text.slice(segStart, ls)
    if (/^\s*$/.test(lead) && (token === '' || /^[A-Za-z_]/.test(token))) {
      return {
        kind: 'labelName',
        token,
        start: ls,
        end: le,
        valid: true,
        inString: false,
        braceDepth,
      }
    }
    return noneCtx(false, braceDepth)
  }

  // 3) 指标名上下文（不在 {} 与字符串内）
  // 3a) PromQL 行注释 # 之后不提示
  const lineStart = text.lastIndexOf('\n', pos - 1) + 1
  const lineBefore = text.slice(lineStart, pos)
  const firstNonSpace = lineBefore.search(/\S/)
  if (firstNonSpace >= 0 && lineBefore[firstNonSpace] === '#') return noneCtx(false, 0)

  let ms = pos
  while (ms > 0 && IDENT_CHAR.test(text[ms - 1])) ms--
  let me = pos
  while (me < text.length && IDENT_CHAR.test(text[me])) me++
  const token = text.slice(ms, pos)
  const prev = ms > 0 ? text[ms - 1] : ''
  const first = token[0] || ''
  // 指标名（含 recording rule）必须匹配 [a-zA-Z_:][a-zA-Z0-9_:]*，且不能紧跟 '['（如 [5m] 时长）
  const valid = prev !== '[' && (token === '' || /[A-Za-z_:]/.test(first))
  return { kind: 'metric', token, start: ms, end: me, valid, inString: false, braceDepth: 0 }
}

function isBoundary(s: string, i: number): boolean {
  if (i === 0) return true
  const prev = s[i - 1]
  return prev === '_' || prev === ':' || prev === '-' || prev === '/'
}

function scoreName(name: string, q: string, fuzzy: boolean): { indices: number[]; score: number } | null {
  const low = name.toLowerCase()

  // 1) 连续子串命中优先：越靠前、位于词边界、整体完全相等得分越高
  const at = low.indexOf(q)
  if (at >= 0) {
    const indices: number[] = []
    for (let i = at; i < at + q.length; i++) indices.push(i)
    let score = 1000 - at * 4 - name.length * 0.5
    if (at === 0) score += 250
    else if (isBoundary(low, at)) score += 120
    if (low === q) score += 600
    return { indices, score }
  }

  // 2) 顺序子序列模糊命中（如 uo → q-u-o-rum / upstream_..._overflow）：
  //    词边界命中加分、间隔越大扣分越多；标签值（IP / 服务名）场景可关闭，避免松散噪声
  if (!fuzzy) return null
  const indices: number[] = []
  let qi = 0
  let boundary = 0
  let prevHit = -1
  let gaps = 0
  for (let i = 0; i < low.length && qi < q.length; i++) {
    if (low[i] === q[qi]) {
      indices.push(i)
      if (isBoundary(low, i)) boundary++
      if (prevHit >= 0 && i > prevHit + 1) gaps += i - prevHit - 1
      prevHit = i
      qi++
    }
  }
  if (qi < q.length) return null
  const score = 420 + boundary * 45 - gaps * 4 - indices[0] * 2 - name.length * 0.4
  return { indices, score }
}

/** 对指标名 / 标签名 / 标签值通用的候选匹配与排序 */
export function matchNames(names: string[], query: string, limit = 100, fuzzy = true): AcResult {
  const q = query.toLowerCase()
  if (!q) {
    return { items: names.slice(0, limit).map((name) => ({ name, indices: [] })), total: names.length }
  }
  const scored: { name: string; indices: number[]; score: number }[] = []
  for (const name of names) {
    const hit = scoreName(name, q, fuzzy)
    if (hit) scored.push({ name, indices: hit.indices, score: hit.score })
  }
  scored.sort(
    (a, b) => b.score - a.score || a.name.length - b.name.length || (a.name < b.name ? -1 : a.name > b.name ? 1 : 0),
  )
  return {
    items: scored.slice(0, limit).map(({ name, indices }) => ({ name, indices })),
    total: scored.length,
  }
}
