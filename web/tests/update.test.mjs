import assert from 'node:assert/strict'
import test from 'node:test'
import { desktop, open } from './support/dashboard.mjs'

const initial = { Update: { Current: '1.0.1', Latest: '1.0.2', Offline: false, Checking: false } }

test('Windows updates use the local verified ZIP endpoint after a click', async (t) => {
  const { page, button, posts } = await desktop(t, null, {
    initial,
    respond: ({ path }) => {
      if (path === '/api/update/download') return { contentType: 'application/zip', body: 'checked' }
    },
  })
  await page.getByText('可更新至 v1.0.2').waitFor()
  assert.equal(posts.length, 0)
  const downloaded = page.waitForEvent('download')
  await button('下载并校验').click()
  assert.equal((await downloaded).suggestedFilename(), 'Losute-Windows-amd64.zip')
  assert.deepEqual(posts, [{ path: '/api/update/download', body: {} }])
  await button('稍后提醒').click()
  await page.locator('.updateNotice').waitFor({ state: 'hidden' })
})

test('Android exports only after successful verification and fits a narrow viewport', async (t) => {
  let valid = false
  const { page, tap } = await open(t, null, {
    initial,
    viewport: { width: 320, height: 640 },
    respond: ({ path }) => {
      if (path === '/api/update/download') return valid ? { status: 204 } : { status: 502, body: '校验失败' }
    },
  })
  assert.equal(await page.locator('.updateNotice').evaluate((el) => el.scrollWidth <= el.clientWidth), true)
  await tap('下载并校验')
  await page.getByText('校验失败').waitFor()
  assert.equal(await page.evaluate(() => window.nativeRequests.length), 0)
  valid = true
  await tap('下载并校验')
  await page.waitForFunction(() => window.nativeRequests.some((r) => r.action === 'saveUpdate'))
})
