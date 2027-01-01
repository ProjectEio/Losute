import assert from 'node:assert/strict'
import { test } from 'node:test'
import { desktop, open } from './support/dashboard.mjs'

test('Tab launch consumes the key once, removes it from the URL and preserves the intended page', async (t) => {
  const { page, requests, button } = await desktop(t, null, { hash: '#settings?fake-tab-key' })
  await page.locator('.editor').waitFor()
  assert.equal(new URL(page.url()).hash, '#settings')
  await button('虚拟网卡').click()
  await page.locator('.access [aria-pressed=true]').filter({ hasText: '虚拟网卡' }).waitFor()
  await page.reload()
  await page.locator('.editor').waitFor()
  assert.ok(requests.filter((r) => r.path === '/api/state').length >= 3)
  assert.ok(requests.some((r) => r.path === '/api/avatar/self'))
  for (const req of requests) {
    assert.equal(req.headers['x-losute'], 'fake-tab-key')
    if (req.path === '/api/state') assert.equal(req.search, '')
    if (req.method === 'POST') assert.equal(req.headers['content-type'], 'application/json')
  }
})

test('Only the shell selected by the service loads its JavaScript and CSS', async (t) => {
  for (const android of [true, false]) {
    const { assets } = await open(t, null, { android })
    const expected = android ? 'AndroidApp' : 'DesktopApp'
    const excluded = android ? 'DesktopApp' : 'AndroidApp'
    for (const extension of ['.css', '.js']) {
      assert.ok([...assets].some((path) => path.includes(expected) && path.endsWith(extension)))
      assert.ok(![...assets].some((path) => path.includes(excluded) && path.endsWith(extension)))
    }
  }
})

test('A temporary service failure retains the current form and disables mutations until refresh succeeds', async (t) => {
  let failed = false
  const { page, button, refresh } = await desktop(t, null, {
    initial: { Login: { Connected: true, UserCode: '', Error: '' } },
    respond: ({ path }) =>
      failed && path === '/api/state' ? { status: 503, body: 'unavailable' } : undefined,
  })
  const name = page.getByRole('textbox', { name: '昵称' })
  await name.fill('保留这份草稿')
  failed = true
  await refresh()
  await page.getByText('本地服务离线，正在重连').waitFor()
  assert.ok(await button('创建').isDisabled())
  assert.equal(await name.inputValue(), '保留这份草稿')
  failed = false
  await refresh()
  await page.getByRole('alert').waitFor({ state: 'hidden' })
  assert.ok(await button('创建').isEnabled())
  assert.equal(await name.inputValue(), '保留这份草稿')
})

test('403 on an action locks the dashboard and stops visibility and hash refreshes', async (t) => {
  const { page, button, refresh, requests } = await desktop(t, null, {
    respond: ({ path }) => (path === '/api/settings' ? { status: 403 } : undefined),
  })
  await button('虚拟网卡').click()
  await page.getByText('会话已失效，请重新打开 Losute').waitFor()
  const polls = () => requests.filter((r) => r.path === '/api/state').length
  const before = polls()
  await refresh()
  await page.evaluate(() => {
    location.hash = 'settings'
  })
  await page.waitForFunction(() => location.hash === '#settings')
  assert.equal(polls(), before)
  assert.equal(await page.locator('.topbar').count(), 0)
})

test('An initial locked session does not load a platform or try a privileged action', async (t) => {
  const { page, assets, posts } = await desktop(t, null, {
    waitForShell: false,
    respond: ({ path }) => (path === '/api/state' ? { status: 403 } : undefined),
  })
  await page.getByText('会话已失效，请重新打开 Losute').waitFor()
  assert.equal(
    [...assets].some((url) => /DesktopApp|AndroidApp/.test(url)),
    false,
  )
  assert.deepEqual(posts, [])
})

test('An expired refresh between nickname save and room entry cancels the second command', async (t) => {
  let expired = false
  const { page, button, posts } = await desktop(t, null, {
    initial: { Login: { Connected: true, UserCode: '', Error: '' } },
    respond: ({ path }) => {
      if (path === '/api/settings') expired = true
      if (path === '/api/state' && expired) return { status: 403 }
    },
  })
  await page.getByRole('textbox', { name: '昵称' }).fill('新昵称')
  await button('创建').click()
  await page.getByText('会话已失效，请重新打开 Losute').waitFor()
  assert.deepEqual(
    posts.map((post) => post.path),
    ['/api/settings'],
  )
})

test('Polling preserves the latest access choice until all queued saves finish', async (t) => {
  const first = Promise.withResolvers()
  const second = Promise.withResolvers()
  const { page, button, posts, refresh, state } = await desktop(t, null, {
    hash: '#settings',
    respond: async ({ path, body }) => {
      if (path === '/api/settings') await (body.Wintun ? first.promise : second.promise)
    },
  })
  const mode = page.getByRole('group', { name: '接入模式' })
  const selected = () => mode.locator('[aria-pressed=true]').innerText()
  try {
    await button('虚拟网卡').click()
    await button('反向代理').click()
    assert.equal(await selected(), '反向代理')
    const saving = page.waitForRequest(
      (req) => req.url().endsWith('/api/settings') && !req.postDataJSON().Wintun,
    )
    first.resolve()
    await saving
    assert.equal(state.Wintun, true)
    state.SettingsWarning = '已刷新服务状态'
    await refresh()
    await page.getByText(state.SettingsWarning).waitFor()
    assert.deepEqual(
      posts.map(({ body }) => body),
      [{ Wintun: true }, { Wintun: false }],
    )
    assert.equal(await selected(), '反向代理')
    const saved = page.waitForResponse('**/api/settings')
    second.resolve()
    await saved
  } finally {
    first.resolve()
    second.resolve()
  }
  assert.equal(state.Wintun, false)
  assert.equal(await selected(), '反向代理')
})

test('A failed preference save restores the server value without losing the error', async (t) => {
  const { page, button } = await desktop(t, null, {
    hash: '#settings',
    respond: ({ path }) => (path === '/api/settings' ? { status: 400, body: '设置未保存' } : undefined),
  })
  await button('虚拟网卡').click()
  await page.getByText('设置未保存').waitFor()
  await page.locator('.access [aria-pressed=true]').filter({ hasText: '反向代理' }).waitFor()
  assert.ok(await button('虚拟网卡').isEnabled())
})

test('A fresh snapshot wins even when the earlier visibility request finishes last', async (t) => {
  let slow = false
  let release, started
  const gate = new Promise((resolve) => {
    release = resolve
  })
  const pending = new Promise((resolve) => {
    started = resolve
  })
  const { page, refresh, state } = await desktop(t, null, {
    respond: async ({ path, state }) => {
      if (path !== '/api/state' || !slow) return
      slow = false
      const old = { ...state, SettingsWarning: '过期响应' }
      started()
      await gate
      return { json: old }
    },
  })
  slow = true
  await refresh()
  await pending
  state.SettingsWarning = '最新响应'
  await refresh()
  await page.getByText('最新响应').waitFor()
  release()
  await page.evaluate(
    () => new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(() => resolve()))),
  )
  assert.equal(await page.getByRole('alert').innerText(), '最新响应')
})

test('Desktop exit only posts after confirmation and shows a terminal state', async (t) => {
  const { button, page, posts } = await desktop(t)
  await button('退出 Losute').click()
  await button('取消').click()
  assert.deepEqual(posts, [])
  await button('退出 Losute').click()
  await button('确认').click()
  await page.getByText('Losute 已退出').waitFor()
  assert.deepEqual(posts, [{ path: '/api/quit', body: {} }])
})
