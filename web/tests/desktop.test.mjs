import assert from 'node:assert/strict'
import { test } from 'node:test'
import { fileURLToPath } from 'node:url'
import { desktop } from './support/dashboard.mjs'
import { invite, network, withDiscovery } from './support/fixtures.mjs'

test('Windows keeps the desktop UI even in a narrow browser', async (t) => {
  const { page } = await desktop(t, null, { viewport: { width: 384, height: 788 } })
  assert.equal(await page.locator('.androidApp').count(), 0)
  assert.ok(await page.locator('.topbar').isVisible())
})

test('Desktop lobby tabs keep rounded corners in both modes', async (t) => {
  const { page, button } = await desktop(t)
  const tabs = page.locator('.lobbyTabs button')
  for (const width of [384, 960, 1280]) {
    await page.setViewportSize({ width, height: 788 })
    for (const mode of ['加入网络', '创建网络']) {
      await button(mode).click()
      const radii = await tabs.evaluateAll((items) => items.map((el) => getComputedStyle(el).borderRadius))
      assert.deepEqual(radii, ['12px', '12px'], `${width}px ${mode}`)
    }
  }
})

test('Desktop member detail stacks below the list when the window narrows', async (t) => {
  const { page } = await desktop(t, network())
  for (const width of [1280, 960, 550, 384]) {
    await page.setViewportSize({ width, height: 760 })
    const directory = await page.locator('.directory').boundingBox()
    const inspector = await page.locator('.inspector').boundingBox()
    if (width > 960) assert.ok(inspector.x >= directory.x + directory.width - 1)
    else assert.ok(inspector.y >= directory.y + directory.height - 1)
    assert.ok(inspector.x + inspector.width <= width)
  }
})

test('A desktop host persists the nickname before creating a room', async (t) => {
  const { page, button, posts } = await desktop(t, null, {})
  await page.getByRole('textbox', { name: '昵称' }).fill('  白云  ')
  await button('创建').click()
  await button('创建').waitFor()
  assert.deepEqual(posts, [
    { path: '/api/settings', body: { Nickname: '白云' } },
    { path: '/api/room', body: { Action: 'host', Name: '白云', Provider: 'server' } },
  ])
})

test('A failed nickname update stops room creation and leaves the form editable', async (t) => {
  const { page, button, posts } = await desktop(t, null, {
    respond: ({ path }) => (path === '/api/settings' ? { status: 400, body: '未能保存昵称' } : undefined),
  })
  const field = page.getByRole('textbox', { name: '昵称' })
  await field.fill('白云')
  await button('创建').click()
  await page.getByRole('alert').waitFor()
  assert.match(await page.getByRole('alert').innerText(), /未能保存昵称/)
  assert.equal(posts.length, 1)
  assert.equal(posts[0].path, '/api/settings')
  assert.equal(await field.inputValue(), '白云')
  await field.fill('下次重试')
  assert.equal(await page.getByRole('alert').count(), 0)
})

test('Quick reconnect saves the edited name and stops on a failed save', async (t) => {
  let fail = true
  const { page, button, posts } = await desktop(t, null, {
    initial: {
      Recent: { Action: 'join', Subnet: '10.0.42.0/24', Access: 'mapping', Active: false, UpdatedAt: 2 },
    },
    respond: ({ path }) =>
      fail && path === '/api/settings' ? { status: 400, body: '未能保存昵称' } : undefined,
  })
  await page.getByRole('textbox', { name: '昵称' }).fill('  海风  ')
  assert.equal(await page.locator('.recentDetail').textContent(), '反向代理')
  await button('重连').click()
  await page.getByRole('alert').waitFor()
  const save = { path: '/api/settings', body: { Nickname: '海风' } }
  assert.deepEqual(posts, [save])
  fail = false
  await Promise.all([page.waitForResponse('**/api/room'), button('重连').click()])
  assert.deepEqual(posts, [save, save, { path: '/api/room', body: { Action: 'reconnect', Name: '海风' } }])
})

test('Settings preserve partial updates and restore profile defaults without hiding the avatar', async (t) => {
  const { page, button, posts } = await desktop(t, null, {
    hash: '#settings',
    initial: { Profile: { Name: '旧昵称', WindowsName: '本机', Hidden: true, Custom: false, Version: 1 } },
  })
  await page.getByRole('switch', { name: '启动时打开浏览器' }).click()
  await page.getByText('已保存', { exact: true }).waitFor()
  await button('虚拟网卡').click()
  await page.locator('.access [aria-pressed=true]').filter({ hasText: '虚拟网卡' }).waitFor()
  await button('编辑个人资料').click()
  await button('恢复默认').click()
  await button('保存').click()
  await page.getByRole('dialog').waitFor({ state: 'hidden' })
  assert.deepEqual(posts, [
    { path: '/api/settings', body: { AutoOpen: true } },
    { path: '/api/settings', body: { Wintun: true } },
    { path: '/api/settings', body: { Nickname: '', HideAvatar: false, Photo: '' } },
  ])
})

