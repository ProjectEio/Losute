import type { Plan } from '@/core/model/network'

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

export const mappingLabels: Record<string, string> = {
  pending: '观测中',
  unknown: '无响应',
  single: '单个目标响应',
  consistent: '各目标映射一致',
  'variable-port': '公网端口随目标变化',
  rainbow: '测得多个出口',
}
export const iceLabels: Record<string, string> = {
  gathering: '收集本机地址',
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
  paired: '协商端点重试',
  so: 'TCP 同时打开',
}
const natModes: Record<string, string> = {
  unknown: '未知',
  stable: '一致',
  variable: '随目标变化',
  'multi-exit': '多出口',
  single: '单目标',
  unobserved: '无响应',
  incomplete: '样本不完整',
  sequential: '连续等差',
  difference: '两次映射端口差',
  alternating: '交替变化',
  irregular: '其他端口变化',
}
export const strategyLabels: Record<string, string> = {
  endpoint: '协商端点重试',
  'birthday-scan': '生日扫描',
  'birthday-spray': '生日喷洒',
  'seq-asc': '顺序对角(升)',
  'seq-desc': '顺序对角(降)',
  'fallback-both': '双向兜底',
  skip: '跳过',
  direct: '直接同时打开',
  'retry-endpoint': '直连后重试端点',
  scan: 'TCP 扫描',
  spray: 'TCP 喷洒',
  'direct-then-scan': '直连后扫描',
  'direct-then-spray': '直连后喷洒',
  'sock-error': '建套接字失败',
  'stun-error': 'STUN 观测失败',
  'local-invalid': '本机映射无效',
  'wait-peer-timeout': '等待对端观测超时',
}
export function natModeText(raw?: string) {
  if (!raw) return '—'
  const match = /^([a-z-]+)\(([^)]+)\)$/.exec(raw)
  if (!match) return natModes[raw] || raw
  const [, base = '', detail = ''] = match
  const baseLabel = natModes[base] || base
  return `${baseLabel}(${natModes[detail] || detail})`
}
