import type { ReactNode } from 'react'
import { Button, Input, Popover, Select, Space } from 'antd'
import { DeleteOutlined, DownOutlined, PlusOutlined, SearchOutlined } from '@ant-design/icons'
import type { LabelFilter, SearchState } from '../search'

export interface SearchFieldOption {
  value: string
  label: string
}

interface Props {
  fields: SearchFieldOption[]
  value: SearchState
  onChange: (s: SearchState) => void
  /** 为 false 时不显示「标签过滤」（例如事件没有 labels） */
  showLabelFilter?: boolean
  placeholder?: string
  /** 搜索框左侧的筛选项（例如命名空间下拉），与搜索栏同一行排布 */
  left?: ReactNode
  /** 搜索栏右侧的图标按钮（列设置 / 刷新等） */
  right?: ReactNode
}

function LabelFilterPanel({ value, onChange }: { value: LabelFilter[]; onChange: (v: LabelFilter[]) => void }) {
  const setAt = (i: number, patch: Partial<LabelFilter>) => {
    const next = value.map((f, idx) => (idx === i ? { ...f, ...patch } : f))
    onChange(next)
  }
  return (
    <div style={{ width: 300 }}>
      <div style={{ fontSize: 12, color: '#86909c', marginBottom: 8 }}>按标签精确过滤（多个标签为 AND 关系，值留空表示只要求存在该 key）</div>
      {value.length === 0 && <div style={{ fontSize: 13, color: '#86909c', padding: '6px 0 10px' }}>暂未添加标签条件</div>}
      {value.map((f, i) => (
        <div key={i} style={{ display: 'flex', gap: 6, marginBottom: 6 }}>
          <Input size="small" placeholder="key" value={f.key} onChange={(e) => setAt(i, { key: e.target.value })} />
          <Input size="small" placeholder="value" value={f.value} onChange={(e) => setAt(i, { value: e.target.value })} />
          <Button size="small" type="text" danger icon={<DeleteOutlined />} onClick={() => onChange(value.filter((_, idx) => idx !== i))} />
        </div>
      ))}
      <Button size="small" type="dashed" icon={<PlusOutlined />} block style={{ marginTop: 4 }} onClick={() => onChange([...value, { key: '', value: '' }])}>
        添加标签条件
      </Button>
    </div>
  )
}

/** 资源列表筛选栏：命名空间等下钻筛选项 + 字段下拉 + 关键字输入（实时过滤）+ 标签过滤，右侧图标按钮。 */
export default function ResourceSearch({ fields, value, onChange, showLabelFilter = true, placeholder = '请输入', left, right }: Props) {
  const activeFilters = value.labelFilters.filter((f) => f.key.trim() !== '').length
  return (
    <div className="list-toolbar">
      {left}
      <Space.Compact className="res-search-group">
        <Select
          value={value.field}
          onChange={(field) => onChange({ ...value, field })}
          options={fields}
          style={{ width: 100 }}
          popupMatchSelectWidth={false}
          aria-label="搜索字段"
        />
        <Input
          allowClear
          value={value.keyword}
          placeholder={placeholder}
          onChange={(e) => onChange({ ...value, keyword: e.target.value })}
          style={{ width: 266 }}
          aria-label="搜索关键字"
        />
        <Button icon={<SearchOutlined />} style={{ width: 34 }} aria-label="搜索" />
      </Space.Compact>
      {showLabelFilter && (
        <Popover
          trigger="click"
          placement="bottomLeft"
          title="标签过滤"
          content={
            <LabelFilterPanel
              value={value.labelFilters}
              onChange={(labelFilters) => onChange({ ...value, labelFilters })}
            />
          }
        >
          <Button className="res-label-filter-btn">
            标签过滤{activeFilters > 0 ? ` (${activeFilters})` : ''}
            <DownOutlined style={{ fontSize: 9, opacity: 0.6 }} />
          </Button>
        </Popover>
      )}
      {right && <div className="list-toolbar-right">{right}</div>}
    </div>
  )
}
