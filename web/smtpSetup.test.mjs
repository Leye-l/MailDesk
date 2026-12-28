import test from 'node:test'
import assert from 'node:assert/strict'
import { smtpProviderForAddress, smtpGuide, smtpSetupStatus } from './smtpSetup.js'

test('SMTP detection recognizes common aliases without changing custom domains', () => {
  assert.equal(smtpProviderForAddress(' User@QQ.COM '), 'qq')
  assert.equal(smtpProviderForAddress('user@foxmail.com'), 'qq')
  assert.equal(smtpProviderForAddress('user@googlemail.com'), 'gmail')
  assert.equal(smtpProviderForAddress('user@163.com'), '163')
  assert.equal(smtpProviderForAddress('user@outlook.com'), 'microsoft')
  assert.equal(smtpProviderForAddress('user@gmail.com.evil.example'), 'custom')
  assert.equal(smtpProviderForAddress('user@company.example'), 'custom')
})

test('SMTP saved settings are not reported as enabled or ready', () => {
  assert.match(smtpSetupStatus({ status: 'configured' }), /尚未实时核对/)
  assert.match(smtpSetupStatus({ status: 'ready' }), /本次.*认证通过/)
  assert.match(smtpSetupStatus({ status: 'provider_action_required' }), /服务商开通步骤/)
  assert.match(smtpSetupStatus({ status: 'not_required' }), /无需 SMTP/)
})

test('provider guides are fixed official URLs and do not consume arbitrary server links', () => {
  const allowed = [
    'mail.qq.com',
    'service.mail.qq.com',
    'myaccount.google.com',
    'support.google.com',
    'mail.163.com',
    'mail.126.com',
    'help.mail.163.com',
    'admin.microsoft.com',
    'learn.microsoft.com',
    'outlook.live.com',
    'support.microsoft.com',
  ]
  for (const provider of ['qq', 'gmail', '163', '126', 'microsoft', 'custom']) {
    const guide = smtpGuide(provider)
    assert.equal(guide.steps.length >= 3, true)
    for (const value of [guide.url, guide.help].filter(Boolean)) {
      const url = new URL(value)
      assert.equal(url.protocol, 'https:')
      assert.equal(allowed.includes(url.hostname), true)
    }
  }
  assert.equal(smtpGuide('https://arbitrary.example/', 'user@qq.com').url, 'https://mail.qq.com/')
  assert.match(smtpGuide('microsoft').steps.join(' '), /Graph.*不要求开启 SMTP/)
  assert.match(smtpGuide('gmail').steps.join(' '), /两步验证/)
})

test('personal Outlook links never direct Hotmail users into organization admin', () => {
  for (const email of ['user@hotmail.com', 'user@outlook.com', 'user@live.com', 'user@msn.com']) {
    const guide = smtpGuide('microsoft', email)
    assert.equal(guide.url, 'https://outlook.live.com/mail/0/options/mail/accounts')
    assert.match(guide.label, /个人/)
    assert.match(guide.steps.join(' '), /不能在 Microsoft 365 组织管理中心管理/)
  }
  assert.equal(smtpGuide('microsoft', 'employee@company.example').url, 'https://admin.microsoft.com/')
  assert.equal(
    smtpGuide(undefined, 'user@hotmail.com').url,
    'https://outlook.live.com/mail/0/options/mail/accounts',
  )
})
