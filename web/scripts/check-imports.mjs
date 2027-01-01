// Validate the actual source graph, including dynamic imports, type-only
// edges and CSS entry points. No production code is executed here.
import { readFileSync } from 'node:fs'
import { dirname, relative, resolve, sep } from 'node:path'
import { fileURLToPath } from 'node:url'
import ts from 'typescript'

const root = fileURLToPath(new URL('../src/', import.meta.url))
const display = (file) => relative(root, file).split(sep).join('/')
const sources = new Set(ts.sys.readDirectory(root, ['.ts', '.tsx', '.css']).map((file) => resolve(file)))
const problems = new Set()
const visited = new Set()
const stack = []

function permits(from, to) {
  const [layer, area] = from.split('/')
  const [dependency, other] = to.split('/')
  if (from === 'main.tsx' || layer === 'app') return true
  if (layer === 'shared' || layer === 'styles') return dependency === 'shared' || dependency === 'styles'
  if (layer === 'core') {
    if (dependency !== 'core') return false
    if (area === 'model') return other === 'model'
    if (area === 'api') return other === 'api' || other === 'model'
    return true
  }
  if (layer === 'features') return ['features', 'core', 'shared', 'styles'].includes(dependency)
  if (layer === 'platforms')
    return dependency === 'platforms'
      ? area === other
      : ['features', 'core', 'shared', 'styles'].includes(dependency)
  return false
}

function imports(file) {
  const text = readFileSync(file, 'utf8')
  if (file.endsWith('.css')) {
    return Array.from(text.matchAll(/^\s*@import\s+['"]([^'"]+)['"]/gm), (match) => match[1])
  }
  return ts.preProcessFile(text, true, true).importedFiles.map((item) => item.fileName)
}

function visit(file) {
  if (stack.includes(file)) {
    problems.add(
      'Circular dependency: ' + [...stack.slice(stack.indexOf(file)), file].map(display).join(' -> '),
    )
    return
  }
  if (visited.has(file)) return
  visited.add(file)
  stack.push(file)
  const from = display(file)
  for (const name of imports(file)) {
    if (!name.startsWith('.') && !name.startsWith('@/')) continue
    const base = name.startsWith('@/') ? resolve(root, name.slice(2)) : resolve(dirname(file), name)
    const target = [
      base,
      base + '.ts',
      base + '.tsx',
      resolve(base, 'index.ts'),
      resolve(base, 'index.tsx'),
    ].find((path) => sources.has(path))
    if (!target) {
      problems.add('Missing local import: ' + from + ' -> ' + name)
      continue
    }
    if (!permits(from, display(target)))
      problems.add('Invalid dependency: ' + from + ' -> ' + display(target))
    visit(target)
  }
  stack.pop()
}

visit(resolve(root, 'main.tsx'))
for (const file of sources) {
  if (!visited.has(file) && !file.endsWith('.d.ts')) problems.add('Unreachable module: ' + display(file))
}

if (problems.size) {
  for (const problem of problems) console.error(problem)
  process.exitCode = 1
} else {
  console.log('Module boundaries OK (' + visited.size + ' source files)')
}
