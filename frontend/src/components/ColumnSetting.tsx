import { Button, Checkbox, Popover } from 'antd'
import { SettingOutlined } from '@ant-design/icons'

interface Props {
  items: { key: string; title: string }[]
  value: string[]
  onChange: (v: string[]) => void
}

/** 列显示设置（列表右上角设置图标）。 */
export default function ColumnSetting({ items, value, onChange }: Props) {
  return (
    <Popover
      trigger="click"
      placement="bottomRight"
      title="列显示设置"
      content={
        <Checkbox.Group value={value} onChange={(v) => onChange(v as string[])} style={{ display: 'flex', flexDirection: 'column', gap: 8, minWidth: 140 }}>
          {items.map((it) => (
            <Checkbox key={it.key} value={it.key}>
              {it.title}
            </Checkbox>
          ))}
        </Checkbox.Group>
      }
    >
      <Button icon={<SettingOutlined />} aria-label="列显示设置" />
    </Popover>
  )
}
