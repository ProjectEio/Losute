import assert from 'node:assert/strict'
import { test } from 'node:test'
import { invite, member, message, network, withDiscovery } from './support/fixtures.mjs'
import { attachBridge, open } from './support/dashboard.mjs'

test('Android publishes a member port on the LAN and closes it from the room', async (t) => {
  const { page, tap, button, posts, back } = await open(t, network(), {
    viewport: { width: 320, height: 560 },
    respond({ body, state }) {
      if (body?.Action === 'open_port') {
        state.Room.Shares = [body]
        state.Room.LocalIPs = ['192.168.43.1']
      }
      if (body?.Action === 'close_port') state.Room.Shares = []
    },
  })
  await page.locator('.mMember').first().tap()
  await page.locator('.mPortToggle').tap()
  await page.getByLabel('成员端口').fill('65536')
  assert.ok(await button('开启映射').isDisabled())
  await page.getByLabel('成员端口').fill('8080')
  await page.getByLabel('手机端口').fill('18080')
  assert.equal(await page.locator('.mPortSharing').evaluate((e) => e.scrollWidth <= e.clientWidth), true)
  await tap('开启映射')
  await button('复制电脑连接地址 192.168.43.1:18080').waitFor()
  assert.deepEqual(posts.at(-1).body, {
    Action: 'open_port',
    PeerID: '2',
    TargetPort: 8080,
    ListenPort: 18080,
    Protocol: 'both',
  })
  await back()
  await page.locator('.mSharedLink').tap()
  await tap('关闭映射 18080')
  await page.locator('.mSharedPort').waitFor({ state: 'hidden' })
  assert.deepEqual(posts.at(-1).body, { Action: 'close_port', PeerID: '2', ListenPort: 18080 })
  await page.locator('.mPortToggle').tap()
  await page.getByLabel('成员端口').fill('9000')
  await tap('UDP')
  await tap('开启映射')
  await button('关闭映射 9000').waitFor()
  assert.deepEqual(posts.at(-1).body, {
    Action: 'open_port',
    PeerID: '2',
    TargetPort: 9000,
    ListenPort: 9000,
    Protocol: 'udp',
  })
})

test('Android VPN member details do not offer LAN listeners', async (t) => {
  const room = network()
  room.Access = 'system'
  const { page } = await open(t, room)
  await page.locator('.mMember').first().tap()
  await page.locator('.mPeerCard').waitFor()
  assert.equal(await page.locator('.mPortSharing').count(), 0)
})

test('Android launcher keeps actions reachable in portrait, landscape and compact windows', async (t) => {
  const { page, tap, back, notify } = await open(t)
  for (const [width, height] of [
    [320, 480],
    [360, 640],
    [384, 788],
    [600, 300],
    [640, 360],
    [800, 1180],
    [1024, 744],
  ]) {
    await page.setViewportSize({ width, height })
    const stage = await page.locator('.mStage').boundingBox()
    const connect = await page.locator('.mConnect').boundingBox()
    assert.ok(connect.y + connect.height <= stage.y + stage.height, width + 'x' + height)
    assert.equal(await page.locator('.mHome').evaluate((el) => el.scrollWidth > el.clientWidth), false)
    assert.ok(
      await page
        .locator('button:visible')
        .evaluateAll((items) => items.every((item) => item.offsetHeight >= 48)),
    )
  }
  await tap('加入网络')
  await tap('粘贴')
  await page.waitForFunction(() => document.querySelector('#mInvite').value.length > 0)
  await page.setViewportSize({ width: 640, height: 360 })
  await page.locator('#mInvite').focus()
  await notify('ime-open')
  await page.locator('.mNavigation').waitFor({ state: 'hidden' })
  await notify('ime-closed')
  await tap('设置')
  await tap('编辑个人资料')
  await back()
  await page.locator('dialog').waitFor({ state: 'hidden' })
  await back()
  await page.locator('#mInvite').waitFor()
  assert.equal(await page.locator('#mInvite').inputValue(), invite)
})

test('Android applies cutout and navigation insets once and clears them on rotation', async (t) => {
  const { page, notify } = await open(t)
  const padding = () =>
    page.locator('.mHome').evaluate((el) => {
      const css = getComputedStyle(el)
      return [css.paddingTop, css.paddingRight, css.paddingLeft].map(parseFloat)
    })
  const nav = page.locator('.mNavigation')
  const initial = await padding()
  const height = (await nav.boundingBox()).height
  await notify('insets:28,4,19,8')
  await page.waitForFunction(() => getComputedStyle(document.querySelector('.mHome')).paddingTop === '28px')
  const next = await padding()
  assert.deepEqual(
    next.map((v, i) => Math.round(v - initial[i])),
    [28, 4, 8],
  )
  assert.equal((await nav.boundingBox()).height - height, 19)
  await notify('insets:0,0,0,0')
  await page.waitForFunction(() => getComputedStyle(document.querySelector('.mHome')).paddingTop === '0px')
  assert.deepEqual(await padding(), initial)
  assert.equal((await nav.boundingBox()).height, height)
})

