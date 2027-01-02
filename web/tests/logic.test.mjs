import assert from 'node:assert/strict'
import { after, test } from 'node:test'
import { createServer } from 'vite'
import { network } from './support/fixtures.mjs'

// Let the project's Vite resolver load the TypeScript modules without a
// browser, a listening HTTP server or a second TypeScript runtime.
const vite = await createServer({
  appType: 'custom',
  server: { middlewareMode: true, hmr: false, watch: null },
  optimizeDeps: { noDiscovery: true },
})
after(() => vite.close())
const load = (id) => vite.ssrLoadModule('/src/' + id + '.ts')

test('ICE details format only the observations and phase reported for this attempt', async () => {
  const { punchSummary } = await load('features/diagnostics/format')
  assert.equal(punchSummary(), '')
  assert.equal(punchSummary({}), '')
  assert.equal(punchSummary({ Error: 'peer-invalid' }), '对端映射无效')
  assert.equal(punchSummary({ Error: 'stun-error' }), 'STUN 观测失败')
  assert.equal(punchSummary({ Local: { Mode: 'single' } }), '本机 单个样本')
  assert.equal(
    punchSummary({ Local: { Mode: 'single' }, Remote: { Mode: 'single' }, Strategy: 'scan' }),
    '本机 单个样本 · 对端 单个样本 · 生日扫描',
  )
  assert.equal(
    punchSummary({
      Local: { Mode: 'variable', Delta: -1 },
      Remote: { Mode: 'variable', Delta: 2 },
      Strategy: 'seq-asc',
    }),
    '本机 端口随目标变化（-1） · 对端 端口随目标变化（+2） · 顺序对角（升）',
  )
})

test('Parallel sockets retain their address family and channel number', async () => {
  const { pathName } = await load('features/diagnostics/format')
  assert.equal(pathName('udp4#2'), 'UDP · IPv4 · 通道 2')
  assert.equal(pathName('tcp6#2'), 'TCP · IPv6 · 通道 2')
  assert.equal(pathName('tcp4'), 'TCP · IPv4')
  const { lanes } = await load('features/diagnostics/paths/lanes')
  const room = network()
  const peer = room.Peers[0]
  peer.Paths = [
    { Name: 'udp4#2', Up: true, Delivery: 2000 },
    { Name: 'tcp4#2', Up: true, Delivery: 0 },
  ]
  assert.deepEqual(
    lanes(peer, room).map((lane) => lane.kind),
    ['active', 'idle'],
  )
})

test('Lane selection tracks direct, secondary, stalled and inactive paths independently', async () => {
  const { lanes } = await load('features/diagnostics/paths/lanes')
  const room = network()
  const peer = room.Peers[0]
  peer.Plan.Secondary = 'tcp6'
  peer.Paths = [
    { Name: 'udp4', Up: true, RTT: 48 },
    { Name: 'tcp6', Up: true, RTT: 75 },
    { Name: 'tcp4', Up: false, RTT: 43 },
    { Name: 'udp6', Stalled: true, RTT: 70 },
  ]
  peer.ICE = [{ Network: 'tcp4', State: 'tcp-refused' }]
  assert.deepEqual(
    lanes(peer, room).map((p) => [p.id, p.kind, p.delay]),
    [
      ['udp4', 'main', 48],
      ['tcp6', 'second', 75],
      ['udp6', 'off', undefined],
    ],
  )
  peer.Paths = []
  peer.OnDemand = true
  assert.deepEqual(lanes(peer, room), [{ id: 'offline', title: '按需直连', kind: 'off' }])
})

test('An incomplete relay route is omitted without mixing in a different real member', async () => {
  const { lanes } = await load('features/diagnostics/paths/lanes')
  const { connectionLabel, rtt } = await load('features/members/peers')
  const room = network()
  const [target, relay] = room.Peers
  Object.assign(target, {
    ViaID: relay.ID,
    ViaRTT: 61,
    Hops: [
      { ID: relay.ID, Network: 'udp4', RTT: 31 },
      { ID: target.ID, Network: 'tcp4', RTT: 30 },
    ],
    Paths: [{ Name: 'udp4', Up: true, RTT: 85 }],
  })
  const result = lanes(target, room)
  assert.deepEqual(
    result.map((path) => path.kind),
    ['via', 'idle'],
  )
  assert.equal(result[0].hops[0].member.ID, relay.ID)
  assert.equal(result[0].delay, 61)
  assert.equal(connectionLabel(target), '中转')
  assert.equal(rtt(target), 61)
  room.Peers.pop()
  assert.deepEqual(
    lanes(target, room).map((path) => path.kind),
    ['idle'],
  )
})

test('Membership search and counts handle empty peer lists, matching by MAC or nickname', async () => {
  const { memberCounts, matching } = await load('features/members/peers')
  const room = network()
  room.Peers[0].MAC = 'AA:BB:CC:00:00:01'
  room.Peers[1].Plan.Primary = ''
  assert.deepEqual(memberCounts(room), { total: 3, remote: 2, active: 1 })
  assert.equal(matching(room.Peers, ' aa:bb ')[0].ID, '2')
  assert.equal(matching(room.Peers, 'ANDROID').length, 2)
  room.Peers = []
  assert.deepEqual(memberCounts(room), { total: 1, remote: 0, active: 0 })
})

