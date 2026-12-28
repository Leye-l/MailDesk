import test from 'node:test'
import assert from 'node:assert/strict'
import {
  taskCounts,
  taskFormIssue,
  taskStateNames,
  taskDeliveryNames,
  taskAudiencePlan,
  taskRuleSummary,
  validProbeEmail,
  defaultTaskPacing,
  taskPacingIssue,
  taskPacingLabel,
  taskPacingShortLabel,
  taskEstimatedDuration,
  normalizeDelayMs,
} from './taskFormat.js'

test('task progress includes final failures and unknown without inventing success', () => {
  assert.deepEqual(taskCounts({ total: 10, accepted: 2, rejected: 1, unknown: 1 }), {
    total: 10,
    failed: 1,
    done: 4,
    percent: 40,
  })
  assert.equal(taskCounts({ total: 0 }).percent, 0)
  assert.equal(taskCounts({ total: 1, accepted: 2 }).percent, 100)
})

test('task form enforces sender concurrency and explicit targets', () => {
  const valid = {
    Name: '通知任务',
    SenderIDs: [1, 2],
    TemplateID: 1,
    Concurrency: 2,
    Goal: 0,
    TargetMode: 'all',
  }
  assert.equal(taskFormIssue(valid), '')
  assert.match(taskFormIssue({ ...valid, Concurrency: 3 }), /不能超过/)
  assert.match(taskFormIssue({ ...valid, Concurrency: 1.5 }), /整数/)
  assert.match(taskFormIssue({ ...valid, Goal: -1 }), /目标数量/)
  assert.match(taskFormIssue({ ...valid, TargetMode: 'selected', CustomerIDs: [] }), /目标客户/)
  assert.match(taskFormIssue({ ...valid, TargetMode: 'group', CustomerGroup: '' }), /分组/)
  assert.equal(taskFormIssue({ ...valid, TargetMode: 'selected', CustomerIDs: [8] }), '')
})

test('all persisted states have explicit readable labels', () => {
  for (const state of [
    'draft',
    'running',
    'pausing',
    'paused',
    'cancelling',
    'cancelled',
    'completed',
    'interrupted',
  ])
    assert.ok(taskStateNames[state])
  for (const state of ['pending', 'sending', 'accepted', 'rejected', 'unauthorized', 'throttled', 'unknown'])
    assert.ok(taskDeliveryNames[state])
})

test('automatic sender pool replaces explicit IDs without weakening concurrency bounds', () => {
  const valid = {
    Name: '规则任务',
    UseAllAvailableSenders: true,
    EligibleSenderCount: 3,
    TemplateID: 1,
    Concurrency: 2,
    Goal: 0,
    TargetMode: 'all',
    LevelOrder: 'level_desc',
    SentPolicy: 'unsent',
    EligibleCustomerCount: 12,
  }
  assert.equal(taskFormIssue(valid), '')
  assert.match(taskFormIssue({ ...valid, EligibleSenderCount: 0 }), /没有可用/)
  assert.match(taskFormIssue({ ...valid, EligibleSenderCount: undefined }), /尚未核对/)
  assert.equal(taskFormIssue({ ...valid, EligibleSenderCount: 501 }), '')
  assert.match(taskFormIssue({ ...valid, EligibleSenderCount: 10001 }), /最多使用 10000/)
  assert.match(taskFormIssue({ ...valid, Concurrency: 4 }), /不能超过可用/)
  assert.equal(taskFormIssue({ ...valid, Concurrency: 80, EligibleSenderCount: 100 }), '')
  assert.match(taskFormIssue({ ...valid, Concurrency: 101, EligibleSenderCount: 200 }), /1–100/)
  assert.match(taskFormIssue({ ...valid, LevelOrder: 'random' }), /等级顺序/)
  assert.match(taskFormIssue({ ...valid, SentPolicy: 'retry-all' }), /已发送/)
  assert.match(taskFormIssue({ ...valid, EligibleCustomerCount: 21348 }), /10000/)
  assert.equal(taskFormIssue({ ...valid, EligibleCustomerCount: 21348, Goal: 10000 }), '')
  assert.match(
    taskFormIssue({
      ...valid,
      TargetMode: 'selected',
      CustomerIDs: Array.from({ length: 10001 }, (_, i) => i + 1),
    }),
    /手动选择最多/,
  )
})

test('audience cap is applied after eligibility without silently hiding oversized full selection', () => {
  assert.deepEqual(taskAudiencePlan(0, 15), { planned: 15, issue: '' })
  assert.deepEqual(taskAudiencePlan(5, 15), { planned: 5, issue: '' })
  assert.deepEqual(taskAudiencePlan(50, 15), { planned: 15, issue: '' })
  assert.match(taskAudiencePlan(0, 21348).issue, /填写 1–10000/)
  assert.equal(taskAudiencePlan(0, 21348).planned, 21348)
  assert.match(taskAudiencePlan(0, null).issue, /尚未核对/)
  assert.match(taskAudiencePlan(0, 0).issue, /没有可加入/)
  assert.match(taskAudiencePlan(-1, 20).issue, /整数/)
})

