import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { namedMenuOptions, sourceGroupMenuOptions, templateMenuOptions } from './dropdownOptions.js'

test('named filter options retain empty reset semantics and independent exact labels', () => {
  assert.deepEqual(namedMenuOptions(['工作客户', '工作客户', '', 3, '海外客户'], '全部分组'), [
    { value: '', label: '全部分组' },
    { value: '工作客户', label: '工作客户' },
    { value: '海外客户', label: '海外客户' },
  ])
  assert.deepEqual(namedMenuOptions(null), [])
})

test('source options separate names, identifiers and counts without losing large or duplicate-name IDs', () => {
  const groups = [
    { id: '20001', name: '同名群', count: 10 },
    { id: '20002', name: '同名群', count: 0 },
    { id: '9007199254740993', name: '', count: 501 },
  ]
  const options = sourceGroupMenuOptions(groups, '', true)
  assert.equal(options.length, 4)
  assert.deepEqual(options[0], { value: '', label: '全部来源群' })
  assert.equal(options[1].label, options[2].label)
  assert.notEqual(options[1].value, options[2].value)
  assert.equal(options[1].description, '群号 20001')
  assert.equal(options[2].meta, '0 位客户')
  assert.equal(options[3].value, '9007199254740993')
  assert.equal(options[3].label, 'QQ群 9007199254740993')
  assert.deepEqual(groups[0], { id: '20001', name: '同名群', count: 10 })
})

test('missing selected source is explicit and disabled, never silently replaced or reset to all', () => {
  const options = sourceGroupMenuOptions([], '20001')
  assert.equal(options.length, 1)
  assert.equal(options[0].value, '20001')
  assert.equal(options[0].disabled, true)
  assert.equal(options[0].meta, '暂无成员')
  assert.deepEqual(sourceGroupMenuOptions([], 'not-an-id'), [])
  assert.deepEqual(sourceGroupMenuOptions([]), [])
})

test('template option IDs remain numeric and labels/descriptions stay inert text', () => {
  const options = templateMenuOptions([
    { ID: 2, Label: '<img onerror=alert(1)>', Subject: 'Hello\nworld' },
    { ID: '3', Label: 'string ID' },
    { ID: 0 },
  ])
  assert.equal(options.length, 1)
  assert.equal(options[0].value, 2)
  assert.equal(typeof options[0].value, 'number')
  assert.equal(options[0].label, '<img onerror=alert(1)>')
  assert.equal(options[0].description, '主题：Hello\nworld')
})

test('customer filters and task selects share the menu while keeping original payload binding and source guards', () => {
  const customers = readFileSync(new URL('./Customers.vue', import.meta.url), 'utf8')
  const tasks = readFileSync(new URL('./Tasks.vue', import.meta.url), 'utf8')
  assert.equal((customers.match(/<SelectMenu\b/g) || []).length, 4)
  assert.equal((tasks.match(/<SelectMenu\b/g) || []).length, 6)
  for (const label of ['筛选客户分组', '筛选来源QQ群', '筛选客户邮箱类型', '筛选客户发送记录'])
    assert.ok(customers.includes('label="' + label + '"'))
  for (const label of [
    '筛选发送任务状态',
    '任务邮件模板',
    'QQ等级顺序',
    '已发送客户',
    '目标客户分组',
    '目标来源QQ群',
  ])
    assert.ok(tasks.includes('label="' + label + '"'))
  assert.ok(
    customers.includes('v-model="sourceQQGroupID"') &&
      customers.includes('SourceQQGroupID: sourceQQGroupID.value'),
  )
  assert.ok(customers.includes('sourceGroupMenuOptions(sourceGroups.value, sourceQQGroupID.value, true)'))
  assert.ok(
    tasks.includes('v-model="form.TemplateID"') && !tasks.includes('v-model.number="form.TemplateID"'),
  )
  assert.ok(tasks.includes('SourceQQGroupID: taskSourceQQGroup(form)'))
  assert.ok(
    tasks.includes("!(form.TargetMode === 'sourceQQ' && !validSourceQQGroupID(form.SourceQQGroupID))"),
  )
  assert.ok(!tasks.includes('<select'))
})
