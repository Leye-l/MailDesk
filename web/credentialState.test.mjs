import test from 'node:test'
import assert from 'node:assert/strict'
import {
  renewableLogin,
  loginNeedsAction,
  loginStateLabel,
  renewalLabel,
  retentionLabel,
  accountTokenLabel,
  accountConnectionLabel,
  accountStorageLabel,
  accountPageSummary,
  accountSelection,
  formatAccountCount,
} from './credentialState.js'

test('access token expiry is not mistaken for renewable login expiry', () => {
  const session = { state: 'expired', mode: 'refresh', renewable: true, autoRenew: true, persisted: true }
  assert.equal(loginNeedsAction(session), false)
  assert.match(loginStateLabel(session), /访问令牌到期.*可续期/)
  assert.match(accountTokenLabel(session), /本机已保存.*可续期/)
  assert.match(renewalLabel(session), /自动续期/)
})

test('account rows keep connection, storage and historical checks independent', () => {
  const info = { mode: 'refresh', state: 'remembered', renewable: true, autoRenew: true, persisted: false }
  assert.equal(accountConnectionLabel(info), '自动续期')
  assert.equal(accountStorageLabel(info), '仅本次运行')
  assert.equal(accountConnectionLabel({ ...info, persisted: true }), '自动续期')
  assert.equal(accountStorageLabel({ ...info, persisted: true }), '本机加密保存')
  assert.equal(
    accountConnectionLabel({ mode: 'smtp', state: 'remembered', persisted: true }),
    'SMTP · 已保存',
  )
  assert.equal(accountStorageLabel(undefined), '未保留登录')
})

test('account summaries use the visible page only and count no missing sessions as renewable', () => {
  const rows = [1, 2, 3, 4].map((ID) => ({ ID }))
  const sessions = {
    1: { mode: 'refresh', state: 'expired', renewable: true, persisted: true },
    2: { mode: 'smtp', state: 'reauth', persisted: true },
    3: { mode: 'access', state: 'expired', persisted: false },
    99: { mode: 'refresh', state: 'remembered', renewable: true, persisted: true },
  }
  assert.deepEqual(accountPageSummary(rows, sessions, { 1: 'historical-check', 99: 'off-page' }), {
    visible: 4,
    stored: 2,
    renewable: 1,
    attention: 3,
    checked: 1,
  })
  assert.deepEqual(accountPageSummary(), { visible: 0, stored: 0, renewable: 0, attention: 0, checked: 0 })
})

test('current-page selection is partial even with stale IDs and ignores duplicate selections', () => {
  const rows = [{ ID: 1 }, { ID: 2 }]
  assert.deepEqual(accountSelection(rows, [1, 1, 99]), {
    rows: [rows[0]],
    count: 1,
    all: false,
    partial: true,
  })
  assert.equal(accountSelection(rows, [1, 2, 99]).all, true)
  assert.equal(accountSelection([], [1]).all, false)
  assert.equal(accountSelection(rows, []).partial, false)
})

test('summary counts handle large real counts, zero and missing values without NaN', () => {
  assert.equal(formatAccountCount(1284), '1,284')
  assert.equal(formatAccountCount(0), '0')
  for (const value of [undefined, NaN, Infinity, -1]) assert.equal(formatAccountCount(value), '0')
})

test('only access token requires new authorization after expiry', () => {
  const session = { state: 'expired', mode: 'access', renewable: false }
  assert.equal(renewableLogin(session), false)
  assert.equal(loginNeedsAction(session), true)
  assert.match(loginStateLabel(session), /需重新授权/)
  assert.match(renewalLabel(session), /没有可用刷新授权/)
})

test('reauth is terminal until user reconnects, transient is not', () => {
  const session = { mode: 'msal', state: 'remembered', renewable: true, autoRenew: true }
  assert.equal(loginNeedsAction({ ...session, renewState: 'reauth' }), true)
  assert.match(renewalLabel({ ...session, renewState: 'reauth' }), /续期已停止/)
  assert.equal(loginNeedsAction({ ...session, transient: true }), false)
  assert.match(loginStateLabel({ ...session, transient: true }), /暂时/)
})

test('renewal and persistence are independent and SMTP is not OAuth', () => {
  const session = { mode: 'refresh', state: 'remembered', renewable: true, autoRenew: true, persisted: false }
  assert.match(accountTokenLabel(session), /仅本次.*自动续期/)
  assert.match(retentionLabel(session), /退出后需重新连接/)
  assert.match(retentionLabel({ ...session, persisted: true }), /重启可恢复/)
  assert.equal(renewableLogin({ mode: 'smtp', renewable: true }), false)
  assert.match(renewalLabel({ ...session, mode: 'smtp' }), /撤销或失效/)
  assert.equal(accountTokenLabel(null), '未连接授权')
})
