import type { Plan } from '@/core/model/network'

export const pathName = (n: string) => (n ? n.slice(0, 3).toUpperCase() + ' · IPv' + n.slice(-1) : '—')

export function fec(p: Plan) {
  if (!p.Primary) return '—'
  if (!p.M && !p.Duplicate) return '无冗余'
  const mode = p.M ? p.K + ' + ' + p.M + (p.Duplicate ? ' · 复制' : '') : '复制'
  return p.Cautious ? mode + ' · 降频' : mode
}

export const ms = (v: number) => (v > 0 && v < 0.1 ? '<0.1' : v.toFixed(1))
export const rttText = (v?: number) => (v ? ms(v) + ' ms' : '测量中')

export const mappingLabels: Record<string, string> = {
  pending: '观测中',
  unknown: '无响应',
  single: '单响应',
  consistent: '一致性映射',
  'variable-port': '对称映射',
  rainbow: '多出口 NAT',
}
export const iceLabels: Record<string, string> = {
  gathering: '收集候选',
  waiting: '等待对端',
  checking: '检查中',
  punching: '端口预测',
  'paired-retry': '协商端点重试',
  'tcp-discovery': '获取 TCP 映射',
  'tcp-waiting': '等待对端映射',
  'tcp-opening': 'TCP 同时打开',
  'tcp-checking': '核对 TCP 映射',
  'tcp-no-map': '未获得公网映射',
  'tcp-no-peer': '未获得对端映射',
  'tcp-timeout': 'TCP 握手超时',
  'tcp-refused': 'TCP 连接被拒绝',
  'tcp-auth': '对端验证失败',
  'tcp-failed': 'TCP 连接失败',
  connected: '已连通',
  timeout: '超时',
  exhausted: '不可达',
  unsupported: '未启用',
  'no-local': '无本地候选',
  'no-remote': '无对端候选',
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
  paired: '协商端点重试',
  so: 'TCP 同时打开',
}
