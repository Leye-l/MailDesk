import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import {
  qqRosterActive,
  qqGroupSelection,
  filterQQGroups,
  qqGroupFetchCounts,
  qqUnfetchedGroupIDs,
  qqPreviewFingerprint,
  qqCustomerPreviewValid,
  qqDownload,
  qqCount,
  qqRestoredState,
  qqMinimumLevel,
  qqLevelLabel,
  qqProgress,
  qqFrozenLevel,
  qqJobGroupSelection,
  qqPreserveDraft,
  qqLevelWorkers,
  qqLevelWorkerLimits,
  qqLevelStateLabel,
  qqLevelSourceLabel,
  qqPreviewAvailable,
  qqPreviewRevision,
  qqRefilterReason,
} from './qqMembers.js'

test('only active pull states need polling and cancellation', () => {
  for (const value of ['queued', 'running', 'cancelling']) assert.equal(qqRosterActive(value), true)
  for (const value of ['completed', 'failed', 'cancelled', '', undefined])
    assert.equal(qqRosterActive(value), false)
})

test('F5 restores only the current public connection and matching active or complete job', () => {
  const data = {
    connected: true,
    connectionID: 'c1',
    identity: { userID: '10001', nickname: 'Test' },
    groups: [],
    job: { connectionID: 'c1', jobID: 'j1', state: 'running' },
    token: 'must-not-copy',
  }
  const restored = qqRestoredState(data)
  assert.equal(restored.connection.connectionID, 'c1')
  assert.equal(restored.job.jobID, 'j1')
  assert.equal(Object.hasOwn(restored.connection, 'token'), false)
  assert.equal(qqRosterActive(restored.job.state), true)
  assert.equal(
    qqRestoredState({ ...data, job: { ...data.job, state: 'completed', snapshotKey: 's1' } }).job.snapshotKey,
    's1',
  )
  assert.equal(qqRestoredState({ connected: false }), null)
  assert.throws(() => qqRestoredState({ ...data, job: { ...data.job, connectionID: 'old' } }))
  assert.throws(() => qqRestoredState({ connected: true, connectionID: 'c1', groups: [] }))
})

test('group selection describes the visible search without clearing hidden choices', () => {
  const groups = [
    { id: '100001', name: '开发与产品协作群' },
    { id: '100002', name: 'Support' },
  ]
  assert.deepEqual(qqGroupSelection(['100001', 'stale'], groups), { count: 1, all: false, partial: true })
  assert.deepEqual(qqGroupSelection(['100001', '100002'], groups), { count: 2, all: true, partial: false })
  assert.equal(qqGroupSelection(['stale'], []).all, false)
  assert.equal(filterQQGroups(groups, ' SUPP ')[0].id, '100002')
  assert.equal(filterQQGroups(groups, '100001')[0].name, '开发与产品协作群')
})

test('customer import preview binds exact snapshot, group and explicit candidate acceptance', () => {
  const original = qqPreviewFingerprint('snap-1', ' 客户组 ', true)
  assert.equal(original, qqPreviewFingerprint('snap-1', '客户组', true))
  assert.notEqual(original, qqPreviewFingerprint('snap-2', '客户组', true))
  assert.notEqual(original, qqPreviewFingerprint('snap-1', '另一组', true))
  assert.notEqual(original, qqPreviewFingerprint('snap-1', '客户组', false))
  assert.notEqual(original, qqPreviewFingerprint('snap-1', '客户组', 'true'))
})

test('download replies must be bounded-format text and filenames are inert', () => {
  const result = qqDownload({
    filename: '../qq:members.csv',
    mime: 'text/csv; charset=utf-8',
    content: 'qq,name\n10001,Test',
  })
  assert.equal(result.filename, '.._qq_members.csv')
  assert.equal(result.content, 'qq,name\n10001,Test')
  assert.throws(() => qqDownload({ filename: 'x.html', mime: 'text/html', content: '<script>bad</script>' }))
  assert.throws(() => qqDownload({ filename: 'x.csv', mime: 'text/csv', content: {} }))
})

test('QQ customer import blocks any invalid row and needs a current server preview key', () => {
  const preview = { added: 2, invalid: [], previewKey: 'key-1' }
  assert.equal(qqCustomerPreviewValid(preview, 'scope', 'scope', true), true)
  assert.equal(
    qqCustomerPreviewValid({ ...preview, invalid: [{ line: 2, reason: 'invalid' }] }, 'scope', 'scope', true),
    false,
  )
  assert.equal(qqCustomerPreviewValid(preview, 'old', 'new', true), false)
  assert.equal(qqCustomerPreviewValid(preview, 'scope', 'scope', false), false)
  assert.equal(qqCustomerPreviewValid({ ...preview, previewKey: '' }, 'scope', 'scope', true), false)
  assert.equal(qqCustomerPreviewValid({ ...preview, invalid: undefined }, 'scope', 'scope', true), false)
})

