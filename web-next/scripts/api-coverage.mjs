#!/usr/bin/env node
// Lists the API operations web-next doesn't call yet, so nothing the old app
// does is lost at cutover. Operations the old app calls come first: each one is
// either rebuilt or dropped on purpose.
//
//   npm run api-coverage
//
// An operation counts as called when a non-test file imports its SDK function or
// its query/mutation helper. Importing only the query key doesn't count, since
// that only invalidates a cache.

import { globSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'

const root = fileURLToPath(new URL('../..', import.meta.url))

const sdk = readFileSync(join(root, 'web-next/src/client/sdk.gen.ts'), 'utf8')
const operations = [...sdk.matchAll(/^export const (\w+) = </gm)].map((m) => m[1]).sort()
if (!operations.length) throw new Error('no operations found in web-next/src/client/sdk.gen.ts')

function calledBy(app) {
  const src = join(root, app, 'src')
  const called = new Set()
  for (const file of globSync('**/*.{ts,vue}', { cwd: src })) {
    if (file.startsWith('client/') || file.startsWith('test/') || file.endsWith('.test.ts'))
      continue
    const code = readFileSync(join(src, file), 'utf8')
    for (const [, names] of code.matchAll(/import\s*\{([^}]*)\}\s*from\s*['"]@\/client\b/g)) {
      for (const name of names.split(',')) {
        const imported = name.trim().split(/\s+as\s+/)[0]
        called.add(imported.replace(/(?:Infinite)?Options$|Mutation$/, ''))
      }
    }
  }
  return called
}

const oldApp = calledBy('web')
const newApp = calledBy('web-next')
const missing = operations.filter((op) => !newApp.has(op))

function print(heading, ops) {
  if (!ops.length) return
  console.log(`${heading} (${ops.length})`)
  for (const op of ops) console.log(`  ${op}`)
  console.log()
}

print(
  'In the old app, not in web-next',
  missing.filter((op) => oldApp.has(op)),
)
print(
  'In neither app',
  missing.filter((op) => !oldApp.has(op)),
)
console.log(`web-next calls ${operations.length - missing.length}/${operations.length} operations`)
