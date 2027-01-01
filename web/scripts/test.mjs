// A simultaneous desktop or Android build replaces build/ui. Each test run
// needs its own matching index, lazy chunks and fonts until the browser exits.
import { spawnSync } from 'node:child_process'
import { mkdtempSync, realpathSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { build } from 'vite'

const root = realpathSync(tmpdir())
const outDir = mkdtempSync(join(root, 'losute-web-'))
try {
  await build({ build: { outDir, emptyOutDir: false } })
  const result = spawnSync(process.execPath, ['--test', ...process.argv.slice(2)], {
    stdio: 'inherit',
    env: { ...process.env, LOSUTE_TEST_UI: outDir },
  })
  if (result.error) throw result.error
  process.exitCode = result.status ?? 1
} finally {
  if (realpathSync(outDir) === outDir) rmSync(outDir, { recursive: true })
}