test('roster counters show finite non-negative localized integers', () => {
  assert.equal(qqCount(1284), '1,284')
  for (const value of [undefined, NaN, -2, Infinity]) assert.equal(qqCount(value), '0')
})

test('QQ minimum level is explicit, bounded integer and disabling sends zero', () => {
  assert.equal(qqMinimumLevel(true, 16), 16)
  assert.equal(qqMinimumLevel(true, '999'), 999)
  assert.equal(qqMinimumLevel(true, '1'), 1)
  for (const value of [0, -1, 1.5, 1000, '', ' ', '1e2', NaN, Infinity, null, true])
    assert.throws(() => qqMinimumLevel(true, value))
  assert.equal(qqMinimumLevel(false, ''), 0)
  assert.equal(qqMinimumLevel(false, 16), 0)
})

test('QQ account level zero remains known and old snapshots are not shown as level zero', () => {
  assert.equal(qqLevelLabel(0), 'QQ账号等级 0')
  assert.equal(qqLevelLabel(16), 'QQ账号等级 16')
  for (const value of [undefined, null, '', '16', NaN, -1])
    assert.equal(qqLevelLabel(value), 'QQ账号等级未核对')
})

test('group collection and per-account level checks have independent progress', () => {
  assert.equal(qqProgress(2, 2), 100)
  assert.equal(qqProgress(3, 10), 30)
  assert.equal(qqProgress(0, 0), 0)
  assert.equal(qqProgress(20, 10), 100)
  assert.equal(qqProgress(undefined, 10), 0)
})

test('frozen options distinguish disabled, unknown legacy and actual minimum threshold', () => {
  assert.equal(qqFrozenLevel({ minimumQQLevel: 0 }), 0)
  assert.equal(qqFrozenLevel({ minimumQQLevel: 16 }), 16)
  for (const value of [undefined, {}, { minimumQQLevel: '16' }, { minimumQQLevel: 1000 }])
    assert.equal(qqFrozenLevel(value), null)
  const groups = [{ groupID: '100001' }, { groupID: '100002' }]
  assert.deepEqual(
    qqJobGroupSelection(
      { options: { groupIDs: ['100002', 'missing', '100002'], minimumQQLevel: 16 } },
      groups,
    ),
    ['100002'],
  )
  assert.deepEqual(qqJobGroupSelection({ groupIDs: ['100001'], options: { groupIDs: ['100002'] } }, groups), [
    '100001',
  ])
})

test('only the same in-memory connection and job preserve edits for the next run', () => {
  const restored = {
    connection: { connectionID: 'c1' },
    job: { jobID: 'j1', options: { minimumQQLevel: 16 } },
  }
  assert.equal(qqPreserveDraft('c1', 'j1', restored), true)
  assert.equal(qqPreserveDraft('', undefined, restored), false)
  assert.equal(qqPreserveDraft('c1', 'old-job', restored), false)
  assert.equal(qqPreserveDraft('other-account', 'j1', restored), false)
  assert.equal(qqPreserveDraft('c1', 'j1', null), false)
})

test('level query concurrency accepts every decimal integer from one to the explicit software cap', () => {
  assert.deepEqual(qqLevelWorkerLimits, { min: 1, max: 32, default: 2 })
  assert.equal(Object.isFrozen(qqLevelWorkerLimits), true)
  for (let workers = 1; workers <= 32; workers++) {
    assert.equal(qqLevelWorkers(workers), workers)
    assert.equal(qqLevelWorkers(String(workers)), workers)
  }
  assert.equal(qqLevelWorkers('0001'), 1)
  assert.equal(qqLevelWorkers('00032'), 32)
})

test('manual level concurrency never coerces empty text booleans floats exponents or nondecimal input', () => {
  for (const workers of [
    0,
    -1,
    33,
    500,
    2.5,
    NaN,
    Infinity,
    -Infinity,
    '',
    ' ',
    '\n',
    '\t',
    ' 2',
    '2 ',
    '0',
    '33',
    '2.0',
    '2.5',
    '1e1',
    '2E0',
    '0x10',
    '0b10',
    '+2',
    '-2',
    '２',
    '٢',
    null,
    undefined,
    true,
    false,
    [],
    [2],
    {},
    2n,
  ])
    assert.throws(() => qqLevelWorkers(workers), /等级查询并发数应为 1 到 32 的整数/)
  const hostile = {
    valueOf() {
      throw Error('must not coerce objects')
    },
  }
  assert.throws(() => qqLevelWorkers(hostile), /等级查询并发数应为 1 到 32 的整数/)
})