test('Invitation actions follow the latest room snapshot while a dialog is open', async () => {
  const { invitationAction } = await load('features/invitations/invitation')
  for (const [PublicSignal, Code, expected] of [
    ['opening', '', 'opening'],
    ['opening', 'old', 'opening'],
    ['', '', 'create'],
    ['http-error', '', 'create'],
    ['http-error', 'old', 'replace'],
    ['dns', 'old', 'replace'],
    ['timeout', 'old', 'replace'],
    ['protocol', 'old', 'replace'],
    ['checking', 'valid', 'done'],
    ['ready', 'valid', 'done'],
  ]) {
    assert.equal(invitationAction({ PublicSignal, Code }), expected)
  }
})

test('Each Android Back event goes to one top handler, with idempotent cleanup', async () => {
  const { createBackStack } = await load('platforms/android/native/backStack')
  const modes = [],
    events = []
  const stack = createBackStack((enabled) => modes.push(enabled))
  const unregisterPage = stack.register(1, () => events.push('page'))
  const unregisterSearch = stack.register(3, () => events.push('search'))
  const unregisterSheet = stack.register(20, () => events.push('sheet'))
  const unregisterConfirm = stack.register(20, () => events.push('confirm'))
  for (const remove of [unregisterConfirm, unregisterSheet, unregisterSearch, unregisterPage]) {
    stack.back()
    remove()
    remove()
  }
  stack.back()
  assert.deepEqual(events, ['confirm', 'sheet', 'search', 'page'])
  assert.deepEqual(modes, [true, false])
})

test('All four STUN transports distinguish pending, incomplete and missing evidence', async () => {
  const { capabilityRows, observationRows, observationLabel } = await load(
    'features/diagnostics/localNetwork',
  )
  assert.deepEqual(capabilityRows(network().Network), [['本机链路', '信息不可用']])
  assert.deepEqual(observationRows(network().Network), [
    { transport: 'UDP / IPv4', label: '映射一致', details: ['2 个样本', '2 次响应', '1 个出口'] },
  ])
  assert.equal(observationLabel({ Pattern: 'pending' }), '观测中')
  assert.equal(observationLabel({ Pattern: 'incomplete' }), '样本不完整')
  assert.equal(observationLabel({ Pattern: 'irregular' }), '其他端口变化')
  assert.equal(observationLabel({ Pattern: 'sequential', Delta: 2 }), '连续等差 · 步长 +2')
  assert.equal(observationLabel({ Pattern: 'unobserved' }), '无响应')
})

test('Commands serialize changes, reject duplicate foreground work and release after errors', async () => {
  const { createCommandQueue } = await load('core/dashboard/commandQueue')
  const queue = createCommandQueue()
  const order = []
  const save = queue.enqueue(async () => {
    order.push('save')
    return true
  })
  const join = queue.foreground(async () => {
    order.push('join')
    throw new Error('offline')
  })
  assert.equal(
    queue.foreground(async () => true),
    undefined,
  )
  const later = queue.enqueue(async () => {
    order.push('preference')
    return false
  })
  assert.equal(await save, true)
  await assert.rejects(join, /offline/)
  assert.equal(await later, false)
  assert.equal(await queue.foreground(async () => true), true)
  assert.deepEqual(order, ['save', 'join', 'preference'])
})

test('Port form and command payloads keep peer identity and reject noncanonical ports', async () => {
  const { portMapping } = await load('platforms/android/network/ports')
  assert.deepEqual(portMapping('a', '', '', 'both'), { invalid: false, share: undefined })
  for (const raw of ['0', '65536', '01', '1.5', '1e3', ' 99']) {
    assert.equal(portMapping('a', raw, '', 'both').invalid, true)
    assert.equal(portMapping('a', '1', raw, 'tcp').share, undefined)
  }
  const { createActions } = await load('core/dashboard/actions')
  const calls = []
  const actions = createActions(
    async (path, body) => {
      calls.push([path, body])
      return true
    },
    async () => true,
  )
  const { share } = portMapping('a', '65535', '', 'udp')
  await actions.openPort(share, () => {})
  await actions.closePort(share, () => {})
  assert.deepEqual(calls, [
    ['room', { Action: 'open_port', PeerID: 'a', TargetPort: 65535, ListenPort: 65535, Protocol: 'udp' }],
    ['room', { Action: 'close_port', PeerID: 'a', ListenPort: 65535 }],
  ])
})

test('ICE local evidence uses the same Chinese labels as network observations', async () => {
  const { punchSummary } = await load('features/diagnostics/format')
  const { observationLabel } = await load('features/diagnostics/localNetwork')
  for (const [pattern, label] of Object.entries({
    unobserved: '无响应',
    incomplete: '样本不完整',
    sequential: '连续等差',
    difference: '两次映射端口差',
    alternating: '交替变化',
    irregular: '其他端口变化',
  })) {
    assert.equal(
      punchSummary({ Local: { Pattern: pattern }, Error: 'stun-error' }),
      '本机 ' + label + ' · STUN 观测失败',
    )
    assert.ok(observationLabel({ Pattern: pattern, Delta: 1 }).startsWith(label))
    assert.equal(
      punchSummary({ Local: { Mode: 'variable', Pattern: pattern } }),
      '本机 端口随目标变化（' + label + '）',
    )
  }
  assert.equal(punchSummary({ Local: { Mode: 'multi-exit' } }), '本机 多出口')
  assert.equal(
    punchSummary({ Local: { Mode: 'stable' }, Error: 'local-invalid' }),
    '本机 映射一致 · 本机映射无效',
  )
  assert.equal(punchSummary({ Local: { Mode: 'variable', Delta: -2 } }), '本机 端口随目标变化（-2）')
})
