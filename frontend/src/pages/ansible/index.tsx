import { useState } from 'react'
import { Button, Tabs, Tag, Tooltip } from 'antd'
import { PlayCircleOutlined, ReloadOutlined, KeyOutlined, CodeOutlined, CloudServerOutlined, HistoryOutlined } from '@ant-design/icons'
import { useNavigate, useParams, useSearchParams } from 'react-router-dom'
import { automation } from '../../api/ansible'
import LoadError from '../../components/LoadError'
import { useRemote } from '../../hooks'
import { can } from '../../auth'
import Library from './Library'
import Jobs, { JobDetails } from './Jobs'
import Run, { type Preset } from './Run'
import './style.css'

const tabs = [
  { key: 'jobs', label: '执行中心', icon: <HistoryOutlined /> },
  { key: 'hosts', label: '主机清单', icon: <CloudServerOutlined /> },
  { key: 'playbooks', label: '剧本库', icon: <CodeOutlined /> },
  { key: 'credentials', label: '凭据管理', icon: <KeyOutlined /> },
]

export default function Ansible() {
  const { section } = useParams()
  const tab = section === 'hosts' || section === 'credentials' || section === 'playbooks' ? section : 'jobs'
  const nav = useNavigate()
  const [params, setParams] = useSearchParams()
  const id = Number(params.get('job'))
  const [preset, setPreset] = useState<Preset>()
  const [refresh, setRefresh] = useState(0)
  const runtime = useRemote('runtime', automation.runtime)
  const catalog = useRemote('catalog', automation.catalog)
  function reload() {
    void runtime.reload()
    void catalog.reload()
    setRefresh(n => n + 1)
  }
  function openRun(value: Preset) {
    if (id) setParams({}, { replace: true })
    setPreset(value)
  }
  const ready = runtime.data?.available
  return <div className="auto-space">
    <div className="page-head">
      <div>
        <div className="toolbar">
          <h1 className="page-title">{tab === 'hosts' ? '主机运维' : 'Ansible 自动化'}</h1>
          {runtime.data && <Tooltip title={ready ? '已找到 ansible-playbook' : '请在后端安装 ansible-core 或配置 OPSHUB_ANSIBLE_PLAYBOOK，然后重启服务'}>
            <Tag color={ready ? 'success' : 'warning'}>{ready ? '执行器就绪' : '未配置执行器'}</Tag>
          </Tooltip>}
        </div>
        <div className="page-desc">在主机清单连接 SSH 终端、管理文件，或使用剧本批量执行。</div>
      </div>
      <div className="toolbar">
        <Button icon={<ReloadOutlined spin={catalog.loading} />} onClick={reload} aria-label="刷新自动化数据" />
        {can('ansible:run') && <Button type="primary" icon={<PlayCircleOutlined />} onClick={() => openRun({})}>新建执行</Button>}
      </div>
    </div>
    <Tabs className="auto-tabs" activeKey={tab} items={tabs} onChange={key => nav(key === 'jobs' ? '/ansible' : '/ansible/' + key)} />
    <LoadError {...runtime} /><LoadError {...catalog} />
    {tab === 'jobs'
      ? <Jobs catalog={catalog.data} refresh={refresh} open={job => setParams({ job: String(job) })} />
      : <Library key={tab} tab={tab} data={catalog.data} loading={catalog.loading} reload={catalog.reload} run={openRun} />}
    {preset && <Run preset={preset} runtime={runtime.data} catalog={catalog.data} close={() => setPreset(undefined)}
      submitted={job => {
        setPreset(undefined)
        nav('/ansible?job=' + job)
        setRefresh(n => n + 1)
      }} />}
    {Number.isSafeInteger(id) && id > 0 && <JobDetails key={id} id={id} close={() => setParams({}, { replace: true })}
      onUpdate={() => setRefresh(n => n + 1)} run={openRun} />}
  </div>
}
