import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import {
  defaultProductStyle,
  normalizeProductStyle,
  productTextClusters,
  renderProductText,
} from './productTextStyle.js'
import {
  emailTemplateSaveSnapshot,
  emailTemplateConfig,
  emailTemplateEntry,
  renderEmailTemplate,
  escapeEmailHTML,
} from './emailTemplate.js'

const source = {
  Kind: 'template',
  Format: 'EmailHTML',
  Label: '样式模板',
  Subject: '{{产品名称}} · 通知',
  Body: '<html><head><title>{{产品名称}}</title></head><body><h1>{{产品名称}}</h1><p>{{用户名}} {{6位验证码}}</p><p>{{产品名称}}</p></body></html>',
}
const values = { 产品名称: 'AB\nCD & <文本>' }
const style = { ...defaultProductStyle, StartColor: '#000000', EndColor: '#ffffff' }

test('product styling is closed validated data, not CSS, with a nil-compatible original mode', () => {
  assert.equal(normalizeProductStyle(undefined), null)
  assert.equal(normalizeProductStyle(null), null)
  assert.equal(normalizeProductStyle({ ...style, StartColor: '#ABCDEF' }).StartColor, '#abcdef')
  for (const bad of [
    {},
    [],
    'gradient',
    { ...style, Extra: 'no' },
    { ...style, Mode: 'original' },
    { ...style, StartColor: 'red' },
    { ...style, EndColor: '#123;display:none' },
    { ...style, FontSize: 49 },
    { ...style, FontSize: 11 },
    { ...style, FontSize: 24.5 },
    { ...style, FontSize: '24' },
    { ...style, Bold: 'true' },
    { ...style, Align: 'justify' },
    { ...style, Direction: 'url(https://example.org)' },
  ])
    assert.throws(() => normalizeProductStyle(bad))
})

test('gradient per-cluster colors preserve emoji, combining marks, flag pairs and escaping', () => {
  assert.deepEqual(productTextClusters('e\u0301👨‍👩‍👧‍👦👍🏽🇨🇳🇺🇸'), ['e\u0301', '👨‍👩‍👧‍👦', '👍🏽', '🇨🇳', '🇺🇸'])
  const result = renderProductText('ABC', style, escapeEmailHTML)
  assert.match(
    result,
    /color:#000000">A<\/span><span style="color:#808080">B<\/span><span style="color:#ffffff">C/,
  )
  const escaped = renderProductText('A&<\nB', style, escapeEmailHTML)
  assert.match(escaped, /&amp;/)
  assert.match(escaped, /&lt;/)
  assert.equal((escaped.match(/<br>/g) || []).length, 1)
  assert.ok(
    !escaped.includes('transparent') && !escaped.includes('background-clip') && !escaped.includes('<img'),
  )
})

test('horizontal vertical and diagonal positions have exact deterministic endpoint colors', () => {
  const colors = (direction) =>
    [
      ...renderProductText('AB\nCD', { ...style, Direction: direction }, escapeEmailHTML).matchAll(
        /<span style="color:(#[0-9a-f]{6})">/g,
      ),
    ].map((x) => x[1])
  assert.deepEqual(colors('horizontal'), ['#000000', '#ffffff', '#000000', '#ffffff'])
  assert.deepEqual(colors('vertical'), ['#000000', '#000000', '#ffffff', '#ffffff'])
  assert.deepEqual(colors('diagonal'), ['#000000', '#808080', '#808080', '#ffffff'])
  const solid = renderProductText(
    'A\n<&',
    { ...style, Mode: 'solid', FontSize: 32, Bold: false, Align: 'left' },
    escapeEmailHTML,
  )
  assert.equal(
    solid,
    '<span style="display:block;color:#000000;font-size:32px;font-weight:400;text-align:left;line-height:1.5">A<br>&lt;&amp;</span>',
  )
})