test('Android Back dismisses only the top sheet', async (t) => {
  const room = network()
  room.Code = invite
  const { page, tap, back } = await open(t, room)
  await tap('网络设置')
  await tap('暂停本机值守')
  const confirm = page.getByRole('dialog', { name: '暂停本机值守？' })
  await confirm.waitFor()
  await back()
  await confirm.waitFor({ state: 'hidden' })
  assert.equal(await page.locator('dialog[open]').count(), 1)
  await back()
  await page.locator('dialog').waitFor({ state: 'hidden' })
  await page.waitForFunction(() => window.backMode === 'root')
})

test('Direct drafts stay with the member even when names match or a member leaves', async (t) => {
  const room = network()
  const { page, tap, refresh } = await open(t, room)
  await page.locator('.mPeerList button').first().tap()
  await tap('发消息')
  const draft = page.getByRole('textbox', { name: '输入消息' })
  const recipient = page.locator('.mTarget')
  await draft.fill('仅发给这台设备')
  await recipient.tap()
  await page.locator('dialog .mMember').last().tap()
  assert.equal(await recipient.locator('code').textContent(), '10.0.255.3')
  assert.equal(await draft.inputValue(), '')
  await recipient.tap()
  await page.locator('dialog .mMember').first().tap()
  assert.equal(await draft.inputValue(), '仅发给这台设备')
  room.Peers.shift()
  await refresh()
  await page.getByText('目标已离开，请重新选择').waitFor()
  assert.ok(await page.getByRole('button', { name: '发送', exact: true }).isDisabled())
  await recipient.tap()
  await tap('全员广播')
  assert.equal(await draft.inputValue(), '')
})

test('ICE diagnostics show only the current attempt on a narrow screen', async (t) => {
  const room = network()
  const peer = room.Peers[0]
  peer.Paths = [{ Name: 'udp4', Up: true, RTT: 45, Rate: 1000, Loss: 0, Delivery: 500, Queue: 0, Jitter: 2 }]
  peer.ICE = [
    {
      Network: 'udp4',
      State: 'exhausted',
      Punch: { Local: { Mode: 'stable' }, Remote: { Mode: 'variable', Delta: 1 }, Strategy: 'scan' },
      Generation: 2,
      Local: 3,
      Remote: 3,
      Complete: true,
    },
    {
      Network: 'tcp4',
      State: 'tcp-refused',
      Punch: {
        Local: { Mode: 'variable', Pattern: 'irregular' },
        Remote: { Mode: 'stable' },
        Strategy: 'spray',
      },
      Generation: 1,
      Local: 2,
      Remote: 2,
      Complete: true,
    },
  ]
  const { page, refresh } = await open(t, room)
  await page.setViewportSize({ width: 320, height: 568 })
  await page.locator('.mMember').first().tap()
  await page.getByText('ICE 连接详情', { exact: true }).tap()
  await page.getByText(/本机 映射一致 · 对端 端口随目标变化（\+1） · 生日扫描/).waitFor()
  await page.getByText('TCP 连接被拒绝', { exact: true }).waitFor()
  const ice = page.locator('.mDetail .ice').filter({ hasText: 'ICE 连接详情' })
  await ice.getByText(/本机 端口随目标变化（其他端口变化） · 对端 映射一致 · 生日喷洒/).waitFor()
  assert.ok(await page.locator('.mDetail').evaluate((el) => el.scrollWidth <= el.clientWidth))
  peer.ICE[1] = {
    Network: 'tcp4',
    State: 'tcp-no-map',
    Generation: 2,
    Punch: { Local: { Pattern: 'unobserved' }, Error: 'stun-error' },
    Local: 1,
    Remote: 1,
    Complete: true,
  }
  await refresh()
  await ice.getByText(/STUN 观测失败/).waitFor()
  assert.doesNotMatch(await ice.innerText(), /其他端口变化|生日喷洒/)
  await ice.getByText(/对端 端口随目标变化（\+1） · 生日扫描/).waitFor()
  peer.ICE[1] = {
    Network: 'tcp4',
    State: 'connected',
    Generation: 3,
    LocalType: 'so',
    RemoteType: 'so',
    Punch: { Local: { Mode: 'variable', Delta: 2 }, Remote: { Mode: 'stable' }, Strategy: 'spray' },
    SetupMS: 650,
    Local: 2,
    Remote: 2,
    Complete: true,
  }
  peer.Paths.push({ ...peer.Paths[0], Name: 'tcp4' })
  await refresh()
  await page.getByText(/TCP 同时打开 → TCP 同时打开/).waitFor()
  await ice.getByText(/本机 端口随目标变化（\+2） · 对端 映射一致 · 生日喷洒/).waitFor()
  assert.doesNotMatch(await ice.innerText(), /STUN 观测失败|无响应|其他端口变化/)
  assert.ok(await page.locator('.mDetail').evaluate((el) => el.scrollWidth <= el.clientWidth))
})

