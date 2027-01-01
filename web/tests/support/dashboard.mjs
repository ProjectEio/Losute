import assert from 'node:assert/strict'
import { before, after } from 'node:test'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { chromium } from 'playwright-core'
import { invite } from './fixtures.mjs'

let browser
before(async () => {
  const channel = process.env.LOSUTE_TEST_BROWSER || (process.platform === 'win32' ? 'msedge' : undefined)
  browser = await chromium.launch({ channel })
})
after(async () => browser?.close())

// Intercept every request. No real dashboard, clipboard, invitation, or account is used.
const origin = 'http://losute.test'
const bundle = process.env.LOSUTE_TEST_UI ?? fileURLToPath(new URL('../../build/ui/', import.meta.url))

export async function attachBridge(page, code = invite) {
  await page.evaluate((code) => {
    const { port1, port2 } = new MessageChannel()
    window.nativeRequests = []
    window.notifyApp = (event) => port2.postMessage(event)
    port2.onmessage = ({ data }) => {
      if (data === 'listen' || data === 'root') window.backMode = data
      else {
        const request = JSON.parse(data)
        window.nativeRequests.push(request)
        const value = request.action === 'paste' ? code : 'ok'
        port2.postMessage(JSON.stringify({ id: request.id, value }))
      }
    }
    window.dispatchEvent(new MessageEvent('message', { data: 'losute-android', ports: [port1] }))
  }, code)
}

export async function open(t, room = null, options = {}) {
  const {
    android = true,
    hash = '#room',
    waitForShell = true,
    bridge = android,
    respond,
    initial = {},
  } = options
  const viewport = options.viewport ?? (android ? { width: 384, height: 788 } : { width: 1280, height: 820 })
  const page = await browser.newPage({
    viewport,
    hasTouch: android,
    isMobile: android,
    reducedMotion: 'reduce',
    locale: 'zh-CN',
  })
  page.setDefaultTimeout(5500)
  const errors = []
  const assets = new Set()
  const requests = []
  const posts = []
  const state = {
    Android: android,
    Wintun: false,
    AutoOpen: false,
    Profile: { Name: 'Android', WindowsName: 'Android', Version: 1, Custom: false, Hidden: false },
    SettingsWarning: '',
    Login: { Connected: false, Provider: '', UserCode: '', Error: '' },
    Room: room,
    ...initial,
  }
  page.on('pageerror', (e) => errors.push(e.message))
  t.after(async () => {
    await page.close()
    assert.deepEqual(errors, [])
  })
  await page.route('**/*', async (route) => {
    const request = route.request()
    const url = new URL(request.url())
    if (url.origin !== origin) return route.abort()
    const path = url.pathname
    if (!path.startsWith('/api/')) {
      if (path !== '/' && !path.startsWith('/assets/') && !['/losute.png', '/mascot.png'].includes(path))
        return route.abort()
      const asset = path === '/' ? '/index.html' : path
      assets.add(asset)
      return route.fulfill({ path: join(bundle, asset) })
    }
    const body = request.postDataJSON()
    const call = { path, body, method: request.method(), search: url.search, headers: request.headers() }
    requests.push(call)
    if (call.method === 'POST') posts.push({ path, body })
    const response = await respond?.({ ...call, state })
    if (response) return route.fulfill(response)
    if (path === '/api/state') return route.fulfill({ json: state })
    if (path.startsWith('/api/avatar/')) return route.fulfill({ status: 204 })
    if (path === '/api/login') {
      state.Login = {
        Connected: false,
        Provider: body?.Provider || 'microsoft',
        UserCode: 'ABCD-EFGH',
        ExpiresAt: Date.now() + 60000,
      }
      return route.fulfill({ status: 204 })
    }
    if (path === '/api/logout') {
      state.Login = { Connected: false, Provider: '', UserCode: '', Error: '' }
      return route.fulfill({ status: 204 })
    }
    if (path === '/api/settings') {
      if ('Nickname' in body) state.Profile.Name = body.Nickname || state.Profile.WindowsName
      if ('HideAvatar' in body) state.Profile.Hidden = body.HideAvatar
      if ('Wintun' in body) state.Wintun = body.Wintun
      if ('AutoOpen' in body) state.AutoOpen = body.AutoOpen
      return route.fulfill({ status: 204 })
    }
    if (path === '/api/room' || path === '/api/quit') return route.fulfill({ status: 204 })
    errors.push('Unexpected API request: ' + path)
    return route.abort()
  })
  await page.goto(origin + '/' + hash)
  if (waitForShell) {
    await page.waitForSelector(android ? '.androidApp' : '.topbar')
    await page.evaluate(() => document.fonts.ready)
  }
  if (bridge) await attachBridge(page)
  const button = (name) => page.getByRole('button', { name, exact: true })
  const tap = (name) => button(name).tap()
  const notify = (event) => page.evaluate((name) => window.notifyApp(name), event)
  const back = async () => {
    await page.waitForFunction(() => window.backMode === 'listen')
    await notify('back')
  }
  const refresh = () => page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')))
  return { page, button, tap, notify, back, refresh, state, posts, requests, assets }
}

export function desktop(t, room = null, options = {}) {
  return open(t, room, { ...options, android: false })
}
