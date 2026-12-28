import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import {
  validSourceQQGroupID,
  sourceQQGroups,
  sourceQQGroupName,
  sourceQQGroupLabel,
  customerSourceQQGroups,
  taskSourceQQGroup,
  frozenSourceQQGroup,
} from './sourceQQGroups.js'
import { customerListScope } from './listWorkspace.js'
import { taskFormIssue } from './taskFormat.js'

const valid = {
  Name: '来源群任务',
  UseAllAvailableSenders: true,
  EligibleSenderCount: 501,
  TemplateID: 2,
  Concurrency: 4,
  Goal: 10,
  TargetMode: 'sourceQQ',
  SourceQQGroupID: '9007199254740993',
  SourceQQGroups: [{ id: '9007199254740993', name: '项目群', count: 20 }],
  LevelOrder: 'level_desc',
  SentPolicy: 'unsent',
  EligibleCustomerCount: 20,
}

test('source group IDs remain exact positive 63-bit decimal strings, rejecting coercion and fragments', () => {
  for (const id of ['1', '1007382401', '9007199254740993', '9223372036854775807'])
    assert.equal(validSourceQQGroupID(id), true)
  for (const id of [
    '',
    '0',
    '01',
    '-1',
    '1e10',
    ' 10001',
    '10001 ',
    '9223372036854775808',
    '9'.repeat(20),
    10001,
    null,
    {},
    '1 OR 1=1',
  ])
    assert.equal(validSourceQQGroupID(id), false)
})

test('source group options deduplicate by exact ID, never by potentially equal names', () => {
  const groups = sourceQQGroups([
    { id: '10001', name: '同名群', count: 2 },
    { id: '10002', name: '同名群', count: 3 },
    { id: '10001', name: 'duplicate', count: 999 },
    { id: '10003', name: '', count: 0 },
    { id: 10004, name: 'bad' },
    { id: '0' },
    null,
  ])
  assert.deepEqual(groups, [
    { id: '10001', name: '同名群', count: 2 },
    { id: '10002', name: '同名群', count: 3 },
    { id: '10003', name: '', count: 0 },
  ])
  assert.equal(sourceQQGroupName(groups[2]), 'QQ群 10003')
  assert.match(sourceQQGroupLabel(groups[0]), /同名群 · 群号 10001 · 2 位客户/)
  assert.notEqual(sourceQQGroupLabel(groups[0]), sourceQQGroupLabel(groups[1]))
  assert.deepEqual(sourceQQGroups(null), [])
})

test('customer provenance comes only from explicit QQ profile sources and retains long multiline inert names', () => {
  assert.deepEqual(customerSourceQQGroups({ email: '10001@qq.com', group: '客户自定义分组' }), [])
  assert.deepEqual(
    customerSourceQQGroups({ qqProfile: { qq: 10001, groups: [{ id: '20001', name: '猜测' }] } }),
    [],
  )
  const name = '<img src=x onerror=alert(1)>\n' + '很长的来源QQ群'.repeat(20)
  const groups = customerSourceQQGroups({
    qqProfile: {
      qq: '10001',
      groups: [
        { id: '20001', name },
        { id: '20001', name: '重复' },
        { id: '20002', name: '' },
      ],
    },
  })
  assert.equal(groups.length, 2)
  assert.equal(groups[0].name, name)
  assert.ok(sourceQQGroupLabel(groups[0]).includes('<img'))
  const source = readFileSync(new URL('./Customers.vue', import.meta.url), 'utf8')
  assert.ok(source.includes('{{ sourceQQGroupName(row.sourceGroups[0]) }}'))
  assert.ok(source.includes('{{ sourceQQGroupName(source) }}'))
  assert.ok(!source.includes('v-html='))
})

test('source filter scopes invalidate selection while harmless search spaces remain equivalent', () => {
  const base = { query: ' name ', page: 2, sourceQQGroupID: '10001' }
  assert.equal(customerListScope(base), customerListScope({ ...base, query: 'name' }))
  assert.notEqual(customerListScope(base), customerListScope({ ...base, sourceQQGroupID: '10002' }))
  assert.notEqual(customerListScope(base), customerListScope({ ...base, sourceQQGroupID: '' }))
})

