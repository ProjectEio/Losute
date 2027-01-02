import type { LocalNetwork, MappingObservation, StackCapabilities } from '@/core/model/room'

type Row = [string, string | number]

function stackLabel(stack: StackCapabilities, routeKnown: boolean) {
  if (stack.DefaultRoute) return '有默认路由'
  if (!stack.Available) return '未检测到地址'
  return routeKnown ? '有地址，无默认路由' : '有地址，路由未知'
}

export function capabilityRows(n: LocalNetwork): Row[] {
  if (!n.Known) return [['本机链路', '信息不可用']]
  const rows: Row[] = [
    ['IPv4 能力', stackLabel(n.IPv4, n.RoutesKnown)],
    ['IPv6 能力', stackLabel(n.IPv6, n.RoutesKnown)],
  ]
  if (n.RoutesKnown || n.IPv4.Gateways + n.IPv6.Gateways > 0)
    rows.push(['网关 IPv4 / IPv6', n.IPv4.Gateways + ' / ' + n.IPv6.Gateways])
  const servers = n.IPv4.DHCPServers + n.IPv6.DHCPServers
  if (n.DHCPGateways || servers) rows.push(['DHCP 网关 / 服务器', n.DHCPGateways + ' / ' + servers])
  return rows
}

export const mappingPatterns = {
  pending: '观测中',
  unobserved: '无响应',
  single: '仅一个样本',
  stable: '映射一致',
  sequential: '连续等差',
  difference: '两次映射端口差',
  alternating: '交替变化',
  incomplete: '样本不完整',
  irregular: '其他端口变化',
  'multi-exit': '多出口',
}

export function observationLabel(m: MappingObservation) {
  if (!m.Pattern) return ''
  const label = mappingPatterns[m.Pattern]
  if (m.Pattern === 'difference') return `${label} ${m.Delta && m.Delta > 0 ? '+' : ''}${m.Delta}`
  const step = m.Delta ? ` · 步长 ${m.Delta > 0 ? '+' : ''}${m.Delta}` : ''
  return label + step
}

export function observationRows(network: LocalNetwork) {
  const rows: { transport: string; label: string; details: string[] }[] = []
  function append(transport: string, m: MappingObservation) {
    if (!m.Pattern) return
    const details: string[] = []
    if (m.Replies) {
      details.push(`${m.Samples} 个样本`, `${m.Replies} 次响应`, `${m.Exits} 个出口`)
      if (m.Changes) details.push(`${m.Changes} 次变化`)
    }
    rows.push({ transport, label: observationLabel(m), details })
  }
  append('UDP / IPv4', network.UDP4)
  append('UDP / IPv6', network.UDP6)
  append('TCP / IPv4', network.TCP4)
  append('TCP / IPv6', network.TCP6)
  return rows
}
