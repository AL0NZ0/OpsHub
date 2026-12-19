import { useEffect, useState } from 'react'
import { Alert, App, Button, DatePicker, Form, Input, InputNumber, Modal, Radio, Space, Tag, Typography } from 'antd'
import { DeleteOutlined, PlusOutlined, ReloadOutlined, StopOutlined } from '@ant-design/icons'
import dayjs, { type Dayjs } from 'dayjs'
import { useRemote } from '../../hooks'
import LoadError from '../../components/LoadError'
import { fmtTime } from '../../utils'
import { can } from '../../auth'
import { silenceApi, silenceState, humanizeLeft } from '../../api/alertSilences'
import type { SilenceDraft } from '../../api/alertSilences'
import type { AlertSilence } from '../../api/types'
import './alert-silences.css'

const MATCHER_PREVIEW = 3

/** 常用时长，覆盖「临时排查」「半天变更窗口」「长假前批量处理」三类场景。 */
const DURATIONS = [
  { label: '30 分钟', value: 30 },
  { label: '1 小时', value: 60 },
  { label: '4 小时', value: 240 },
  { label: '1 天', value: 60 * 24 },
  { label: '3 天', value: 60 * 24 * 3 },
  { label: '7 天', value: 60 * 24 * 7 },
]

const STATE_TAG: Record<string, { color: string; label: string }> = {
  active: { color: 'processing', label: '生效中' },
  pending: { color: 'warning', label: '待生效' },
  expired: { color: 'default', label: '已结束' },
}

/**
 * 只有否定式条件（如 severity!="info"）等于「拦下几乎所有告警」，
 * 这种写法几乎总是误操作，值得当场提醒。真正的语法校验在服务端，
 * 这里不重复实现一遍，避免两处规则漂移。
 */
function looksBroad(matchers: string[]): boolean {
  return matchers.length > 0 && matchers.every(m => /!~|!=/.test(m))
}

/**
 * 静默表单。抽成独立组件是因为它有两个入口：
 * 「静默」标签页里主动新建，以及在告警详情里对某条告警一键静默（预填匹配条件）。
 */
