import dayjs from 'dayjs'

export function fmtTime(s?: string | null, fallback = '-') {
  if (!s) return fallback
  const d = dayjs(s)
  return d.isValid() ? d.format('YYYY-MM-DD HH:mm:ss') : fallback
}

export function fmtBytes(n?: number) {
  if (n === undefined || n === null || Number.isNaN(n)) return '-'
  if (n < 1024) return `${n} B`
  const units = ['Ki', 'Mi', 'Gi', 'Ti', 'Pi']
  let v = n
  let i = -1
  do {
    v /= 1024
    i++
  } while (v >= 1024 && i < units.length - 1)
  return `${v.toFixed(v >= 100 ? 0 : 1)} ${units[i]}`
}

export function fmtMilli(milli?: number) {
  if (milli === undefined || milli === null) return '-'
  if (milli >= 1000) return `${(milli / 1000).toFixed(milli % 1000 === 0 ? 0 : 2)} core`
  return `${milli}m`
}

export const SEVERITY_COLOR: Record<string, string> = {
  critical: 'red',
  warning: 'orange',
  info: 'blue',
}

/** Pod 状态配色：兼容 kubectl 风格状态（ContainerCreating / Init:0/2 / ImagePullBackOff / CrashLoopBackOff 等） */
export const podPhaseColor = (phase: string): string => {
  switch (phase) {
    case 'Running':
      return 'green'
    case 'Succeeded':
    case 'Completed':
      return 'blue'
    case 'Pending':
      return 'gold'
    case 'ContainerCreating':
    case 'PodInitializing':
      return 'blue'
    case 'Terminating':
      return 'volcano'
    case 'ImagePullBackOff':
    case 'ErrImagePull':
      return 'orange'
    case 'Failed':
    case 'Error':
    case 'CrashLoopBackOff':
    case 'OOMKilled':
    case 'CreateContainerError':
    case 'CreateContainerConfigError':
    case 'RunContainerError':
    case 'InvalidImageName':
    case 'ErrImageNeverPull':
      return 'red'
    default:
      if (phase.startsWith('Init:')) return /Err|Error|CrashLoop|Invalid/.test(phase) ? 'orange' : 'blue'
      return 'default'
  }
}