test('frozen rule labels do not invent the new defaults for legacy task snapshots', () => {
  assert.equal(taskRuleSummary({ levelOrder: 'level_asc', sentPolicy: 'include' }).levelOrder, '等级从低到高')
  assert.match(taskRuleSummary({ levelOrder: 'level_desc', sentPolicy: 'unsent' }).sentPolicy, /不重复/)
  assert.match(taskRuleSummary(null).sentPolicy, /旧任务未记录/)
  assert.match(taskRuleSummary({}).levelOrder, /旧任务未记录/)
})

test('probe email is optional, validates format, and respects 10000 total cap', () => {
  assert.equal(validProbeEmail(''), true)
  assert.equal(validProbeEmail('   '), true)
  assert.equal(validProbeEmail('check@example.com'), true)
  assert.equal(validProbeEmail('  check+1@sub.example.org  '), true)
  assert.equal(validProbeEmail('bad-email'), false)
  assert.equal(validProbeEmail('a@example.com,b@example.com'), false)
  assert.equal(validProbeEmail('{{user}}@example.com'), false)
  assert.equal(validProbeEmail('a----b@example.com'), false)

  const valid = {
    Name: '检测任务',
    UseAllAvailableSenders: true,
    EligibleSenderCount: 3,
    TemplateID: 1,
    Concurrency: 2,
    Goal: 0,
    TargetMode: 'all',
    LevelOrder: 'level_desc',
    SentPolicy: 'unsent',
    EligibleCustomerCount: 50,
    ProbeEmail: 'check@example.com',
  }
  assert.equal(taskFormIssue(valid), '')
  assert.match(taskFormIssue({ ...valid, ProbeEmail: 'not-valid' }), /检测邮箱格式不正确/)
  assert.match(
    taskFormIssue({ ...valid, EligibleCustomerCount: 10000, Goal: 10000 }),
    /不超过 9999/,
  )
  assert.equal(taskFormIssue({ ...valid, EligibleCustomerCount: 10000, Goal: 9999 }), '')
})

test('random template pool mode replaces single TemplateID requirement cleanly', () => {
  const base = {
    Name: '随机池任务',
    UseAllAvailableSenders: true,
    EligibleSenderCount: 5,
    RandomTemplateMode: true,
    RandomUseAllReady: true,
    ReadyRandomTemplateCount: 3,
    TemplateID: 0,
    TemplateIDs: [],
    Concurrency: 2,
    Goal: 0,
    TargetMode: 'all',
  }
  assert.equal(taskFormIssue(base), '')
  assert.match(taskFormIssue({ ...base, ReadyRandomTemplateCount: 0 }), /随机模板池/)
  assert.equal(taskFormIssue({ ...base, RandomUseAllReady: false, TemplateIDs: [1, 2] }), '')
  assert.match(taskFormIssue({ ...base, RandomUseAllReady: false, TemplateIDs: [] }), /随机模板池/)
})

test('task pacing validates bounds and formats slow-rate labels clearly', () => {
  assert.equal(normalizeDelayMs(2.5), 2500)
  assert.equal(normalizeDelayMs(''), 0)
  assert.equal(taskPacingIssue(0, 0), '')
  assert.equal(taskPacingIssue(2, 5), '')
  assert.equal(taskPacingIssue(1.5, 1.5), '')
  assert.match(taskPacingIssue(-1, 3), /0–60/)
  assert.match(taskPacingIssue(0, 61), /0–60/)
  assert.match(taskPacingIssue(5, 2), /不能小于/)

  assert.equal(taskPacingLabel(0, 0), '无间隔（连续提交）')
  assert.equal(taskPacingLabel(defaultTaskPacing.minSec * 1000, defaultTaskPacing.maxSec * 1000), '每封随机 4–8 秒（约 10 封/分钟）')
  assert.equal(taskPacingLabel(2000, 5000), '每封随机 2–5 秒（约 17 封/分钟）')
  assert.equal(taskPacingLabel(1500, 1500), '每封固定 1.5 秒（约 40 封/分钟）')
  assert.equal(taskPacingShortLabel(0, 0), '')
  assert.equal(taskPacingShortLabel(2000, 5000), '间隔 2–5 秒')
  assert.equal(taskEstimatedDuration(4001, 2000, 5000), '约 3 小时 53 分钟')
  assert.equal(taskEstimatedDuration(1, 2000, 5000), '')

  const valid = {
    Name: '慢速任务',
    UseAllAvailableSenders: true,
    EligibleSenderCount: 5,
    TemplateID: 1,
    Concurrency: 1,
    Goal: 0,
    TargetMode: 'all',
    DelayMinSec: 2,
    DelayMaxSec: 5,
  }
  assert.equal(taskFormIssue(valid), '')
  assert.match(taskFormIssue({ ...valid, DelayMinSec: 6, DelayMaxSec: 3 }), /不能小于/)
})
