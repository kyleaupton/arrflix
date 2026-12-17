// Adds a probe to the phone build that nginx is serving, so `iphone.mjs js` can
// run JavaScript in the installed app. Runs in the dev container. The probe
// evaluates whatever is in cmd.txt, so it is only ever put in the served copy;
// the next `just web-next-phone` build doesn't have it.

import { createHash } from 'node:crypto'
import { readFileSync, writeFileSync } from 'node:fs'

const dir = '/app/web-next/node_modules/.phone/'

function probe() {
  let seen = ''
  setInterval(async () => {
    try {
      const command = await (await fetch(`/cmd.txt?${Date.now()}`, { cache: 'no-store' })).text()
      if (!command || command === seen) return
      seen = command
      const split = command.indexOf('\n')
      let result
      try {
        result = await (0, eval)(command.slice(split + 1))
      } catch (e) {
        result = `ERR ${e}`
      }
      const answer = (JSON.stringify(result) ?? 'undefined').slice(0, 2000)
      // Nothing handles this address. The answer is read from nginx's access log.
      await fetch(`/api/probe?id=${command.slice(0, split)}&r=${encodeURIComponent(answer)}`)
    } catch {
      // Offline or between builds: ask again on the next tick.
    }
  }, 400)
}

const html = readFileSync(`${dir}index.html`, 'utf8').replace(
  '</head>',
  () => `<script>(${probe})()</script></head>`,
)
const revision = createHash('md5').update(html).digest('hex')

// The service worker only fetches index.html again when its revision changes.
const entry = /\{"revision":"[0-9a-f]+","url":"index.html"\}/
const worker = readFileSync(`${dir}sw.js`, 'utf8')
if (!entry.test(worker)) throw new Error('index.html is not in the service worker’s file list')

writeFileSync(`${dir}cmd.txt`, '')
writeFileSync(`${dir}index.html`, html)
writeFileSync(`${dir}sw.js`, worker.replace(entry, `{"revision":"${revision}","url":"index.html"}`))