export function SilenceModal({ open, prefill, onClose, onSaved }: {
  open: boolean
  /** 预填的匹配条件，来自后端下发的 silenceHints。 */
  prefill?: string[]
  onClose: () => void
  onSaved: () => void
}) {
  const { message } = App.useApp()
  const [saving, setSaving] = useState(false)
  const [form] = Form.useForm()
  const [mode, setMode] = useState<'duration' | 'range' | 'permanent'>('duration')
  const [matcherText, setMatcherText] = useState<string[]>([''])
  // 从告警列表一键静默会带出全部标签（不同环境标签集差别很大，写死白名单必然漏）。
  // 十几条条件铺开会把弹窗撑得看不到时长和原因，所以默认只露前几条，其余折起来。
  const [showAll, setShowAll] = useState(false)

  // 每次打开都重置：上一次填的条件留在弹窗里会让人误以为自己已经改过。
  useEffect(() => {
    if (!open) return
    form.resetFields()
    form.setFieldsValue({ minutes: 60 })
    setMode('duration')
    setShowAll(false)
    setMatcherText(prefill && prefill.length ? prefill : [''])
  }, [open, prefill, form])

  const submit = async () => {
    let v: any
    try {
      v = await form.validateFields()
    } catch {
      return
    }
    const matchers = matcherText.map(s => s.trim()).filter(Boolean)
    if (matchers.length === 0) {
      message.error('请至少填写一个匹配条件')
      return
    }
    const draft: SilenceDraft = { matchers, comment: v.comment }
    if (mode === 'permanent') {
      // 永久静默不传到时长也不传结束时间，由后端统一填远期哨兵，避免两边各算一个。
      draft.permanent = true
    } else if (mode === 'duration') {
      draft.minutes = v.minutes
    } else {
      const [start, end] = v.range as [Dayjs, Dayjs]
      // 后端只认 RFC3339。统一走 toISOString() 带上时区偏移，
      // 避免直接拼本地时间导致服务器按其自身时区解释而偏移几小时。
      draft.startsAt = start.toDate().toISOString()
      draft.endsAt = end.toDate().toISOString()
    }
    setSaving(true)
    try {
      await silenceApi.create(draft)
      message.success('静默已创建，命中的告警不再发送通知')
      onSaved()
      onClose()
    } catch {
      // req 已提示具体原因。
    } finally {
      setSaving(false)
    }
  }

  return (
    <Modal
      title="新建静默"
      open={open}
      onCancel={onClose}
      onOk={submit}
      confirmLoading={saving}
      okText="开始静默"
      width={620}
      forceRender
    >
      <Form form={form} layout="vertical" style={{ marginTop: 12 }}>
        <Form.Item
          label="匹配条件"
          required
          extra='语法与发送策略一致：severity="critical"、alertname=~"Disk.*"、team!="platform"。多个条件需同时满足。'
        >
          {matcherText.map((text, index) => {
            // 折叠时不渲染行，但值仍保留在 matcherText 里，提交照样带上。
            if (!showAll && index >= MATCHER_PREVIEW) return null
            return (
              <div className="psilence-matcher-row" key={index}>
                <Input
                  className="mono"
                  value={text}
                  placeholder='alertname="DiskFull"'
                  aria-label={`匹配条件 ${index + 1}`}
                  onChange={e => setMatcherText(prev => prev.map((v, i) => (i === index ? e.target.value : v)))}
                />
                <Button
                  type="text"
                  aria-label={`删除条件 ${index + 1}`}
                  icon={<DeleteOutlined />}
                  disabled={matcherText.length === 1}
                  onClick={() => setMatcherText(prev => prev.filter((_, i) => i !== index))}
                />
              </div>
            )
          })}
          {matcherText.length > MATCHER_PREVIEW && (
            <Button type="link" size="small" style={{ padding: 0, marginBottom: 8 }} onClick={() => setShowAll(v => !v)}>
              {showAll ? '收起其余条件' : `展开其余 ${matcherText.length - MATCHER_PREVIEW} 个条件`}
            </Button>
          )}
          <Button
            type="dashed"
            block
            icon={<PlusOutlined />}
            disabled={matcherText.length >= 32}
            onClick={() => setMatcherText(prev => [...prev, ''])}
          >
            添加条件
          </Button>
          {looksBroad(matcherText.filter(Boolean)) && (
            <Alert
              type="warning"
              showIcon
              style={{ marginTop: 8 }}
              message="所有条件都是「不等于」，这条静默会拦下几乎所有告警，请确认范围。"
            />
          )}
        </Form.Item>

        <Form.Item label="静默时长" required>
          <Radio.Group value={mode} onChange={e => setMode(e.target.value)} style={{ marginBottom: 10 }}>
            <Radio.Button value="duration">从此刻起</Radio.Button>
            <Radio.Button value="range">指定时间段</Radio.Button>
            <Radio.Button value="permanent">永久</Radio.Button>
          </Radio.Group>
          {mode === 'duration' && (
            <Space wrap>
              <Form.Item name="minutes" noStyle rules={[{ required: true, message: '请填写时长' }]}>
                <InputNumber min={1} max={60 * 24 * 90} style={{ width: 130 }} addonAfter="分钟" />
              </Form.Item>
              <Space size={6} wrap>
                {DURATIONS.map(d => (
                  <Button key={d.value} size="small" onClick={() => form.setFieldsValue({ minutes: d.value })}>
                    {d.label}
                  </Button>
                ))}
              </Space>
            </Space>
          )}
          {mode === 'range' && (
            <Form.Item name="range" noStyle rules={[{ required: true, message: '请选择起止时间' }]}>
              <DatePicker.RangePicker
                showTime
                style={{ width: '100%' }}
                disabledDate={d => !!d && d.isBefore(dayjs().startOf('day'))}
              />
            </Form.Item>
          )}
          {mode === 'permanent' && (
            // 永久静默不会自己失效，忘了撤销就是长期聋着。不弹二次确认，但必须把
            // 「怎么撤销」写在眼前，否则用户点了之后只会去翻文档。
            <Alert
              type="warning"
              showIcon
              message="永久静默不会自动失效"
              description="告警仍会照常入库、在列表里可见，只是不再发送通知。需要恢复时在本页点「结束」即可。"
            />
          )}
        </Form.Item>

        <Form.Item
          name="comment"
          label="静默原因"
          required
          rules={[{ required: true, message: '请填写原因，便于日后追溯' }, { max: 512, message: '不超过 512 字' }]}
          extra="半年后回看「这条告警为什么没人管」时，只有这里能解释清楚。"
        >
          <Input.TextArea rows={3} placeholder="例如：周末机房割接，磁盘检查预期失败" maxLength={512} showCount />
        </Form.Item>
      </Form>

      <Alert
        type="info"
        showIcon
        icon={<StopOutlined />}
        message="静默在投递时判断，不做历史补发"
        description="静默期间的新告警不发通知；静默结束后也不会补发静默期间累积的通知。恢复消息不受静默影响。"
      />
    </Modal>
  )
}

