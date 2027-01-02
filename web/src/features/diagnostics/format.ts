import type { NatMode, Plan, PunchStatus } from '@/core/model/network'
import { mappingPatterns } from './localNetwork'

export function pathName(n: string) {
  if (!n) return '—'
  const [, channel] = n.split('#')
  const label = n.slice(0, 3).toUpperCase() + ' · IPv' + n.slice(3, 4)
  return channel ? label + ' · 通道 ' + channel : label
}

export function fec(p: Plan) {
  if (!p.Primary) return '—'
  if (!p.M && !p.Duplicate) return '无冗余'
  const mode = p.M ? p.K + ' + ' + p.M + (p.Duplicate ? ' · 复制' : '') : '复制'
  return p.Cautious ? mode + ' · 降频' : mode
}

export const ms = (v: number) => (v > 0 && v < 0.1 ? '<0.1' : v.toFixed(1))
export const rttText = (v?: number) => (v ? ms(v) + ' ms' : '测量中')

export const iceLabels: Record<string, string> = {
  gathering: '收集本机地址',
  waiting: '等待对端',
  checking: '检查中',
  punching: 'UDP 打洞',
  'tcp-discovery': '获取 TCP 映射',
  'tcp-waiting': '等待对端映射',
  'tcp-opening': 'TCP 建连中',
  'tcp-no-map': '未获得公网映射',
  'tcp-no-peer': '未获得对端映射',
  'tcp-timeout': 'TCP 握手超时',
  'tcp-refused': 'TCP 连接被拒绝',
  'tcp-auth': '对端验证失败',
  'tcp-failed': 'TCP 连接失败',
  connected: '已连通',
  timeout: '超时',
  exhausted: '本轮未连通',
  unsupported: '未启用',
  'no-local': '未取得本机地址',
  'no-remote': '对端未提供地址',
  'bind-error': '监听失败',
  'agent-error': '初始化失败',
  restart: '重连中',
}
export const types: Record<string, string> = {
  host: '主机',
  srflx: '映射',
  prflx: '对端发现',
  predicted: '端口预测',
  birthday: '生日打洞',
  paired: '协商端点',
  so: 'TCP 同时打开',
}

const natModes: Record<NonNullable<NatMode['Mode']>, string> = {
  stable: '映射一致',
  variable: '端口随目标变化',
  'multi-exit': '多出口',
  single: '单个样本',
}
const strategies: Record<NonNullable<PunchStatus['Strategy']>, string> = {
  endpoint: '端点直连',
  scan: '生日扫描',
  spray: '生日喷洒',
  'seq-asc': '顺序对角（升）',
  'seq-desc': '顺序对角（降）',
}
const punchErrors: Record<NonNullable<PunchStatus['Error']>, string> = {
  'sock-error': '创建套接字失败',
  'stun-error': 'STUN 观测失败',
  'local-invalid': '本机映射无效',
  'peer-invalid': '对端映射无效',
  'wait-peer-timeout': '等待对端观测超时',
}

export function natModeText(m: NatMode) {
  const label = m.Mode ? natModes[m.Mode] : ''
  if (m.Delta) return `${label}（${m.Delta > 0 ? '+' : ''}${m.Delta}）`
  if (m.Pattern && m.Pattern !== m.Mode) {
    const pattern = mappingPatterns[m.Pattern]
    return label ? `${label}（${pattern}）` : pattern
  }
  return label
}

export function punchSummary(x?: PunchStatus) {
  if (!x) return ''
  const parts: string[] = []
  if (x.Local) parts.push('本机 ' + natModeText(x.Local))
  if (x.Remote) parts.push('对端 ' + natModeText(x.Remote))
  if (x.Strategy) parts.push(strategies[x.Strategy])
  if (x.Error) parts.push(punchErrors[x.Error])
  return parts.join(' · ')
}
