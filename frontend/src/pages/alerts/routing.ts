import type { AlertRoute, Receiver, RoutingConfig } from '../../api/alertRouting'

export const receiverKind = (r: Receiver) =>
  r.members?.length ? '通知组' : r.user_id || r.webhook_configs?.length ? '个人' : '静默'

export const firstRoute = {
  receiver: '', group_by: [] as string[], group_wait: '30s', group_interval: '5m', repeat_interval: '4h',
}

export function inherit(route: AlertRoute, parent: typeof firstRoute) {
  return {
    receiver: route.receiver || parent.receiver,
    group_by: route.group_by ?? parent.group_by,
    group_wait: route.group_wait || parent.group_wait,
    group_interval: route.group_interval || parent.group_interval,
    repeat_interval: route.repeat_interval || parent.repeat_interval,
  }
}

export function groupNames(fields?: string[]) {
  if (!fields?.length) return '合并为一组'
  return fields[0] === '...' ? '按全部标签' : fields.join('、')
}

export function usesReceiver(route: AlertRoute, name: string): boolean {
  return route.receiver === name || !!route.routes?.some(child => usesReceiver(child, name))
}

// 已保存的 webhook 只在服务端解密。更名同步更新所有引用，保留原有密文引用。
export function saveReceiver(config: RoutingConfig, previous: string | undefined, next: Receiver): RoutingConfig {
  if (!previous) return { ...config, receivers: [...config.receivers, next] }
  const rename = (value: string) => value === previous ? next.name : value
  const renameInRoute = (route: AlertRoute): AlertRoute => ({
    ...route,
    receiver: route.receiver && rename(route.receiver),
    routes: route.routes?.map(renameInRoute),
  })
  return {
    route: previous === next.name ? config.route : renameInRoute(config.route),
    receivers: config.receivers.map(r => r.name === previous ? next :
      previous !== next.name && r.members ? { ...r, members: r.members.map(rename) } : r),
  }
}

export function errorText(err: unknown) {
  return err instanceof Error ? err.message : '操作失败，请稍后重试'
}
