import { Popover, Tag } from 'antd'
import { TagOutlined } from '@ant-design/icons'

/** 表格「标签」列：标签图标 + 弹出显示全部 labels（列表的标签列）。 */
export default function LabelsTag({ labels }: { labels?: Record<string, string> | null }) {
  const entries = Object.entries(labels || {})
  return (
    <Popover
      trigger="click"
      placement="bottomLeft"
      title={`标签（${entries.length}）`}
      content={
        entries.length ? (
          <div style={{ maxWidth: 380, display: 'flex', flexWrap: 'wrap', gap: 6 }}>
            {entries.map(([k, v]) => (
              <Tag key={k} style={{ margin: 0, whiteSpace: 'normal', wordBreak: 'break-all' }}>
                {k}={v}
              </Tag>
            ))}
          </div>
        ) : (
          <span style={{ color: '#86909c' }}>该资源没有标签</span>
        )
      }
    >
      <span className={`label-ico ${entries.length ? '' : 'is-empty'}`} title={entries.length ? `${entries.length} 个标签` : '无标签'}>
        <TagOutlined />
      </span>
    </Popover>
  )
}
