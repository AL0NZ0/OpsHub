import { Alert, Modal, Skeleton, Typography } from 'antd'
import { alertApi } from '../../api'
import LoadError from '../../components/LoadError'
import { useRemote } from '../../hooks'

const names: Record<string, string> = {
  alertmanager: 'Alertmanager',
  nightingale: '夜莺 Nightingale',
  generic: '通用格式',
}

export default function IngestDialog({ open, onClose }: { open: boolean; onClose: () => void }) {
  const info = useRemote(open ? 'ingest-info' : null, alertApi.ingestInfo)
  const config = info.data
  return (
    <Modal title="告警接入地址" open={open} onCancel={onClose} footer={null} width={680}>
      <LoadError {...info} />
      {info.loading && <Skeleton active paragraph={{ rows: 5 }} />}
      {!info.loading && !info.error && config && (
        <>
          <Alert
            showIcon
            type={config.tokenRequired ? 'info' : 'warning'}
            message={config.tokenRequired ? '本平台已开启 Webhook 鉴权：推送时必须携带 token' : '本平台未开启 Webhook 鉴权'}
            description={config.tokenRequired
              ? '请向平台管理员获取令牌，替换下方占位符后填入推送方的请求头。仅填写地址会收到 HTTP 401。'
              : '当前接入地址无需令牌。建议限制访问来源，并在部署时配置 OPSHUB_WEBHOOK_TOKEN。'}
          />
          {config.tokenRequired && (
            <div style={{ marginTop: 16 }}>
              <div className="section-title">请求头</div>
              <Typography.Paragraph className="mono" copyable>{config.tokenHeader + ': <你的 OPSHUB_WEBHOOK_TOKEN>'}</Typography.Paragraph>
              {config.tokenBearer && <Typography.Paragraph type="secondary">支持 Bearer 认证的推送方也可以使用 <Typography.Text code>Authorization: Bearer &lt;token&gt;</Typography.Text>。请避免把令牌拼到 URL 中，防止被访问日志记录。</Typography.Paragraph>}
            </div>
          )}
          <p>选择对应的接入地址，用 POST 发送 JSON 报文。</p>
          {config.sources.map(source => (
            <div key={source}>
              <div className="section-title">{names[source] || source}</div>
              <Typography.Paragraph className="mono" copyable style={{ overflowWrap: 'anywhere' }}>{window.location.origin + config.basePath + '/' + source}</Typography.Paragraph>
            </div>
          ))}
          <Typography.Text type="secondary">收到 HTTP 400 请检查来源和报文格式。成功响应中的 received 表示接收条数，转发结果请查看通知记录。测试报文也会触发匹配的通知。</Typography.Text>
        </>
      )}
    </Modal>
  )
}