test('History position and unread count survive navigation and identical timestamps', async (t) => {
  const room = network()
  room.Messages = Array.from({ length: 30 }, (_, i) => message(i + 1))
  const { page, tap, refresh } = await open(t, room)
  await tap('消息')
  const history = page.locator('.mHistory')
  await history.evaluate((el) => {
    el.scrollTop = 80
    el.dispatchEvent(new Event('scroll'))
  })
  await tap('组网')
  room.Messages.push(message(31))
  await refresh()
  assert.equal(await page.locator('.mNavigation i').textContent(), '1')
  await page.locator('.mNavigation button').filter({ hasText: '消息' }).tap()
  await page.locator('.mToBottom').waitFor()
  assert.equal(await history.evaluate((el) => el.scrollTop), 80)
  await tap('1 条新消息')
  await page.locator('.mToBottom').waitFor({ state: 'hidden' })
  assert.ok(await history.evaluate((el) => el.scrollHeight - el.clientHeight - el.scrollTop < 2))
})

test('A full network can be searched, inspected and navigated back in place', async (t) => {
  const room = network()
  room.Peers = Array.from({ length: 253 }, (_, i) => member(i + 2))
  const { page, back } = await open(t, room)
  const members = page.locator('.mPeerList .mMember')
  assert.equal(await members.count(), 253)
  const search = page.getByRole('searchbox')
  await search.fill('10.0.255.254')
  await members.tap()
  await page.locator('.mDetail').waitFor()
  await back()
  await search.waitFor()
  assert.equal(await search.inputValue(), '10.0.255.254')
  await back()
  await page.waitForFunction(() => document.querySelectorAll('.mPeerList .mMember').length === 253)
})

test('Android accepts the native port before the first state response and ignores malformed replies', async (t) => {
  let release
  const ready = new Promise((resolve) => {
    release = resolve
  })
  const { page, tap, notify, back } = await open(t, null, {
    waitForShell: false,
    respond: async ({ path }) => {
      if (path === '/api/state') await ready
    },
  })
  await notify('ime-open')
  await page.waitForFunction(() => document.documentElement.dataset.ime === 'open')
  await notify('{not-json')
  release()
  await page.locator('.androidApp').waitFor()
  await page.locator('.mNavigation').waitFor({ state: 'hidden' })
  await notify('ime-closed')
  await tap('加入网络')
  await tap('粘贴')
  await page.waitForFunction(() => document.querySelector('#mInvite').value.length > 0)
  assert.equal(await page.locator('#mInvite').inputValue(), invite)
  await tap('编辑个人资料')
  await back()
  await page.locator('dialog').waitFor({ state: 'hidden' })
})

test('Android never reads unfiltered clipboard data when the native bridge is absent', async (t) => {
  const { page, tap, posts } = await open(t, null, { bridge: false })
  await tap('加入网络')
  await tap('粘贴')
  await page.getByText('请长按输入框粘贴邀请码').waitFor()
  await attachBridge(page, '')
  await tap('粘贴')
  await page.getByText('剪贴板中没有完整的 Losute 邀请码').waitFor()
  assert.equal(await page.locator('#mInvite').inputValue(), '')
  assert.deepEqual(posts, [])
})

test('Copy and share mark invitations as sensitive, with explicit confirmation to stop', async (t) => {
  const room = network()
  room.Code = invite
  room.PublicSignal = 'ready'
  const { page, tap, posts } = await open(t, room)
  await tap('复制邀请码')
  await page.waitForFunction(() => window.nativeRequests.length === 1)
  await tap('网络设置')
  await tap('分享')
  await page.waitForFunction(() => window.nativeRequests.length === 2)
  const observed = await page.evaluate(() =>
    window.nativeRequests.map(({ action, text, sensitive }) => ({ action, text, sensitive })),
  )
  assert.deepEqual(observed, [
    { action: 'copy', text: invite, sensitive: true },
    { action: 'share', text: invite, sensitive: true },
  ])
  await tap('暂停本机值守')
  await tap('取消')
  assert.deepEqual(posts, [])
  await tap('暂停本机值守')
  await tap('暂停值守')
  await page.locator('dialog').first().waitFor({ state: 'hidden' })
  assert.deepEqual(posts, [{ path: '/api/room', body: { Action: 'close_invite' } }])
})

