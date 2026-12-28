import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import {
  emailTemplateFields,
  renderEmailTemplate,
  emailTemplateState,
  escapeEmailHTML,
  emailPreviewCSP,
  emailTemplateEntry,
  renderEmailStaticTemplate,
  emailAutomaticTemplateState,
  emailTaskParameters,
  generateEmailCode,
  renderEmailRecipientTemplate,
  emailTemplateForSave,
  taskTemplateReadiness,
  emailTemplateSaveSnapshot,
  emailTemplateConfig,
  emailTemplateFieldIssue,
  normalizeEmailTemplateValues,
  retainEmailTemplateValues,
  retainEmailCopyPools,
  applyDefaultTemplateLink,
  renderEmailLivePreview,
  isCopyLibraryField,
  copyLibraryCategory,
  copyPoolTokenName,
  validCopyCategory,
  validEmailURL,
} from './emailTemplate.js'
import { parseTemplateJSON, serializeTemplates } from './templateTransfer.js'

const body = readFileSync(new URL('../app/email_templates/password-reset.html', import.meta.url), 'utf8')
const item = { Format: 'EmailHTML', Subject: '{{产品名称}} · 重置密码', Body: body }
const values = {
  产品名称: '产品A',
  用户名: '用户甲',
  '6位验证码': '123456',
  重置密码链接: 'https://example.org/reset?token=abc&mode=reset',
}
const staticValues = { 产品名称: values.产品名称, 重置密码链接: values.重置密码链接 }

test('task template selection accepts configured automatic templates without another parameter form', () => {
  const saved = emailTemplateForSave({ ...item, Kind: 'template', ID: 18, Updated: 'revision' }, staticValues)
  assert.deepEqual(taskTemplateReadiness(saved), { issue: '', parameters: { AutoRecipientParameters: true } })
  assert.deepEqual(taskTemplateReadiness({ Format: 'EmailHTML', Body: '<p>固定内容</p>' }), {
    issue: '',
    parameters: {},
  })
  for (const Format of ['Text', 'HTML'])
    assert.deepEqual(taskTemplateReadiness({ Format, Body: '{{旧模板原文}}' }), { issue: '', parameters: {} })
  assert.deepEqual(taskTemplateReadiness(null), { issue: '', parameters: {} })
  assert.ok(!JSON.stringify(taskTemplateReadiness(saved)).includes('TemplateValues'))
})

test('unfinished and malformed task templates identify what must be configured and preserve edit identity', () => {
  const raw = { ...item, ID: 41, Updated: 'exact-revision', Label: '未配置模板' }
  const readiness = taskTemplateReadiness(raw)
  assert.match(readiness.issue, /尚未配置完成.*模板管理保存/)
  assert.ok(readiness.issue.includes('产品名称') && readiness.issue.includes('重置密码链接'))
  assert.ok(!readiness.issue.includes('用户名') && !readiness.issue.includes('6位验证码'))
  assert.deepEqual(readiness.parameters, {})
  assert.match(taskTemplateReadiness({ Format: 'EmailHTML', Body: '{{{用户名}}}' }).issue, /格式需要修正/)
  const editing = emailTemplateEntry(raw)
  assert.equal(editing.Kind, 'template')
  assert.equal(editing.ID, 41)
  assert.equal(editing.Updated, 'exact-revision')
  assert.equal(editing.Body, raw.Body)
})

test('task creation contains only template selection readiness while frozen detail preview remains', () => {
  const source = readFileSync(new URL('./Tasks.vue', import.meta.url), 'utf8')
  assert.ok(!source.includes('EmailTemplateFields') && !source.includes('templateValues'))
  assert.ok(!source.includes('templateChanged') && !source.includes('TemplateValues:'))
  assert.match(source, /\.\.\.templateState\.value\.parameters/)
  assert.match(source, /!!templateState\?\.issue/)
  assert.ok(source.includes('配置所选模板') && source.includes('task-template-readiness'))
  assert.match(source, /emailTemplateEntry\(selectedTemplate\.value\)/)
  assert.ok(source.includes('<EmailHTMLPreview') && source.includes('detail.previewRecipient'))
})

test('saving filled template parameters freezes static content without needing a separate apply action', () => {
  const original = { ...item, Kind: 'template', ID: 18, Updated: 'exact-revision', Label: '已配置模板' }
  const saved = emailTemplateForSave(original, staticValues)
  assert.equal(saved.Subject, '产品A · 重置密码')
  assert.ok(saved.Body.includes('产品A') && saved.Body.includes('token=abc&amp;mode=reset'))
  assert.ok(saved.Body.includes('{{用户名}}') && saved.Body.includes('{{6位验证码}}'))
  assert.ok(!saved.Body.includes('{{产品名称}}') && !saved.Body.includes('{{重置密码链接}}'))
  assert.ok(!saved.Body.includes('reader@example.org') && !saved.Body.includes('123456'))
  assert.equal(saved.ID, 18)
  assert.equal(saved.Updated, 'exact-revision')
  assert.equal(original.Body, body)
  const task = emailAutomaticTemplateState(saved, {})
  assert.deepEqual(task.staticFields, [])
  assert.equal(task.issue, '')
  assert.deepEqual(emailTaskParameters(saved, {}), { AutoRecipientParameters: true })
})