test('source mode validates a current group and does not let blank, invalid or disappeared groups send all', () => {
  assert.equal(taskFormIssue(valid), '')
  assert.equal(taskSourceQQGroup(valid), '9007199254740993')
  for (const SourceQQGroupID of ['', 'bad', 9007199254740993])
    assert.match(taskFormIssue({ ...valid, SourceQQGroupID }), /来源QQ群/)
  assert.match(taskFormIssue({ ...valid, SourceQQGroupID: '10002' }), /重新选择/)
  assert.equal(taskSourceQQGroup({ ...valid, TargetMode: 'all' }), '')
  assert.equal(taskSourceQQGroup({ ...valid, TargetMode: 'group', CustomerGroup: '客户分组' }), '')
  assert.equal(taskSourceQQGroup({ ...valid, TargetMode: 'selected', CustomerIDs: [1] }), '')
})

test('501 available senders and the full 10000 pool are supported without weakening hundred-worker bounds', () => {
  assert.equal(taskFormIssue({ ...valid, EligibleSenderCount: 501 }), '')
  assert.equal(taskFormIssue({ ...valid, EligibleSenderCount: 10000, Concurrency: 100 }), '')
  assert.match(taskFormIssue({ ...valid, EligibleSenderCount: 10001 }), /10000/)
  assert.match(taskFormIssue({ ...valid, EligibleSenderCount: 501, Concurrency: 101 }), /1–100/)
  assert.match(taskFormIssue({ ...valid, EligibleSenderCount: 2, Concurrency: 4 }), /不能超过/)
})

test('frozen task source names never use the current registry or invent provenance for legacy tasks', () => {
  assert.equal(frozenSourceQQGroup(null), null)
  assert.equal(frozenSourceQQGroup({}), null)
  assert.equal(frozenSourceQQGroup({ sourceQQGroupName: 'name without identity' }), null)
  assert.deepEqual(frozenSourceQQGroup({ sourceQQGroupID: '10001', sourceQQGroupName: '创建时群名' }), {
    id: '10001',
    name: '创建时群名',
  })
  assert.equal(sourceQQGroupName(frozenSourceQQGroup({ sourceQQGroupID: '10001' })), 'QQ群 10001')
})

test('customer UI offers independent source filter, exact-group navigation and complete source dialog', () => {
  const source = readFileSync(new URL('./Customers.vue', import.meta.url), 'utf8')
  for (const content of [
    'SourceQQGroupID: sourceQQGroupID.value',
    'sourceQQGroupID: sourceQQGroupID.value',
    "sourceQQGroupID.value = ''",
    "if (key === 'sourceQQGroupID')",
    'label="筛选来源QQ群"',
    'class="customer-source-qq-cell"',
    'title="来源QQ群"',
    "emit('go', 'task', { SourceQQGroupID: id })",
    "'查看来源QQ群 ' + row.email",
    "'按QQ群 ' + source.id + ' 发信'",
  ])
    assert.ok(source.includes(content), content)
  assert.ok(!source.includes('CustomerIDs: source'))
})

test('task source filter participates in preview/create/dirty reset/navigation and the frozen display', () => {
  const source = readFileSync(new URL('./Tasks.vue', import.meta.url), 'utf8')
  assert.equal((source.match(/SourceQQGroupID: taskSourceQQGroup\(form\)/g) || []).length, 2)
  for (const content of [
    "form.TargetMode === 'sourceQQ' && !validSourceQQGroupID(form.SourceQQGroupID)",
    'SourceQQGroupID: sourceID',
    'JSON.stringify([form,',
    '...audienceRequest(nextPage, ids)',
    'props.params?.SourceQQGroupID',
    'label="目标来源QQ群"',
    '冻结来源QQ群',
    'class="task-frozen-source-qq"',
    'class="task-source-qq"',
    'SourceQQGroups: sourceGroups.value',
  ])
    assert.ok(source.includes(content), content)
})

test('compact responsive grade cells reserve all three digits without ellipsis', () => {
  const css = readFileSync(new URL('./customers.css', import.meta.url), 'utf8')
  assert.match(css, /grid-template-columns: 22px minmax\(0, 1fr\) 7ch 8ch/)
  assert.match(
    css,
    /\.customer-qq-level > strong\s*\{[^}]*flex: 0 0 auto;[^}]*min-width: 3ch;[^}]*overflow: visible;[^}]*text-overflow: clip;/,
  )
})