test('only first visible product token is styled and metadata stays outside the rendered Item', () => {
  const inputStyle = { ...style }
  const frozen = emailTemplateSaveSnapshot({ ...source, ProductStyle: inputStyle }, values)
  assert.equal(frozen.Item.ProductStyle, undefined)
  assert.deepEqual(frozen.TemplateConfig.ProductStyle, style)
  assert.equal((frozen.Item.Body.match(/display:block/g) || []).length, 1)
  assert.match(frozen.Item.Body, /<title>AB CD &amp; &lt;文本&gt;<\/title>/)
  assert.match(frozen.Item.Body, /<p>AB<br>CD &amp; &lt;文本&gt;<\/p>/)
  assert.equal(frozen.Item.Subject, 'AB CD & <文本> · 通知')
  assert.ok(frozen.Item.Body.includes('{{用户名}}') && frozen.Item.Body.includes('{{6位验证码}}'))
  inputStyle.StartColor = '#111111'
  assert.equal(frozen.TemplateConfig.ProductStyle.StartColor, '#000000')
  const reopened = emailTemplateConfig({ config: frozen.TemplateConfig })
  assert.deepEqual(reopened.ProductStyle, style)
  assert.notEqual(reopened.ProductStyle, frozen.TemplateConfig.ProductStyle)
  assert.deepEqual(emailTemplateEntry({ ...source, ProductStyle: style }).ProductStyle, style)
  const original = emailTemplateSaveSnapshot({ ...source, ProductStyle: null }, values)
  assert.equal(original.TemplateConfig.ProductStyle, undefined)
  assert.ok(!original.Item.Body.includes('display:block'))
})

test('unfilled templates keep whole tokens, missing visible product tokens reject and body size stays bounded', () => {
  const raw = emailTemplateSaveSnapshot({ ...source, ProductStyle: style }, {})
  assert.match(raw.Item.Body, /line-height:1\.5">\{\{产品名称\}\}<\/span>/)
  assert.equal((raw.Item.Body.match(/\{\{产品名称\}\}/g) || []).length, 3)
  assert.throws(
    () =>
      emailTemplateSaveSnapshot(
        { ...source, Body: '<title>{{产品名称}}</title><p>固定内容</p>', ProductStyle: style },
        values,
      ),
    /正文缺少/,
  )
  const fragment = emailTemplateSaveSnapshot(
    { ...source, Body: '<h1>{{产品名称}}</h1><p>{{产品名称}}</p>', ProductStyle: style },
    values,
  )
  assert.equal((fragment.Item.Body.match(/display:block/g) || []).length, 1)
  assert.throws(
    () =>
      emailTemplateSaveSnapshot(
        { ...source, Body: '<p>{{产品名称}}</p>' + 'x'.repeat(65500), ProductStyle: style },
        {},
      ),
    /64 KiB/,
  )
  const old = renderEmailTemplate(
    { ...source, ProductStyle: null },
    { ...values, 用户名: 'user@example.org', '6位验证码': '012345' },
  )
  assert.equal(old.ProductStyle, undefined)
  assert.ok(!old.Body.includes('display:block'))
})

test('style controls integrate dirty state, frozen metadata, original reset and first-error focus', () => {
  const write = readFileSync(new URL('./Write.vue', import.meta.url), 'utf8')
  const fields = readFileSync(new URL('./EmailTemplateFields.vue', import.meta.url), 'utf8')
  const controls = readFileSync(new URL('./ProductTextStyle.vue', import.meta.url), 'utf8')
  assert.match(write, /function changeProductStyle\(style\)[\s\S]*?if \(isTemplate\) touched\(\)/)
  assert.match(write, /mail.ProductStyle = config.ProductStyle \|\| null/)
  assert.match(fields, /styleEditor\.value\?\.focusFirstIssue/)
  assert.match(fields, /activeStyle \|\| state\.staticFields\.some/)
  assert.match(write, /v-if="emailState\?\.fields.length \|\| mail.ProductStyle"/)
  for (const label of [
    '产品名称样式',
    '起始颜色值',
    '结束颜色值',
    '渐变方向',
    '标题字号',
    '标题加粗',
    '标题对齐',
  ])
    assert.ok(controls.includes(label))
  assert.match(controls, /value === 'original'\s*\? null/)
})
