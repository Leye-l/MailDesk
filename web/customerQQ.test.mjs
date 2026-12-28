import test from 'node:test'
import assert from 'node:assert/strict'
import {
  customerQQProfile,
  customerDisplayName,
  customerAttemptCount,
  customerDeleteRows,
  qqCustomerGroup,
  qqCustomerSaveReceipt,
} from './customerQQ.js'

test('compact customer attempts use actual counts and never fabricate missing data as zero', () => {
  for (const attempts of [0, 1, 12345])
    assert.equal(customerAttemptCount({ delivery: { attempts, accepted: 999 } }), String(attempts))
  for (const attempts of [
    null,
    undefined,
    '',
    '0',
    '12345',
    -1,
    1.5,
    NaN,
    Infinity,
    Number.MAX_SAFE_INTEGER + 1,
  ])
    assert.equal(customerAttemptCount({ delivery: { attempts } }), '—')
  assert.equal(customerAttemptCount({ delivery: { accepted: 8 } }), '—')
  assert.equal(customerAttemptCount({}), '—')
  assert.equal(customerAttemptCount(null), '—')
})

test('single and batch customer deletion whitelist only identity and exact revision', () => {
  const row = {
    id: 17,
    updated: '2026-12-20T08:00:00.123456789Z',
    email: '10001@qq.com',
    name: '客户姓名',
    delivery: { accepted: 2 },
    qqProfile: { qq: '10001' },
    qqView: { nickname: '仅供页面展示' },
    futurePresentationField: true,
  }
  const single = customerDeleteRows([row])
  assert.deepEqual(single, [{ id: 17, updated: row.updated }])
  assert.deepEqual(Object.keys(single[0]), ['id', 'updated'])
  assert.notEqual(single[0], row)
  assert.equal(row.qqView.nickname, '仅供页面展示')
  assert.deepEqual(customerDeleteRows([row, { id: 18, updated: 'revision-18', provider: 'qq' }]), [
    { id: 17, updated: row.updated },
    { id: 18, updated: 'revision-18' },
  ])
  assert.deepEqual(customerDeleteRows([]), [])
})

test('QQ provenance is not fabricated from an email or numeric identifier', () => {
  assert.equal(customerQQProfile({ email: '10001@qq.com' }), null)
  assert.equal(customerQQProfile({ qqProfile: { qq: 10001 } }), null)
  assert.equal(customerQQProfile({ qqProfile: { qq: '0' } }), null)
  assert.equal(customerQQProfile({ qqProfile: { qq: '1e10' } }), null)
})

test('QQ level zero stays known while missing and malformed levels stay unknown', () => {
  const row = { qqProfile: { qq: '10001', qqLevel: 0 } }
  assert.equal(customerQQProfile(row).qqLevel, 0)
  for (const qqLevel of [null, undefined, '16', -1, 1.5])
    assert.equal(customerQQProfile({ qqProfile: { qq: '10001', qqLevel } }).qqLevel, null)
})

test('customer names remain separate from QQ nickname, card and candidate address', () => {
  const row = {
    email: '10001@QQ.COM',
    name: '手工姓名',
    qqProfile: { qq: '10001', nickname: 'QQ昵称', card: '群名片', levelSource: 'cache' },
  }
  assert.equal(customerDisplayName(row), '手工姓名')
  assert.equal(customerDisplayName({ ...row, name: '' }), 'QQ昵称')
  assert.equal(customerQQProfile(row).nickname, 'QQ昵称')
  assert.equal(customerQQProfile(row).card, '群名片')
  assert.equal(customerQQProfile(row).levelSource, '使用缓存')
  assert.equal(customerQQProfile(row).candidateEmail, true)
  assert.equal(customerQQProfile({ ...row, email: 'edited@example.org' }).candidateEmail, false)
})

test('large QQ and source group identifiers keep their exact string values', () => {
  const qq = '9007199254740993'
  const result = customerQQProfile({
    qqProfile: {
      qq,
      groups: [
        { id: qq, name: '研发群', role: 'admin' },
        { id: 2, name: 'invalid' },
      ],
      levelCheckedAt: '2026-12-20T08:00:00Z',
      lastSeen: '2026-12-20T08:01:00Z',
    },
  })
  assert.equal(result.qq, qq)
  assert.deepEqual(result.groups, [{ id: qq, name: '研发群', role: '管理员' }])
  assert.equal(result.levelCheckedAt, '2026-12-20T08:00:00Z')
  assert.equal(result.lastSeen, '2026-12-20T08:01:00Z')
})

test('automatic customer group defaults explicitly and validates before starting', () => {
  assert.equal(qqCustomerGroup(''), 'QQ群成员')
  assert.equal(qqCustomerGroup('  项目客户  '), '项目客户')
  assert.throws(() => qqCustomerGroup('客'.repeat(25)), /24/)
  assert.equal(qqCustomerGroup('客'.repeat(24)), '客'.repeat(24))
  assert.equal(qqCustomerGroup('😀'.repeat(20)), '😀'.repeat(20))
  assert.throws(() => qqCustomerGroup('😀'.repeat(24)), /80 字节/)
})

test('saved receipt needs real complete counts and does not invent a successful write', () => {
  const receipt = { batchID: 'batch-1', added: 2, updated: 3, total: 5, savedAt: '2026-12-20T08:00:00Z' }
  assert.deepEqual(qqCustomerSaveReceipt(receipt), receipt)
  assert.equal(qqCustomerSaveReceipt(null), null)
  assert.equal(qqCustomerSaveReceipt({ ...receipt, batchID: '' }), null)
  assert.equal(qqCustomerSaveReceipt({ ...receipt, total: 99 }), null)
  assert.equal(qqCustomerSaveReceipt({ ...receipt, added: '2' }), null)
  assert.equal(qqCustomerSaveReceipt({ ...receipt, savedAt: '' }), null)
  assert.equal(qqCustomerSaveReceipt({ ...receipt, added: 0, updated: 0, total: 0 }).total, 0)
})
