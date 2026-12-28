/** Gate pointer-hover styles by input capability without disabling keyboard focus.
 * Uses the existing build dependency; never installs or executes remote scripts.
 */
import { createRequire } from 'node:module'
import { readFileSync, writeFileSync, readdirSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import path from 'node:path'

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..')
const require = createRequire(path.join(root, 'web', 'package.json'))
const postcss = require('postcss')
const write = process.argv.includes('--write')
const names = process.argv.slice(2).filter((item) => !item.startsWith('--'))
const files = names.length ? names : readdirSync(path.join(root, 'web')).filter((item) => item.endsWith('.css')).map((name) => `web/${name}`)
let changed = 0
for (const name of files) {
  const file = path.resolve(root, name)
  if (!file.startsWith(path.join(root, 'web') + path.sep) || !file.endsWith('.css')) throw Error(`Unexpected stylesheet: ${name}`)
  const css = postcss.parse(readFileSync(file, 'utf8'), { from: file })
  const candidates = []
  css.walkRules((rule) => {
    if (!rule.selector.includes(':hover')) return
    let gated = false
    for (let parent = rule.parent; parent; parent = parent.parent) {
      if (parent.type === 'atrule' && parent.name === 'media' && /\(hover:\s*hover\)/.test(parent.params) && /\(pointer:\s*fine\)/.test(parent.params)) gated = true
    }
    if (!gated) candidates.push(rule)
  })
  for (const rule of candidates) {
    const selectors = postcss.list.comma(rule.selector)
    const hover = selectors.filter((selector) => selector.includes(':hover'))
    const ordinary = selectors.filter((selector) => !selector.includes(':hover'))
    const gate = postcss.atRule({ name: 'media', params: '(hover: hover) and (pointer: fine)' })
    const before = ordinary.length ? [rule.clone({ selector: ordinary.join(',\n') }), gate] : [gate]
    rule.replaceWith(...before)
    rule.selector = hover.join(',\n')
    gate.append(rule)
  }
  if (candidates.length) {
    changed += candidates.length
    if (write) writeFileSync(file, css.toString())
    console.log(`${write ? 'GATED' : 'UNGATED'} ${name}: ${candidates.length}`)
  }
}
if (changed && !write) process.exitCode = 1
else console.log(`HOVER_CAPABILITY_CHECK=PASS; ${write ? 'updated' : 'remaining'}=${changed}`)