export default function AlertSilences() {
  const canManage = can('alerts:manage')
  const { modal, message } = App.useApp()
  const [filter, setFilter] = useState<'active' | 'all'>('active')
  const remote = useRemote(filter, signal => silenceApi.list(signal), 30)
  const { data, loading, reload } = remote
  // 剩余时长必须跟着当前时间走，否则列表开着的时候「剩 3 分钟」会一直停在那里。
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 30000)
    return () => window.clearInterval(timer)
  }, [])
  const items = (data?.items || []).filter(s => filter === 'all' || silenceState(s, now) !== 'expired')

  const [open, setOpen] = useState(false)

  const remove = (s: AlertSilence) => {
    modal.confirm({
      title: '结束这条静默？',
      content: '立即恢复通知。静默期间错过的通知不会补发，之后的新告警会正常发送。',
      okText: '结束静默',
      okButtonProps: { danger: true },
      onOk: async () => {
        await silenceApi.remove(s.id)
        message.success('静默已结束')
        reload()
      },
    })
  }

  return (
    <div className="psilence">
      <div className="toolbar">
        <div className="status-filter">
          <button type="button" aria-pressed={filter === 'active'} onClick={() => setFilter('active')}>
            生效中 {data ? data.active : '–'}
          </button>
          <button type="button" aria-pressed={filter === 'all'} onClick={() => setFilter('all')}>
            全部 {data ? data.items.length : '–'}
          </button>
        </div>
        <span style={{ flex: 1 }} />
        <Button icon={<ReloadOutlined />} loading={loading} onClick={reload}>
          刷新
        </Button>
        {canManage && (
          <Button type="primary" icon={<PlusOutlined />} onClick={() => setOpen(true)}>
            新建静默
          </Button>
        )}
      </div>

      <p className="prule-note psilence-note">
        静默只影响通知：命中的告警仍会出现在「告警列表」里，可随时查看。
        判断点在投递那一刻，因此静默期间新接入的告警同样不发通知；恢复消息不受影响。
      </p>

      <LoadError {...remote} />

      {items.length === 0 && !loading && (
        <Alert
          type="info"
          showIcon
          message={filter === 'active' ? '当前没有生效中的静默' : '还没有创建过静默'}
          description="维护窗口或已知故障期间，可以静默掉指定范围的告警，既不刷屏也保留记录。"
        />
      )}

      {items.length > 0 && (
        <div className="psilence-list">
          {items.map(item => {
            const state = silenceState(item, now)
            const tag = STATE_TAG[state]
            return (
              <div className="psilence-item" key={item.id}>
                <div className="psilence-main">
                  <div className="psilence-head">
                    <Tag color={tag.color}>{tag.label}</Tag>
                    {item.permanent && <Tag color="purple">永久</Tag>}
                    <strong>{item.comment}</strong>
                    {state === 'active' && <span className="psilence-left">{humanizeLeft(item.endsAt, now, item.permanent)}</span>}
                  </div>
                  <div className="psilence-matchers">
                    {item.matchers.map((m, i) => (
                      <Typography.Text key={i} code>{m}</Typography.Text>
                    ))}
                  </div>
                  <div className="psilence-meta">
                    {/* 永久静默不展示 9999 年那个哨兵结束时间，那对用户没有意义。 */}
                    <span>{fmtTime(item.startsAt)} → {item.permanent ? '永久有效' : fmtTime(item.endsAt)}</span>
                    <span>创建人 {item.createdBy || '已删除账号'}</span>
                  </div>
                </div>
                {canManage && (
                  <Button
                    type="text"
                    danger
                    icon={<DeleteOutlined />}
                    // 带上原因是为了让读屏用户在多个按钮之间能分辨清楚；
                    // 文案里必须包含可见文字（「结束」/「已结束」），否则会被当成标签不一致。
                    aria-label={`${state === 'expired' ? '静默已结束' : '结束静默'} ${item.comment}`}
                    disabled={state === 'expired'}
                    onClick={() => remove(item)}
                  >
                    {state === 'expired' ? '已结束' : '结束'}
                  </Button>
                )}
              </div>
            )
          })}
        </div>
      )}

      <SilenceModal open={open} onClose={() => setOpen(false)} onSaved={reload} />
    </div>
  )
}