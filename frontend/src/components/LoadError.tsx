import { Alert, Button } from 'antd'

export default function LoadError({ error, reload, updated }: { error?: string; reload: () => void; updated?: Date }) {
  if (!error) return null
  return (
    <Alert className="load-error" showIcon type={updated ? 'warning' : 'error'}
      message={updated ? `刷新失败，当前显示 ${updated.toLocaleTimeString('zh-CN', { hour12: false })} 的数据` : '加载失败'}
      description={error}
      action={<Button size="small" onClick={reload}>重试</Button>}
    />
  )
}