test('Room replacement clears Android member selection and message drafts', async (t) => {
  const room = network()
  const { page, tap, refresh, state } = await open(t, room)
  await page.locator('.mMember').first().tap()
  await tap('发消息')
  await page.getByRole('textbox', { name: '输入消息' }).fill('未发送的消息')
  state.Room = { ...network(), ID: 'next-room' }
  await refresh()
  await page.locator('.mPeerList').waitFor()
  await tap('消息')
  assert.equal(await page.locator('.mComposer input').inputValue(), '')
  assert.equal(await page.locator('.mTarget span').innerText(), '全员广播')
})

test('Reverse proxy and tunnel modes send the persisted mode before joining on Android', async (t) => {
  const { page, tap, posts } = await open(t)
  await page.locator('button[aria-pressed=true]').filter({ hasText: '反向代理' }).waitFor()
  await tap('网络隧道')
  await page.locator('button[aria-pressed=true]').filter({ hasText: '网络隧道' }).waitFor()
  await tap('加入网络')
  await tap('粘贴')
  await page.waitForFunction(() => document.querySelector('#mInvite').value.length > 0)
  await page.locator('.mConnect').tap()
  await page.locator('.mConnect:not(:disabled)').waitFor()
  assert.deepEqual(posts, [
    { path: '/api/settings', body: { Wintun: true } },
    { path: '/api/room', body: { Action: 'join', Name: 'Android', Code: invite } },
  ])
})

test('Android shows route evidence and measured STUN results separately at 320px', async (t) => {
  const room = withDiscovery()
  const { page, tap, refresh } = await open(t, room)
  await page.setViewportSize({ width: 320, height: 568 })
  await tap('统计')
  const stats = page.locator('.mStatistics')
  await stats.getByText('有地址，无默认路由').waitFor()
  await stats.getByText('DHCP 网关 / 服务器').waitFor()
  await stats.getByText('两次映射端口差 -2').waitFor()
  await stats.getByText('3 个样本').waitFor()
  assert.equal(await stats.locator('.stunReadings dt').count(), 2)
  room.Network.IPv6.DefaultRoute = true
  room.Network.TCP6 = { Pattern: 'pending', Samples: 0, Replies: 0, Exits: 0, Changes: 0 }
  await refresh()
  await stats.getByText('观测中').waitFor()
  assert.equal(await stats.getByText('有默认路由', { exact: true }).count(), 2)
  assert.equal(await stats.evaluate((el) => el.scrollWidth > el.clientWidth), false)
})

test('Android quick reconnect and clearing the recent session', async (t) => {
  const { page, tap, posts } = await open(t, null, {
    initial: {
      Profile: {
        Name: 'Xiaomi 15 Pro',
        WindowsName: 'Xiaomi 15 Pro',
        Version: 1,
        Custom: false,
        Hidden: false,
      },
      Recent: {
        Action: 'join',
        Subnet: '10.0.255.0/24',
        Access: 'system',
        Active: false,
        UpdatedAt: 1000,
      },
    },
  })
  await page.locator('.meshHero').getByText('Xiaomi 15 Pro').waitFor()
  await page.locator('.mRecent').getByText('上次加入').waitFor()
  assert.equal(await page.locator('.mRecentInfo b').textContent(), '网络隧道')
  await tap('重连')
  await page.waitForFunction(() => document.querySelectorAll('.mRecent button:disabled').length === 0)
  await tap('清除上次会话')
  assert.deepEqual(posts, [
    { path: '/api/room', body: { Action: 'reconnect', Name: 'Xiaomi 15 Pro' } },
    { path: '/api/room', body: { Action: 'forget' } },
  ])
})

test('Android auto-resumes an active session once on launch without looping on failure', async (t) => {
  const { page, posts } = await open(t, null, {
    initial: {
      Recent: {
        Action: 'join',
        Subnet: '10.0.255.0/24',
        Access: 'system',
        Active: true,
        UpdatedAt: 2000,
      },
    },
    respond: ({ path, body, state }) => {
      if (path === '/api/room' && body.Action === 'reconnect') {
        state.Recent.Active = false
        return { status: 400, body: '暂时无法连接信令服务器' }
      }
    },
  })
  await page.getByRole('alert').getByText('暂时无法连接信令服务器').waitFor()
  assert.deepEqual(posts, [{ path: '/api/room', body: { Action: 'reconnect', Name: 'Android' } }])
})

test('Android joins and restores through the same token action', async (t) => {
  const { page, tap, posts } = await open(t)
  await tap('加入网络')
  await page.getByLabel('邀请码', { exact: true }).fill(invite)
  await page.getByText('若房间无人在线，将用原令牌恢复房间。').waitFor()
  await page.locator('button.mConnect').tap()
  await page.waitForFunction(() => !document.querySelector('.mLobby fieldset:disabled'))
  assert.equal(posts.at(-1).body.Action, 'join')
  assert.equal(posts.at(-1).body.Code, invite)
})
