import test from 'node:test'
import assert from 'node:assert/strict'
import {
  deliveryBadge,
  deliveryStats,
  deliveryBreakdown,
  customerDeliveryFilters,
} from './customerDelivery.js'
import { mailProviders, mailboxSuffixes, providerLabel } from './mailProviders.js'

test('missing metrics are not invented as sent', () => {
  assert.deepEqual(deliveryBadge({}), { text: '无发送记录', tone: 'none' })
  assert.equal(deliveryStats(null).attempts, 0)
  assert.match(deliveryBreakdown({}), /当前本机/)
})

test('accepted history remains distinct from latest failure or unknown', () => {
  const row = { delivery: { attempts: 4, accepted: 2, failed: 1, unknown: 1, lastState: 'rejected' } }
  assert.equal(deliveryBadge(row).text, '已接受 2 次')
  assert.equal(deliveryStats(row).lastState, 'rejected')
  assert.match(deliveryBreakdown(row), /共提交 4 次/)
  assert.match(deliveryBreakdown(row), /待核对 1/)
})

test('pending work is not accepted or attempted; uncertainty is not success', () => {
  assert.deepEqual(deliveryBadge({ delivery: { queued: 2 } }), { text: '任务待发送', tone: 'queued' })
  assert.deepEqual(deliveryBadge({ delivery: { attempts: 1, unknown: 1 } }), {
    text: '已提交 1 次',
    tone: 'unknown',
  })
  assert.equal(deliveryBadge({ delivery: { attempts: 1, failed: 1 } }).tone, 'failed')
  assert.equal(deliveryBadge({ delivery: { sending: 1 } }).text, '正在提交')
  assert.equal(
    customerDeliveryFilters.some((item) => item.value === 'queued'),
    true,
  )
})

test('common mailbox filters and suffixes stay independent of groups', () => {
  assert.equal(providerLabel('qq'), 'QQ 邮箱')
  assert.match(providerLabel('gmail'), /Gmail/)
  assert.equal(providerLabel('unknown'), '其他 / 企业邮箱')
  const domains = mailboxSuffixes.map((item) => item.domain)
  for (const domain of [
    'qq.com',
    'gmail.com',
    'googlemail.com',
    'foxmail.com',
    'hotmail.com',
    'live.com',
    'yeah.net',
    'icloud.com',
    'yahoo.com',
    'sina.cn',
    'sohu.com',
    'aliyun.com',
    '139.com',
    '189.cn',
  ])
    assert.ok(domains.includes(domain), domain)
  assert.equal(new Set(domains).size, domains.length)
  assert.equal(new Set(mailProviders.map((item) => item.value)).size, mailProviders.length)
})