test('QQGroups UI disables level filtering and always sends MinimumQQLevel 0', () => {
  const source = readFileSync(new URL('./QQGroups.vue', import.meta.url), 'utf8')
  assert.ok(!source.includes('过滤低等级QQ账号'))
  assert.ok(!source.includes('最低QQ账号等级'))
  assert.ok(!source.includes('等级查询并发数'))
  assert.ok(!source.includes('强制重新核对等级'))
  assert.ok(!source.includes('按当前门槛重新筛选'))
  assert.match(source, /MinimumQQLevel:\s*0/)
  assert.match(source, /ForceLevelRefresh:\s*false/)
})

test('running preview requires every selected group to finish before publishing candidates', () => {
  const job = {
    connectionID: 'c1',
    jobID: 'j1',
    state: 'running',
    totalGroups: 2,
    completedGroups: 1,
    options: { minimumQQLevel: 16 },
    levelChecked: 0,
  }
  assert.equal(qqPreviewAvailable(job), false)
  assert.equal(qqPreviewAvailable({ ...job, completedGroups: 2 }), true)
  assert.equal(qqPreviewAvailable({ ...job, completedGroups: 2, state: 'completed' }), false)
  assert.equal(qqPreviewAvailable({ ...job, completedGroups: 2, state: 'cancelled' }), false)
  assert.equal(qqPreviewAvailable({ ...job, completedGroups: 2, options: { minimumQQLevel: 0 } }), false)
  assert.notEqual(qqPreviewRevision(job), qqPreviewRevision({ ...job, levelChecked: 1 }))
  assert.equal(qqPreviewRevision(job), qqPreviewRevision({ ...job, updated: 'timestamp-only' }))
})

test('pending and cached rows have distinct truthful labels', () => {
  assert.match(qqLevelStateLabel('pending'), /待核对.*不代表通过/)
  assert.match(qqLevelStateLabel('below'), /低于/)
  assert.match(qqLevelStateLabel('unknown'), /未知.*排除/)
  assert.equal(qqLevelSourceLabel('cache'), '使用缓存')
  assert.equal(qqLevelSourceLabel('fresh'), '本次查询')
  assert.equal(qqLevelSourceLabel(''), '无等级查询记录')
})

test('local refilter relies on evaluated coverage, not just the current minimum', () => {
  assert.equal(qqRefilterReason({ minimumQQLevel: 16 }, 20, true), '')
  assert.equal(qqRefilterReason({ minimumQQLevel: 0 }, 20, true), '')
  assert.match(qqRefilterReason({ minimumQQLevel: 0 }, 20, false), /重新提取/)
  assert.equal(qqRefilterReason({ minimumQQLevel: 0 }, 0, false), '')
  assert.equal(qqRefilterReason({ minimumQQLevel: 16 }, 20, undefined), '')
  assert.match(qqRefilterReason(undefined, 16, false), /未保存完整/)
})

test('fetched and unfetched QQ groups are separated, counted, and prioritized with new groups first', () => {
  const groups = [
    { groupID: '1001', name: '已拉旧群A', fetched: true, savedCount: 120 },
    { groupID: '1002', name: '新加群B', fetched: false },
    { groupID: '1003', name: '已拉旧群C', fetched: true, savedCount: 80 },
    { groupID: '1004', name: '新加群D' },
  ]
  assert.deepEqual(qqGroupFetchCounts(groups), { total: 4, unfetched: 2, fetched: 2 })
  assert.deepEqual(qqUnfetchedGroupIDs(groups), ['1002', '1004'])
  assert.deepEqual(
    filterQQGroups(groups, '', 'all').map((g) => g.groupID),
    ['1002', '1004', '1001', '1003'],
  )
  assert.deepEqual(
    filterQQGroups(groups, '', 'unfetched').map((g) => g.groupID),
    ['1002', '1004'],
  )
  assert.deepEqual(
    filterQQGroups(groups, '', 'fetched').map((g) => g.groupID),
    ['1001', '1003'],
  )
  assert.deepEqual(
    filterQQGroups(groups, '旧群', 'unfetched').map((g) => g.groupID),
    [],
  )
  assert.deepEqual(
    filterQQGroups(groups, '旧群', 'fetched').map((g) => g.groupID),
    ['1001', '1003'],
  )
})