test('template save preserves all-blank placeholders but blocks partial invalid or automatic values', () => {
  const original = { ...item, Kind: 'template' }
  for (const empty of [{}, { 产品名称: '' }, { 产品名称: '  ', 重置密码链接: '' }])
    assert.deepEqual(emailTemplateForSave(original, empty), original)
  for (const incomplete of [
    { 产品名称: '我的产品' },
    { 产品名称: '  ', 重置密码链接: values.重置密码链接 },
    { 重置密码链接: values.重置密码链接 },
    { ...staticValues, 重置密码链接: 'http://example.org/reset' },
    { ...staticValues, 产品名称: '名'.repeat(501) },
    { ...staticValues, 用户名: 'not-allowed@example.org' },
    { 产品名称: null },
  ]) {
    const before = { ...incomplete }
    assert.throws(() => emailTemplateForSave(original, incomplete))
    assert.deepEqual(incomplete, before)
    assert.equal(original.Body, body)
  }
  assert.deepEqual(emailTemplateForSave({ ...original, Format: 'Text' }, staticValues), {
    ...original,
    Format: 'Text',
  })
  assert.deepEqual(emailTemplateForSave({ ...original, Kind: 'draft' }, staticValues), {
    ...original,
    Kind: 'draft',
  })
})

test('frozen template save snapshots cannot consume later in-flight parameter edits', () => {
  const original = { ...item, Kind: 'template' }
  const editing = { ...staticValues }
  const first = emailTemplateForSave(original, editing)
  editing.产品名称 = '继续输入的产品'
  const next = emailTemplateForSave(original, editing)
  assert.equal(first.Subject, '产品A · 重置密码')
  assert.equal(next.Subject, '继续输入的产品 · 重置密码')
  assert.equal(original.Body, body)
  const source = readFileSync(new URL('./Write.vue', import.meta.url), 'utf8')
  assert.match(
    source,
    /function changeTemplateValues\(values\)\s*\{\s*templateValues\.value = values\s*if \(isTemplate\) touched\(\)/,
  )
  assert.match(
    source,
    /if \(!pendingSave\)\s*\{[\s\S]*?emailTemplateSaveSnapshot\(snapshot\.Item, templateValues\.value\)/,
  )
  assert.match(source, /dirty\.value = seq !== revisionNumber/)
  assert.ok(
    !source.includes('mail.Body = request.Item.Body') &&
      !source.includes('if (savedTemplate && !dirty.value)'),
  )
  assert.match(source, /if \(!e\.uncertain\) pendingSave = null/)
})

test('canonical template configuration and rendered sendable item freeze in one save snapshot', () => {
  const original = { ...item, Kind: 'template', ID: 18, Updated: 'exact', Label: '原模板' }
  const editing = { ...staticValues }
  const frozen = emailTemplateSaveSnapshot(original, editing)
  assert.equal(frozen.Item.Subject, '产品A · 重置密码')
  assert.ok(!frozen.Item.Body.includes('{{产品名称}}'))
  assert.equal(frozen.TemplateConfig.Subject, item.Subject)
  assert.equal(frozen.TemplateConfig.Body, body)
  assert.deepEqual(frozen.TemplateConfig.Values, staticValues)
  editing.产品名称 = '保存中继续编辑'
  assert.equal(frozen.TemplateConfig.Values.产品名称, '产品A')
  assert.equal(original.Body, body)
  assert.deepEqual(emailTemplateSaveSnapshot({ Format: 'Text', Body: '旧模板' }, {}), {
    Item: { Format: 'Text', Body: '旧模板' },
  })
  const reopened = emailTemplateConfig({ config: frozen.TemplateConfig, recovered: false })
  assert.equal(reopened.Subject, item.Subject)
  assert.equal(reopened.Body, body)
  assert.deepEqual(reopened.Values, staticValues)
  assert.notEqual(reopened.Values, frozen.TemplateConfig.Values)
})

test('template configuration response keeps custom subject and never guesses visible replacements', () => {
  const original = { Subject: '我的独立主题', Body: body, Values: staticValues }
  assert.equal(emailTemplateConfig({ config: original, recovered: true }).Subject, '我的独立主题')
  assert.equal(emailTemplateConfig({ config: original, recovered: true }).recovered, true)
  const custom = { Subject: '自定义', Body: '<p>固定正文</p>', Values: {} }
  assert.deepEqual(emailTemplateConfig({ config: custom }), { ...custom, recovered: false })
  for (const config of [
    null,
    {},
    { ...custom, Values: null },
    { ...custom, Values: { key: 1 } },
    { ...original, Values: { 产品名称: '半份' } },
  ])
    assert.throws(() => emailTemplateConfig({ config }))
})

test('template editor loads saved configuration before ready and keeps parameter controls after save', () => {
  const source = readFileSync(new URL('./Write.vue', import.meta.url), 'utf8')
  assert.match(source, /api\('templateConfig', \{ Item: revision\(mail\) \}\)/)
  assert.ok(source.indexOf("api('templateConfig'") < source.indexOf('ready.value = true'))
  assert.match(
    source,
    /mail\.Subject = config\.Subject[\s\S]*?mail\.Body = config\.Body[\s\S]*?templateValues\.value = config\.Values/,
  )
  assert.match(source, /v-if="!isTemplate && emailState\?\.fields\.length"/)
  assert.ok(source.includes('重新打开仍可修改参数'))
  const queue = source.slice(
    source.indexOf('async function processQueue'),
    source.indexOf('async function flush'),
  )
  assert.ok(!queue.includes('templateValues.value = {}') && !queue.includes('mail.Body = request.Item.Body'))
})

test('static template application never consumes per-recipient username and code tokens', () => {
  const reusable = renderEmailStaticTemplate(item, staticValues)
  assert.equal(reusable.Subject, '产品A · 重置密码')
  assert.ok(reusable.Body.includes('{{用户名}}') && reusable.Body.includes('{{6位验证码}}'))
  assert.ok(!reusable.Body.includes('{{产品名称}}') && !reusable.Body.includes('{{重置密码链接}}'))
  assert.ok(!reusable.Body.includes('reader@example.org') && !reusable.Body.includes('123456'))
  assert.equal(item.Body, body)
  const state = emailAutomaticTemplateState(item, staticValues)
  assert.deepEqual(state.staticFields.map((field) => field.name).sort(), ['产品名称', '重置密码链接'])
  assert.deepEqual(state.automaticFields.map((field) => field.name).sort(), ['6位验证码', '用户名'])
  assert.ok(state.rendered.Body.includes('reader@example.org') && state.rendered.Body.includes('123456'))
  assert.equal(state.staticRendered.Body, reusable.Body)
})

test('task automatic-parameter payload contains only declared static values, never a shared code', () => {
  assert.deepEqual(emailTaskParameters(item, staticValues), {
    TemplateValues: staticValues,
    AutoRecipientParameters: true,
  })
  assert.throws(() => emailTaskParameters(item, values), /不可手动覆盖/)
  assert.throws(
    () => emailTaskParameters(item, { ...staticValues, 用户名: 'wrong@example.org' }),
    /不可手动覆盖/,
  )
  assert.throws(() => emailTaskParameters(item, {}), /填写/)
  assert.deepEqual(
    emailTaskParameters({ Format: 'EmailHTML', Body: '<p>{{用户名}} {{6位验证码}}</p>' }, {}),
    { AutoRecipientParameters: true },
  )
  assert.deepEqual(
    emailTaskParameters({ Format: 'EmailHTML', Body: '<p>{{产品名称}}</p>' }, { 产品名称: '产品' }),
    { TemplateValues: { 产品名称: '产品' } },
  )
  assert.deepEqual(emailTaskParameters({ Format: 'Text', Body: '原普通模板' }, {}), {})
})

test('single-message automatic values bind the actual recipient and a software-generated fixed code', () => {
  const rendered = renderEmailRecipientTemplate(item, staticValues, 'actual@example.org', '000007')
  assert.ok(rendered.Body.includes('actual@example.org') && rendered.Body.includes('000007'))
  assert.ok(!rendered.Body.includes('reader@example.org') && !rendered.Body.includes('{{'))
  assert.throws(() => renderEmailRecipientTemplate(item, staticValues, '', '123456'), /收件人邮箱/)
  assert.throws(
    () => renderEmailRecipientTemplate(item, staticValues, 'a'.repeat(243) + '@example.org', '123456'),
    /收件人邮箱/,
  )
  assert.throws(() => renderEmailRecipientTemplate(item, staticValues, 'actual@example.org', '12345'), /6位/)
  const samples = [4294967295, 7]
  let calls = 0
  const code = generateEmailCode({
    getRandomValues(buffer) {
      buffer[0] = samples[calls++]
      return buffer
    },
  })
  assert.equal(code, '000007')
  assert.equal(calls, 2)
})

test('automatic username and code are explanatory fields rather than editable controls', () => {
  const component = readFileSync(new URL('./EmailTemplateFields.vue', import.meta.url), 'utf8')
  assert.match(component, /v-for="\(field, index\) in state\.staticFields"/)
  assert.match(component, /v-for="field in state\.automaticFields"/)
  assert.ok(component.includes('自动使用当前收件人邮箱') && component.includes('创建任务后固定'))
  assert.ok(!component.includes('不自动生成'))
})

test('unapplied EmailHTML parameters disable every automatic draft-save entry point', () => {
  const source = readFileSync(new URL('./Write.vue', import.meta.url), 'utf8')
  assert.match(
    source,
    /const auto = computed\(\s*\(\) =>\s*!isTemplate && desk\.prefs\.Autosave && !\(mail\.Format === 'EmailHTML' && emailState\.value\?\.fields\.length\)/,
  )
  assert.match(source, /if \(auto\.value && !needsCopy\.value\)/)
  assert.match(source, /if \(auto\.value && dirty\.value && !saveIssue\.value\)/)
  assert.match(source, /document\.hidden && auto\.value && dirty\.value/)
  assert.match(source, /dirty\.value\) return auto\.value \? '等待自动保存' : '尚未保存'/)
})

test('EmailHTML common entry configures a new template rather than an address-bearing draft', () => {
  const raw = {
    ...item,
    Label: '重置密码 · 参数模板',
    ID: 42,
    Updated: 'old-revision',
    Sender: 'sender@example.org',
    Recipient: 'recipient@example.org',
  }
  const entry = emailTemplateEntry(raw, { builtin: true })
  assert.equal(entry.Kind, 'template')
  assert.equal(entry.Label, raw.Label)
  assert.equal(entry.Format, 'EmailHTML')
  assert.equal(entry.Body, raw.Body)
  assert.ok(!('ID' in entry) && !('Updated' in entry))
  assert.ok(!('Sender' in entry) && !('Recipient' in entry))
  assert.deepEqual(entry.TemplateValues, {})
})

test('configuring an existing HTML template preserves raw variables revision and preview values', () => {
  const raw = { ...item, Label: '我的模板', Kind: 'template', ID: 42, Updated: 'exact-revision' }
  const entry = emailTemplateEntry(raw, { values })
  assert.equal(entry.Kind, 'template')
  assert.equal(entry.ID, 42)
  assert.equal(entry.Updated, 'exact-revision')
  assert.equal(entry.Body, raw.Body)
  assert.equal(entry.Subject, raw.Subject)
  assert.deepEqual(entry.TemplateValues, values)
  assert.notEqual(entry.TemplateValues, values)
  const fixed = renderEmailTemplate(entry, entry.TemplateValues)
  assert.ok(!fixed.Body.includes('{{'))
  assert.equal(raw.Body, body)
})

test('ordinary common templates keep the legacy single-message entry with undefined format', () => {
  const raw = { Label: '会议邀请', Subject: '会议', Body: '你好' }
  assert.deepEqual(emailTemplateEntry(raw, { builtin: true }), {
    Subject: '会议',
    Body: '你好',
    Format: undefined,
  })
  assert.ok(!('Kind' in emailTemplateEntry(raw)))
  assert.equal(emailTemplateEntry({ ...raw, Format: 'Text' }).Format, 'Text')
})

test('original HTML becomes a four-field parameter template without mutating its layout', () => {
  assert.deepEqual(
    emailTemplateFields(item)
      .map((field) => field.name)
      .sort(),
    Object.keys(values).sort(),
  )
  assert.deepEqual(
    emailTemplateFields(item)
      .map((field) => field.type)
      .sort(),
    ['text', 'text', 'code6', 'url'].sort(),
  )
  const rendered = renderEmailTemplate(item, values)
  assert.equal(rendered.Subject, '产品A · 重置密码')
  assert.ok(
    rendered.Body.includes('<!DOCTYPE html>') &&
      rendered.Body.includes('<table') &&
      rendered.Body.includes('linear-gradient'),
  )
  assert.ok(rendered.Body.includes('token=abc&amp;mode=reset'))
  assert.ok(!rendered.Body.includes('{{'))
  assert.equal(item.Body, body)
})

test('parameter body values are escaped exactly once while subject stays plain text', () => {
  assert.equal(escapeEmailHTML(`<>&"'`), '&lt;&gt;&amp;&#34;&#39;')
  const rendered = renderEmailTemplate(
    { Format: 'EmailHTML', Subject: '{{姓名}}', Body: '<p>{{姓名}} / {{姓名}}</p>' },
    { 姓名: `甲<&"'` },
  )
  assert.equal(rendered.Subject, `甲<&"'`)
  assert.equal(rendered.Body, '<p>甲&lt;&amp;&#34;&#39; / 甲&lt;&amp;&#34;&#39;</p>')
  assert.equal(
    renderEmailTemplate({ Format: 'HTML', Subject: '普通', Body: '<p>旧模板</p>' }).Body,
    '<p>旧模板</p>',
  )
})

test('missing extra nested malformed and oversize parameter values fail closed', () => {
  for (const replacement of [
    {},
    { ...values, 用户名: '' },
    { ...values, 用户名: null },
    { ...values, extra: '多余' },
    { ...values, 用户名: '{{产品名称}}' },
    { ...values, 用户名: 'a}}b' },
    { ...values, 用户名: 'a\nb' },
    { ...values, 产品名称: '名'.repeat(501) },
    { ...values, 用户名: '名'.repeat(201) },
  ])
    assert.throws(() => renderEmailTemplate(item, replacement))
  for (const token of [
    '{{ 姓名}}',
    '{{姓名 }}',
    '{{a{{b}}}}',
    '{{{用户名}}}',
    '{{用户名}}}',
    '{{未结束',
    '结束}}',
  ])
    assert.throws(() => emailTemplateFields({ Format: 'EmailHTML', Body: token }))
  assert.equal(emailTemplateState(item, {}).rendered, null)
  assert.match(emailTemplateState(item, {}).issue, /填写/)
  assert.deepEqual(
    emailTemplateFields({ Format: 'EmailHTML', Body: '<p>{{𠀀}}</p>' }).map((field) => field.name),
    ['𠀀'],
  )
})

test('verification code is exactly six ASCII digits and reset URL is full strict HTTPS', () => {
  for (const value of ['12345', '1234567', '１２３４５６', '12345a', ' 123456'])
    assert.throws(() => renderEmailTemplate(item, { ...values, '6位验证码': value }), /6位/)
  for (const value of [
    'http://example.org',
    'javascript:alert(1)',
    'https://user:pass@example.org',
    'https://example.org/ a',
    'https://example.org/\\a',
    'https://example.org/%0a',
    'https://example.org/%5c',
    'https://example.org/%zz',
  ])
    assert.throws(() => renderEmailTemplate(item, { ...values, 重置密码链接: value }), /HTTPS/)
  assert.equal(renderEmailTemplate(item, { ...values, '6位验证码': '000000' }).Body.includes('000000'), true)
})

test('full-document templates roundtrip without old rich-text sanitization or hidden account fields', () => {
  const source = { ...item, Label: '重置密码', Sender: 'private@example.org' }
  const json = serializeTemplates([source])
  const restored = parseTemplateJSON(json)[0]
  assert.equal(restored.Format, 'EmailHTML')
  assert.equal(restored.Body, body)
  assert.ok(!json.includes('private@example.org'))
})

test('isolated preview blocks scripts external resources and navigable links without rewriting original', () => {
  assert.match(emailPreviewCSP, /default-src 'none'/)
  assert.match(emailPreviewCSP, /script-src 'none'/)
  assert.match(emailPreviewCSP, /style-src 'unsafe-inline'/)
  assert.match(emailPreviewCSP, /form-action 'none'/)
  const component = readFileSync(new URL('./EmailHTMLPreview.vue', import.meta.url), 'utf8')
  assert.match(component, /sandbox=""/)
  assert.match(component, /referrerpolicy="no-referrer"/)
  assert.match(component, /'href'/)
  assert.match(component, /node\.removeAttribute/)
  assert.ok(
    !component.includes('v-html') &&
      !component.includes('allow-scripts') &&
      !component.includes('allow-same-origin'),
  )
})

test('multiline static text normalizes CRLF and renders text breaks without corrupting title or subject', () => {
  const raw = {
    Kind: 'template',
    Format: 'EmailHTML',
    Subject: '{{产品名称}} · 标题',
    Body: '<!DOCTYPE html><html><head><title>{{产品名称}}</title></head><body><p>{{产品名称}}</p><p>{{介绍}}</p><a href="{{重置密码链接}}">{{产品名称}}</a></body></html>',
  }
  const editing = {
    产品名称: '第一行<&\r\n\r第二行',
    介绍: '甲\n\n乙',
    重置密码链接: 'https://example.org/a?x=1&y=2',
  }
  const frozen = emailTemplateSaveSnapshot(raw, editing)
  assert.equal(frozen.TemplateConfig.Values.产品名称, '第一行<&\n\n第二行')
  assert.equal(editing.产品名称, '第一行<&\r\n\r第二行')
  assert.equal(frozen.Item.Subject, '第一行<& 第二行 · 标题')
  assert.match(frozen.Item.Body, /<title>第一行&lt;&amp; 第二行<\/title>/)
  assert.match(frozen.Item.Body, /<p>第一行&lt;&amp;<br><br>第二行<\/p>/)
  assert.match(frozen.Item.Body, /<p>甲<br><br>乙<\/p>/)
  assert.match(frozen.Item.Body, /href="https:\/\/example.org\/a\?x=1&amp;y=2"/)
  assert.deepEqual(
    emailTemplateConfig({ config: frozen.TemplateConfig }).Values,
    frozen.TemplateConfig.Values,
  )
  assert.equal(raw.Body.includes('<br>'), false)
})

test('multiline fields have useful capacities and strict single-line automatic and URL values', () => {
  const fields = emailTemplateFields({
    Format: 'EmailHTML',
    Body: '<p>{{产品名称}}{{介绍}}{{用户名}}{{6位验证码}}{{重置密码链接}}</p>',
  })
  const byName = Object.fromEntries(fields.map((field) => [field.name, field]))
  assert.equal(byName.产品名称.maxLength, 500)
  assert.equal(byName.产品名称.maxBytes, 2000)
  assert.equal(byName.介绍.maxLength, 2000)
  assert.equal(byName.介绍.maxBytes, 8000)
  assert.equal(byName.用户名.multiline, false)
  assert.equal(emailTemplateFieldIssue(byName.介绍, '说明\n'.repeat(600)), '')
  assert.equal(emailTemplateFieldIssue(byName.产品名称, '👨‍👩‍👧‍👦 产品'), '')
  assert.match(emailTemplateFieldIssue(byName.产品名称, '名'.repeat(501)), /超过/)
  assert.match(emailTemplateFieldIssue(byName.介绍, '𠀀'.repeat(2001)), /超过/)
  for (const name of ['用户名', '6位验证码', '重置密码链接'])
    assert.ok(emailTemplateFieldIssue(byName[name], 'a\nb'), name)
  for (const value of ['a\tb', 'a\u0000b']) assert.ok(emailTemplateFieldIssue(byName.产品名称, value))
  assert.deepEqual(
    normalizeEmailTemplateValues(
      { Format: 'EmailHTML', Body: '{{产品名称}} {{用户名}}' },
      { 产品名称: 'a\rb', 用户名: 'a\rb' },
    ),
    { 产品名称: 'a\nb', 用户名: 'a\rb' },
  )
})

test('multiline rendering rejects header newlines and unsupported token contexts', () => {
  const raw = { Format: 'EmailHTML', Subject: '{{产品名称}}', Body: '<p>{{产品名称}}</p>' }
  assert.throws(
    () => renderEmailTemplate({ ...raw, Subject: 'hello\nBcc: x@example.org' }, { 产品名称: '甲' }),
    /单行/,
  )
  assert.throws(() => renderEmailTemplate(raw, { 产品名称: '名'.repeat(171) }), /主题/)
  for (const Body of [
    '<p title="{{产品名称}}">文字</p>',
    '<!-- {{产品名称}} -->',
    '<script>{{产品名称}}</script>',
    '<style>{{产品名称}}</style>',
    '<textarea>{{产品名称}}</textarea>',
    '<a href="https://example.org/{{产品名称}}">文字</a>',
  ])
    assert.throws(() => renderEmailTemplate({ ...raw, Body }, { 产品名称: '第一行\n第二行' }))
})

test('source edits preserve static values until their complete token is actually removed', () => {
  const raw = { Format: 'EmailHTML', Subject: '{{产品名称}}', Body: '<p>{{产品名称}} {{介绍}}</p>' },
    values = { 产品名称: '第一行\n第二行', 介绍: '完整说明' }
  assert.deepEqual(retainEmailTemplateValues(raw, values), values)
  assert.deepEqual(retainEmailTemplateValues({ ...raw, Body: '<p>{{产品名称}} {{介' }, values), values)
  assert.deepEqual(retainEmailTemplateValues({ ...raw, Body: '<p>{{产品名称}}</p>' }, values), {
    产品名称: values.产品名称,
  })
  const source = readFileSync(new URL('./Write.vue', import.meta.url), 'utf8')
  assert.match(
    source,
    /function changeEmailSource\(\) \{\s*templateValues\.value = retainEmailTemplateValues/,
  )
  assert.ok(source.includes('lastValidEmailPreview') && source.includes('预览尚未更新'))
  assert.ok(source.includes('发送主题预览') && source.includes('template-save-bar'))
  assert.ok(source.includes('focusFirstIssue') && source.includes('saveError'))
  const component = readFileSync(new URL('./EmailTemplateFields.vue', import.meta.url), 'utf8')
  assert.ok(
    component.includes('<textarea') &&
      component.includes('field.multiline') &&
      component.includes('aria-invalid'),
  )
  assert.ok(
    component.includes('Enter 换行') && component.includes('maxBytes') && !component.includes(':maxlength='),
  )
})

test('animated and clean new-group templates support random automatic phrasing and polite unsubscribe', () => {
  for (const [file, subject, hasAnim] of [
    ['../app/email_templates/new-group-notice.html', '{{产品名称}} {{随机主题词}}：新增「{{分组名称}}」分组', true],
    ['../app/email_templates/new-group-clean.html', '{{产品名称}} {{随机主题词}}：{{分组名称}}', false],
  ]) {
    const rawBody = readFileSync(new URL(file, import.meta.url), 'utf8')
    const tpl = {
      Kind: 'template',
      Format: 'EmailHTML',
      Label: '新上分组模板',
      Subject: subject,
      Body: rawBody,
    }
    const fields = emailTemplateFields(tpl)
    const byName = Object.fromEntries(fields.map((f) => [f.name, f]))
    assert.equal(byName.访问链接.type, 'url')
    assert.equal(byName.访问链接.multiline, false)
    assert.equal(byName.分组名称.multiline, true)
    assert.equal(byName.亮点列表.multiline, true)

    const staticVals = {
      产品名称: '星云助手',
      分组名称: '华东精选分组',
      分组简介: '全新上线，欢迎体验',
      亮点列表: '亮点一\n亮点二',
      访问链接: 'https://example.org/groups/new?from=email',
    }
    const state = emailAutomaticTemplateState(tpl, staticVals)
    assert.equal(state.issue, '')
    assert.deepEqual(
      state.automaticFields.map((f) => f.name).sort(),
      ['用户名', '随机主题词', '随机结语', '随机问候'],
    )
    if (hasAnim) assert.ok(state.rendered.Body.includes('@keyframes ribbonFlow'))
    assert.ok(state.rendered.Body.includes('亮点一<br>亮点二'))
    assert.ok(state.rendered.Body.includes('href="https://example.org/groups/new?from=email"'))
    assert.ok(state.rendered.Body.includes('退订'))
    assert.match(emailTemplateFieldIssue(byName.访问链接, 'http://insecure.example.org'), /访问链接.*HTTPS/)
  }
  assert.throws(
    () =>
      renderEmailTemplate(
        {
          Format: 'EmailHTML',
          Subject: 'test',
          Body: '<html><head><style>.a{color:{{产品名称}}; }</style></head><body><p>{{产品名称}}</p></body></html>',
        },
        { 产品名称: 'A' },
      ),
    /样式表/,
  )
})

test('applyDefaultTemplateLink fills empty URL placeholders without overwriting saved template links', () => {
  const tpl = {
    Format: 'EmailHTML',
    Subject: '{{产品名称}}',
    Body: '<p>{{产品名称}}</p><a href="{{访问链接}}">去看看</a><a href="{{重置密码链接}}">重置</a>',
  }
  assert.equal(validEmailURL('https://api.example.org/'), true)
  assert.equal(validEmailURL('http://api.example.org/'), false)

  const filled = applyDefaultTemplateLink(tpl, { 产品名称: '甲' }, '  https://api.example.org/  ')
  assert.deepEqual(filled, {
    产品名称: '甲',
    访问链接: 'https://api.example.org/',
    重置密码链接: 'https://api.example.org/',
  })

  const preserved = applyDefaultTemplateLink(
    tpl,
    { 访问链接: 'https://custom.example.org/group' },
    'https://api.example.org/',
  )
  assert.deepEqual(preserved, {
    访问链接: 'https://custom.example.org/group',
    重置密码链接: 'https://api.example.org/',
  })

  assert.deepEqual(applyDefaultTemplateLink(tpl, {}, 'http://bad.example.org/'), {})
  assert.deepEqual(applyDefaultTemplateLink({ Format: 'Text', Body: '{{访问链接}}' }, {}, 'https://api.example.org/'), {})
})

test('verification code template renders static scenario fields with automatic recipient and 6-digit code', () => {
  const rawBody = readFileSync(new URL('../app/email_templates/verification-code.html', import.meta.url), 'utf8')
  const tpl = {
    Kind: 'template',
    Format: 'EmailHTML',
    Label: '验证码 · 参数模板',
    Subject: '{{产品名称}} · {{验证场景}}验证码：{{6位验证码}}',
    Body: rawBody,
  }
  const state = emailAutomaticTemplateState(tpl, {
    产品名称: 'MailDeskAPI',
    验证场景: '账户登录验证',
    有效期: '10 分钟',
    访问链接: 'https://api.example.org/',
  })
  assert.equal(state.issue, '')
  assert.deepEqual(
    state.automaticFields.map((f) => f.name).sort(),
    ['6位验证码', '用户名'],
  )
  assert.ok(state.rendered.Subject.includes('MailDeskAPI · 账户登录验证验证码：123456'))
  assert.ok(state.rendered.Body.includes('123456'))
  assert.ok(state.rendered.Body.includes('10 分钟'))
  assert.ok(state.rendered.Body.includes('https://api.example.org/'))
})

test('EmailHTML editor and preview modal place parameter inputs side-by-side with live preview', () => {
  const write = readFileSync(new URL('./Write.vue', import.meta.url), 'utf8')
  const fields = readFileSync(new URL('./EmailTemplateFields.vue', import.meta.url), 'utf8')
  const composeCSS = readFileSync(new URL('./compose.css', import.meta.url), 'utf8')
  assert.ok(
    write.includes('email-editor-workbench') &&
      write.includes('email-editor-pane') &&
      write.includes('email-preview-pane'),
  )
  assert.match(write, /\.email-editor-workbench\.split\s*\{[\s\S]*?grid-template-columns:/)
  assert.match(write, /\.email-preview-pane\s*\{[\s\S]*?position:\s*sticky/)
  assert.ok(composeCSS.includes('.frame.writing:has(.email-source-editor)'))
  assert.ok(
    fields.includes('email-template-inputs') &&
      fields.includes('email-template-live-preview') &&
      fields.includes('with-preview'),
  )
})

test('renderEmailLivePreview updates filled fields immediately even when other fields are blank or invalid', () => {
  const tpl = {
    Kind: 'template',
    Format: 'EmailHTML',
    Subject: '{{产品名称}} {{随机主题词}}：{{期数主题}}',
    Body: '<!DOCTYPE html><html><body><h1>{{产品名称}}</h1><p>{{期数主题}}</p><p>{{精选内容}}</p><p>{{用户名}}</p><a href="{{访问链接}}">查看</a></body></html>',
  }
  const partial = renderEmailLivePreview(tpl, {
    产品名称: 'MailDesk <AI>',
    精选内容: '第一条\n第二条',
    访问链接: 'not-a-url',
  })
  assert.ok(partial)
  assert.equal(partial.Subject, 'MailDesk <AI> 更新同步：{{期数主题}}')
  assert.ok(partial.Body.includes('<h1>MailDesk &lt;AI&gt;</h1>'))
  assert.ok(partial.Body.includes('<p>{{期数主题}}</p>'))
  assert.ok(partial.Body.includes('<p>第一条<br>第二条</p>'))
  assert.ok(partial.Body.includes('<p>reader@example.org</p>'))
  assert.ok(partial.Body.includes('href="{{访问链接}}"'))

  // Strict validation still fails until every required field is complete and valid
  assert.equal(emailAutomaticTemplateState(tpl, { 产品名称: 'MailDesk' }).rendered, null)
  assert.throws(() => emailTemplateSaveSnapshot(tpl, { 产品名称: 'MailDesk' }))

  // Broken placeholder syntax in HTML source returns null safely
  assert.equal(renderEmailLivePreview({ Format: 'EmailHTML', Subject: '', Body: '<p>{{未结束</p>' }, {}), null)
})

test('copy library tokens and per-field CopyPools roundtrip cleanly and render live samples', () => {
  assert.equal(isCopyLibraryField('内容库'), true)
  assert.equal(isCopyLibraryField('营销文案'), true)
  assert.equal(isCopyLibraryField('内容库_拉新'), true)
  assert.equal(isCopyLibraryField('内容库_'), false)
  assert.equal(copyLibraryCategory('内容库'), '')
  assert.equal(copyLibraryCategory('内容库_拉新'), '拉新')
  assert.equal(copyPoolTokenName(''), '内容库')
  assert.equal(copyPoolTokenName('拉新'), '内容库_拉新')
  assert.equal(validCopyCategory('拉新_01'), true)
  assert.equal(validCopyCategory('含 空格'), false)

  const tpl = {
    Kind: 'template',
    Format: 'EmailHTML',
    Label: '精选资源',
    Subject: '{{产品名称}} {{随机主题词}}：{{期数主题}}',
    Body: '<!DOCTYPE html><html><body><h1>{{产品名称}}</h1><p>{{期数主题}}</p><div>{{精选内容}}</div><a href="{{访问链接}}">查看</a></body></html>',
  }
  const pools = { 精选内容: '拉新' }
  const snapshot = emailTemplateSaveSnapshot(
    tpl,
    { 产品名称: 'MailDeskAPI', 期数主题: '第1期', 访问链接: 'https://api.example.org/' },
    pools,
  )
  assert.ok(snapshot.Item.Body.includes('{{内容库_拉新}}'))
  assert.ok(!snapshot.Item.Body.includes('{{精选内容}}'))
  assert.deepEqual(snapshot.TemplateConfig.CopyPools, { 精选内容: '拉新' })
  assert.equal(taskTemplateReadiness(snapshot.Item).issue, '')
  assert.equal(taskTemplateReadiness(snapshot.Item).parameters.AutoRecipientParameters, true)

  const reopened = emailTemplateConfig({ config: snapshot.TemplateConfig })
  assert.deepEqual(reopened.CopyPools, { 精选内容: '拉新' })

  const live = renderEmailLivePreview(
    tpl,
    { 产品名称: 'MailDeskAPI' },
    pools,
    { 拉新: '限时福利第一行\n第二行亮点' },
  )
  assert.ok(live.Body.includes('限时福利第一行<br>第二行亮点'))
  assert.ok(live.Body.includes('<h1>MailDeskAPI</h1>'))
  assert.ok(live.Body.includes('<p>{{期数主题}}</p>'))

  assert.deepEqual(retainEmailCopyPools(tpl, { 精选内容: '拉新', 访问链接: '', 不存在: '' }), {
    精选内容: '拉新',
  })

  // Export & import preserve CopyPools
  const exported = serializeTemplates([{ ...snapshot.Item, TemplateConfig: snapshot.TemplateConfig }])
  const imported = parseTemplateJSON(exported)[0]
  assert.deepEqual(imported.TemplateConfig.CopyPools, { 精选内容: '拉新' })
})
