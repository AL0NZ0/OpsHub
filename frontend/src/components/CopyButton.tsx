import type { CSSProperties, ReactNode } from 'react'
import { Button, Tooltip, message } from 'antd'
import { CopyOutlined } from '@ant-design/icons'

/** 复制文本：优先 Clipboard API，非 HTTPS / 无权限场景回退 execCommand。 */
export function copyText(text: string, okMsg = '已复制') {
  if (!text) return
  const fallback = () => {
    try {
      const ta = document.createElement('textarea')
      ta.value = text
      ta.style.position = 'fixed'
      ta.style.opacity = '0'
      document.body.appendChild(ta)
      ta.select()
      const ok = document.execCommand('copy')
      document.body.removeChild(ta)
      if (ok) message.success(okMsg)
      else message.error('复制失败，请手动选择文本复制')
    } catch {
      message.error('复制失败，请手动选择文本复制')
    }
  }
  if (navigator.clipboard?.writeText) {
    navigator.clipboard.writeText(text).then(() => message.success(okMsg)).catch(fallback)
  } else {
    fallback()
  }
}

interface CopyButtonProps {
  text: string
  okMsg?: string
  tooltip?: string
  ariaLabel?: string
  children?: ReactNode
  size?: 'small' | 'middle' | 'large'
  type?: 'text' | 'default' | 'primary' | 'dashed' | 'link'
  className?: string
  style?: CSSProperties
}

/** 小复制按钮：使用 stoppropagation 避免触发所在单元格/行的点击事件。 */
export default function CopyButton({
  text,
  okMsg = '已复制',
  tooltip = '复制',
  ariaLabel,
  children,
  size = 'small',
  type = 'text',
  className,
  style,
}: CopyButtonProps) {
  const btn = (
    <Button
      size={size}
      type={type}
      icon={<CopyOutlined />}
      className={className}
      style={style}
      aria-label={ariaLabel || (typeof children === 'string' ? children : tooltip)}
      onClick={(e) => {
        e.stopPropagation()
        copyText(text, okMsg)
      }}
    >
      {children}
    </Button>
  )
  if (!children && tooltip) {
    return (
      <Tooltip title={tooltip}>
        {btn}
      </Tooltip>
    )
  }
  return btn
}