test('Profile edits keep an untouched photo and send only JPEG data for a replacement', async (t) => {
  const { page, button, posts } = await desktop(t, null, { hash: '#settings' })
  const dialog = page.getByRole('dialog')
  await button('编辑个人资料').click()
  await page.getByRole('textbox', { name: '我的昵称' }).fill('新昵称')
  await button('保存').click()
  await dialog.waitFor({ state: 'hidden' })
  assert.deepEqual(posts, [{ path: '/api/settings', body: { Nickname: '新昵称', HideAvatar: false } }])

  await button('编辑个人资料').click()
  const picker = dialog.locator('input[type=file]')
  await picker.setInputFiles({ name: 'bad.txt', mimeType: 'text/plain', buffer: Buffer.from('invalid') })
  await dialog.getByRole('alert').waitFor()
  assert.match(await dialog.getByRole('alert').innerText(), /PNG/)
  assert.equal(posts.length, 1)
  await picker.setInputFiles(fileURLToPath(new URL('../public/losute.png', import.meta.url)))
  const preview = dialog.locator('.picturePicker > img')
  await preview.waitFor()
  assert.equal(await dialog.getByRole('alert').count(), 0)
  const photo = await preview.getAttribute('src')
  assert.match(photo, /^data:image\/jpeg;base64,\/9j\//)
  await button('保存').click()
  await dialog.waitFor({ state: 'hidden' })
  assert.deepEqual(posts[1], {
    path: '/api/settings',
    body: { Nickname: '新昵称', HideAvatar: false, Photo: photo.split(',')[1] },
  })
})

test('Keyboard selection follows the member ID when peers reorder or leave', async (t) => {
  const room = network()
  const { page, refresh, posts } = await desktop(t, room)
  await page.locator('.subnav button').filter({ hasText: '消息' }).click()
  const select = page.getByRole('combobox', { name: '发送目标' })
  await select.press('Enter')
  await select.press('ArrowDown')
  room.Peers.reverse()
  await refresh()
  await page
    .locator('.selectOption.active')
    .getByText(/10\.0\.255\.2/)
    .waitFor()
  await select.press('Enter')
  await select.getByText(/10\.0\.255\.2/).waitFor()
  room.Peers = room.Peers.filter((peer) => peer.ID !== '2')
  await refresh()
  await select.getByText('目标已离开').waitFor()
  await select.press('Enter')
  await select.press('ArrowUp')
  await select.press('ArrowDown')
  await select.press('Enter')
  await select.getByText(/10\.0\.255\.3/).waitFor()
  assert.deepEqual(posts, [])
})

test('Recipient changes cannot turn a direct draft into a broadcast or redirect it by nickname', async (t) => {
  const room = network()
  const { page, button, refresh, posts } = await desktop(t, room)
  await page.locator('.subnav button').filter({ hasText: '消息' }).click()
  const draft = page.getByRole('textbox', { name: '输入消息' })
  const select = page.getByRole('combobox', { name: '发送目标' })
  const pick = async (name) => {
    await select.click()
    await page.getByRole('option', { name }).click()
  }
  await pick(/10\.0\.255\.2/)
  await draft.fill('只给 2')
  await pick(/10\.0\.255\.3/)
  assert.equal(await draft.inputValue(), '')
  await draft.fill('只给 3')
  await pick('全员广播')
  assert.equal(await draft.inputValue(), '')
  await pick(/10\.0\.255\.2/)
  assert.equal(await draft.inputValue(), '只给 2')
  room.Peers.shift()
  await refresh()
  await select.getByText('目标已离开').waitFor()
  assert.ok(await button('发送').isDisabled())
  await pick(/10\.0\.255\.3/)
  assert.equal(await draft.inputValue(), '只给 3')
  await button('发送').click()
  await page.waitForFunction(() => document.querySelector('.messages input').value === '')
  assert.deepEqual(posts, [{ path: '/api/room', body: { Action: 'send', Text: '只给 3', PeerID: '3' } }])
})

test('Completing a slow send preserves edits made while the request is pending', async (t) => {
  let release
  const gate = new Promise((resolve) => {
    release = resolve
  })
  const { page, button, posts } = await desktop(t, network(), {
    respond: async ({ path }) => {
      if (path === '/api/room') await gate
    },
  })
  await page.locator('.subnav button').filter({ hasText: '消息' }).click()
  const draft = page.getByRole('textbox', { name: '输入消息' })
  await draft.fill('第一条')
  try {
    await button('发送').click()
    assert.ok(await button('发送').isDisabled())
    await draft.fill('下一条')
    await draft.press('Enter')
  } finally {
    release()
  }
  await page.locator('.messages button.primary:enabled').waitFor()
  assert.equal(await draft.inputValue(), '下一条')
  assert.deepEqual(posts, [{ path: '/api/room', body: { Action: 'send', Text: '第一条', PeerID: '' } }])
})

test('Keyboard navigation selects the correct member and Escape dismisses only the top chooser', async (t) => {
  const room = network()
  room.Peers[1].MAC = 'AA:BB:CC:DD:EE:FF'
  const { page, button, posts } = await desktop(t, room)
  const rows = page.locator('.peersList .peerRow')
  await rows.first().press('End')
  assert.equal(await rows.last().getAttribute('aria-pressed'), 'true')
  await rows.last().press('Home')
  assert.equal(await rows.first().getAttribute('aria-pressed'), 'true')
  await page.getByRole('searchbox').fill('  aa:bb ')
  assert.equal(await rows.count(), 1)
  assert.equal(await rows.locator('code').innerText(), '10.0.255.3')
  await button('网络设置').click()
  assert.equal(await page.getByRole('dialog').count(), 1)
  await page.keyboard.press('Escape')
  await page.getByRole('dialog').waitFor({ state: 'hidden' })
  assert.deepEqual(posts, [])
})

test('Network settings follow an invitation issued while the dialog is open', async (t) => {
  const room = network()
  room.PublicSignal = 'opening'
  const { page, button, posts, refresh } = await desktop(t, room)
  await button('网络设置').click()
  const dialog = page.getByRole('dialog', { name: '网络设置' })
  assert.ok(await dialog.getByRole('button', { name: '正在申请入口…' }).isDisabled())

  room.PublicSignal = 'ready'
  room.Code = invite
  await refresh()
  const done = dialog.getByRole('button', { name: '完成' })
  await done.waitFor()
  assert.equal(await dialog.getByLabel('当前邀请码').inputValue(), invite)
  await done.click()
  await dialog.waitFor({ state: 'hidden' })
  assert.deepEqual(posts, [])
})

test('A live room shows the real invitation error and clears it on recovery', async (t) => {
  const room = network()
  room.Code = invite
  room.PublicSignal = 'http-error'
  room.SignalHTTP = 404
  const { page, refresh, posts } = await desktop(t, room)
  const status = page.getByText('邀请入口返回 HTTP 404')
  await status.waitFor()
  room.PublicSignal = 'ready'
  delete room.SignalHTTP
  await refresh()
  await status.waitFor({ state: 'hidden' })
  assert.deepEqual(posts, [])
})

test('Desktop network statistics show local capability and mapping evidence', async (t) => {
  const { page, button } = await desktop(t, withDiscovery())
  await button('交换统计').click()
  const stats = page.locator('.statsSplit')
  await stats.getByText('IPv4 能力').waitFor()
  await stats.getByText('多出口', { exact: true }).waitFor()
  await stats.getByText('4 次响应').waitFor()
  await stats.getByText('3 次变化').waitFor()
  for (const width of [1280, 860, 384]) {
    await page.setViewportSize({ width, height: 760 })
    assert.equal(await stats.evaluate((el) => el.scrollWidth > el.clientWidth), false)
    const readings = stats.locator('.stunReadings dt')
    const first = await readings.nth(0).boundingBox()
    const second = await readings.nth(1).boundingBox()
    if (width > 960) assert.ok(second.x > first.x + first.width)
    else assert.ok(second.y > first.y + first.height)
  }
})

test('Hosts can choose a signed server without an account', async (t) => {
  const { page, button, posts } = await desktop(t, null, { initial: { Servers: ['hq1', 'hq2'] } })
  await page.getByLabel('信令服务器').selectOption('hq2')
  await button('创建').click()
  await page.waitForFunction(() => !document.querySelector('.lobby fieldset:disabled'))
  assert.equal(posts.at(-1).body.Server, 'hq2')
})

test('Windows autostart uses its own preference and rolls back a task error', async (t) => {
  const { page, posts } = await desktop(t, null, {
    hash: '#settings',
    respond: ({ body }) =>
      body?.AutoStart === false ? { status: 400, body: '无法更改开机自启' } : undefined,
  })
  const startup = page.getByRole('switch', { name: '开机自启' })
  await startup.click()
  await page.getByText('已保存', { exact: true }).waitFor()
  await startup.click()
  await page.getByText('无法更改开机自启').waitFor()
  await page.locator('[role=switch][aria-checked=true]').waitFor()
  assert.equal(await startup.getAttribute('aria-checked'), 'true')
  assert.deepEqual(
    posts.map((p) => p.body),
    [{ AutoStart: true }, { AutoStart: false }],
  )
})

test('Windows browser leaves startup recovery to the tray and can cancel it', async (t) => {
  const { page, posts, button, refresh } = await desktop(t, null, {
    initial: {
      Recent: { Action: 'join', Subnet: '10.0.42.0/24', Access: 'mapping', Active: true, UpdatedAt: 2 },
      Recovering: true,
    },
  })
  await page.getByText('正在返回 10.0.42.0/24').waitFor()
  await refresh()
  await Promise.all([page.waitForResponse('**/api/room'), button('取消恢复').click()])
  assert.deepEqual(posts, [{ path: '/api/room', body: { Action: 'leave' } }])
})
