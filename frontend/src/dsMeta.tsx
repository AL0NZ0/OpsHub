import type { ReactNode } from 'react'
import { FireOutlined, RadarChartOutlined, SearchOutlined } from '@ant-design/icons'

export interface DsTypeMeta {
  label: string
  color: string
  bg: string
  icon: ReactNode
  desc: string
  urlPlaceholder: string
  enabled: boolean
}

/** 数据源管理页和查询工作台共用类型注册表。 */
export const DS_TYPE_META: Record<string, DsTypeMeta> = {
  prometheus: {
    label: 'Prometheus',
    color: '#e6522c',
    bg: '#fff1ec',
    icon: <FireOutlined />,
    desc: '使用 PromQL 查询时序指标，兼容 VictoriaMetrics、Mimir、Thanos。',
    urlPlaceholder: 'http://prometheus.example.com:9090',
    enabled: true,
  },
  elasticsearch: {
    label: 'Elasticsearch',
    color: '#0b8f8f',
    bg: '#e8f7f7',
    icon: <SearchOutlined />,
    desc: '按时间、关键字和字段查询日志。建议配置仅有目标索引读取权限的账号。',
    urlPlaceholder: 'http://es.example.com:9200',
    enabled: true,
  },
  loki: {
    label: 'Loki',
    color: '#d97706',
    bg: '#fff6e5',
    icon: <RadarChartOutlined />,
    desc: '按时间、标签和关键词查询 Loki 日志。建议使用仅有目标日志读取权限的账号或租户。',
    urlPlaceholder: 'http://loki.example.com:3100',
    enabled: true,
  },
}

export function dsTypeMeta(type: string): DsTypeMeta {
  return (
    DS_TYPE_META[type] || {
      label: type || '未知类型',
      color: '#86909c',
      bg: '#f2f3f5',
      icon: <SearchOutlined />,
      desc: '',
      urlPlaceholder: '',
      enabled: false,
    }
  )
}
