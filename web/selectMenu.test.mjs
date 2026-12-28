import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import {
  selectOptions,
  filterSelectOptions,
  initialSelectIndex,
  moveSelectIndex,
  selectMenuPlacement,
} from './selectMenu.js'

const options = selectOptions([
  { value: '', label: '全部来源群' },
  { value: '20001', label: '同名来源群', description: '群号 20001', meta: '1727 位客户' },
  { value: '20002', label: '同名来源群', description: '群号 20002', meta: '9 位客户' },
  { value: 21, label: '模板 A', disabled: true },
  {
    value: '9007199254740993',
    label: '<img onerror="wrong()">\n长群名',
    description: '群号 9007199254740993',
  },
])

test('options retain exact value types/large IDs and text-only names, rejecting invalid or duplicate values', () => {
  assert.deepEqual(selectOptions(null), [])
  const result = selectOptions([
    { value: 1, label: 'Number' },
    { value: '1', label: 'String' },
    { value: 1, label: 'Duplicate' },
    { value: NaN },
    { value: true },
    { value: null },
    null,
  ])
  assert.deepEqual(
    result.map((option) => option.value),
    [1, '1'],
  )
  assert.equal(options.at(-1).value, '9007199254740993')
  assert.equal(options.at(-1).label, '<img onerror="wrong()">\n长群名')
  assert.notStrictEqual(result[0], options[0])
})

test('search combines name, description, exact ID and count without changing source records', () => {
  assert.deepEqual(
    filterSelectOptions(options, '同名 20002').map((option) => option.value),
    ['20002'],
  )
  assert.deepEqual(
    filterSelectOptions(options, '1727').map((option) => option.value),
    ['20001'],
  )
  assert.deepEqual(
    filterSelectOptions(options, '9007199254740993').map((option) => option.value),
    ['9007199254740993'],
  )
  assert.deepEqual(filterSelectOptions(options, 'not found'), [])
  assert.strictEqual(filterSelectOptions(options, '  '), options)
  assert.deepEqual(filterSelectOptions(options, 'template'), [])
  assert.deepEqual(
    filterSelectOptions(options, '模板 a').map((option) => option.value),
    [21],
  )
})

test('keyboard navigation skips disabled entries, preserves selected identity and wraps explicitly', () => {
  assert.equal(initialSelectIndex(options, '20002'), 2)
  assert.equal(initialSelectIndex(options, 21), 0)
  assert.equal(initialSelectIndex(options, 'unknown'), 0)
  assert.equal(initialSelectIndex([], ''), -1)
  assert.equal(moveSelectIndex(options, 2, 'next'), 4)
  assert.equal(moveSelectIndex(options, 4, 'next'), 0)
  assert.equal(moveSelectIndex(options, 0, 'previous'), 4)
  assert.equal(moveSelectIndex(options, 2, 'first'), 0)
  assert.equal(moveSelectIndex(options, 2, 'last'), 4)
  assert.equal(moveSelectIndex([{ disabled: true }], 0, 'next'), -1)
  assert.equal(moveSelectIndex([], -1, 'last'), -1)
})

test('popup placement bounds long group menus, flips above and respects viewport offsets', () => {
  const below = selectMenuPlacement(
    { left: 200, top: 100, bottom: 142, width: 170 },
    { width: 1366, height: 900 },
    true,
  )
  assert.equal(below.width, 420)
  assert.equal(below.side, 'below')
  assert.equal(below.top, 148)
  assert.equal(below.maxHeight, 360)
  assert.equal(
    selectMenuPlacement({ left: 300, top: 100, bottom: 142, width: 650 }, { width: 1366, height: 900 }, true)
      .width,
    420,
  )
  const above = selectMenuPlacement(
    { left: 1200, top: 820, bottom: 862, width: 170 },
    { width: 1366, height: 900 },
    true,
  )
  assert.equal(above.side, 'above')
  assert.equal(above.left + above.width, 1354)
  assert.ok(above.top >= 12 && above.top + above.maxHeight <= 814)
  const offset = selectMenuPlacement(
    { left: 16, top: 400, bottom: 442, width: 290 },
    { left: 5, top: 200, width: 320, height: 300 },
    true,
  )
  assert.equal(offset.width, 296)
  assert.ok(offset.left >= 17 && offset.left + offset.width <= 313)
  assert.ok(offset.top >= 212 && offset.top + offset.maxHeight <= 488)
})

test('small or zoomed viewports cannot be exceeded by a popup minimum width/height', () => {
  for (const width of [240, 300, 320, 390, 1366]) {
    for (const height of [130, 240, 900]) {
      const rect = { left: width - 190, top: height - 90, bottom: height - 48, width: 180 }
      const placed = selectMenuPlacement(rect, { width, height }, true, 600)
      assert.ok(placed.width <= width - 24 && placed.width >= 0)
      assert.ok(placed.left >= 12 && placed.left + placed.width <= width - 12)
      assert.ok(placed.top >= 12 && placed.top + placed.maxHeight <= height - 12)
    }
  }
})

test('the component uses native top-layer popover, explicit values and cleaned lifecycle listeners', () => {
  const source = readFileSync(new URL('./SelectMenu.vue', import.meta.url), 'utf8')
  assert.ok(
    source.includes('popover="manual"') &&
      source.includes('showPopover()') &&
      source.includes('hidePopover()'),
  )
  assert.ok(!source.includes('Teleport') && !source.includes('v-html'))
  assert.ok(source.includes('data-select-menu') && source.includes(':data-value="String(option.value)"'))
  assert.ok(
    source.includes("emit('update:modelValue', option.value)") &&
      source.includes("emit('change', option.value)"),
  )
  assert.ok(
    source.includes('event.isComposing') &&
      source.includes("event.key === 'Escape'") &&
      source.includes("event.key === 'Tab'"),
  )
  assert.ok(
    source.includes('onBeforeUnmount(') &&
      source.includes('observer?.disconnect()') &&
      source.includes("document.removeEventListener('focusin'"),
  )
})

test('group counts remain a horizontal badge beside long names without shrinking into one-character lines', () => {
  const css = readFileSync(new URL('./select-menu.css', import.meta.url), 'utf8')
  const badge = css.match(/\.select-menu-option-meta\s*\{([^}]+)\}/)[1]
  assert.match(badge, /flex:\s*0 0 auto/)
  assert.match(badge, /max-width:\s*40%/)
  assert.match(badge, /white-space:\s*nowrap/)
  assert.match(badge, /overflow:\s*hidden/)
  assert.match(badge, /text-overflow:\s*ellipsis/)
  assert.ok(!badge.includes('overflow-wrap: anywhere'))
})
