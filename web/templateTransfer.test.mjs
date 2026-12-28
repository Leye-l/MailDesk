import test from 'node:test'
import assert from 'node:assert/strict'
import { parseTemplateJSON, serializeTemplates, templateSchema } from './templateTransfer.js'
import { emailTemplateSaveSnapshot } from './emailTemplate.js'

const row = { name: '跟进邮件', subject: '进度确认', body: '你好，\n想确认一下当前进度。', format: 'Text' }
test('template array normalizes to account-free items', () => {
  assert.deepEqual(parseTemplateJSON(JSON.stringify([row])), [
    {
      Kind: 'template',
      Label: row.name,
      Subject: row.subject,
      Body: row.body,
      Format: 'Text',
      Sender: '',
      Recipient: '',
    },
  ])
})
test('export roundtrip omits IDs, addresses, tokens and session fields', () => {
  const source = {
    Kind: 'template',
    Label: row.name,
    Subject: row.subject,
    Body: row.body,
    Format: 'Text',
    ID: 2,
    Sender: 'a@example.org',
    Recipient: 'b@example.org',
    RefreshToken: 'not-exported',
  }
  const output = serializeTemplates([source])
  const json = JSON.parse(output)
  assert.equal(json.schema, templateSchema)
  assert.equal(json.templates.length, 1)
  assert.deepEqual(Object.keys(json.templates[0]).sort(), ['body', 'format', 'name', 'subject'])
  assert.ok(!output.includes('example.org') && !output.includes('not-exported'))
  assert.equal(parseTemplateJSON(output)[0].Body, row.body)
})
test('BOM, optional subject/format and HTML supported', () => {
  assert.equal(
    parseTemplateJSON('\ufeff' + JSON.stringify([{ name: '简短通知', body: '正文' }]))[0].Format,
    'Text',
  )
  assert.equal(
    parseTemplateJSON(JSON.stringify([{ ...row, format: 'HTML', body: '<p>正文</p>' }]))[0].Format,
    'HTML',
  )
})
test('all records validated before import, indexed errors', () => {
  assert.throws(
    () => parseTemplateJSON(JSON.stringify([row, { ...row, body: '' }])),
    /第 2 条模板：正文不能为空/,
  )
  assert.throws(() => parseTemplateJSON(JSON.stringify([{ ...row, name: '' }])), /第 1 条模板：名称/)
  assert.throws(() => parseTemplateJSON(JSON.stringify([{ ...row, token: 'secret' }])), /不接受账号、授权/)
  assert.throws(() => parseTemplateJSON(JSON.stringify([{ ...row, subject: 42 }])), /必须为文本/)
})
test('limits and control characters fail deterministically', () => {
  for (const bad of [
    { ...row, name: '名'.repeat(25) },
    { ...row, name: 'abc----def' },
    { ...row, name: 'a\nb' },
    { ...row, subject: 'a\nb' },
    { ...row, subject: '主'.repeat(171) },
    { ...row, body: 'a'.repeat(65537) },
    { ...row, body: 'a\u0000b' },
    { ...row, format: 'markdown' },
  ])
    assert.throws(() => parseTemplateJSON(JSON.stringify([bad])), /第 1 条模板/)
  assert.throws(() => parseTemplateJSON(JSON.stringify(Array(101).fill(row))), /一次最多导入 100/)
  assert.throws(() => parseTemplateJSON(' '.repeat(2097153) + '[]'), /2 MiB/)
})
test('malformed files, empty files and unrecognized schema rejected', () => {
  for (const bad of ['', '[]', '{}', 'null', '[1]', '{"schema":"other","templates":[]}'])
    assert.throws(() => parseTemplateJSON(bad))
  assert.throws(() => parseTemplateJSON('[\n {"name": "x",\n ]'), /JSON 第 3 行|JSON 格式/)
})

test('editable HTML export/import preserves canonical source and multiline parameters without identity', () => {
  const canonical = {
    Kind: 'template',
    Format: 'EmailHTML',
    Label: '多行通知',
    Subject: '{{产品名称}} · 通知',
    Body: '<html><head><title>{{产品名称}}</title></head><body><h1>{{产品名称}}</h1><p>{{说明}}</p><a href="{{重置密码链接}}">查看</a><p>{{用户名}} {{6位验证码}}</p></body></html>',
  }
  const values = {
    产品名称: '第一行\n第二行 & <第三行>',
    说明: '内容第一段\n\n内容第二段',
    重置密码链接: 'https://example.org/reset?a=1&b=2',
  }
  const snapshot = emailTemplateSaveSnapshot(canonical, values)
  const text = serializeTemplates([
    { ...snapshot.Item, ID: 23, Updated: 'not-exported', TemplateConfig: snapshot.TemplateConfig },
  ])
  assert.equal(JSON.parse(text).schema, templateSchema)
  const imported = parseTemplateJSON(text)[0]
  assert.equal(imported.ID, undefined)
  assert.equal(imported.Updated, undefined)
  assert.deepEqual(imported.TemplateConfig, snapshot.TemplateConfig)
  assert.equal(imported.Body, snapshot.Item.Body)
  assert.equal(imported.Subject, snapshot.Item.Subject)
  assert.ok(!text.includes('not-exported'))
})

test('editable config rejects extra metadata, non-HTML formats and rendered mismatches before import', () => {
  const entry = {
    name: '可编辑',
    format: 'EmailHTML',
    subject: '名称',
    body: '<p>名称</p>',
    editConfig: { subject: '{{产品名称}}', body: '<p>{{产品名称}}</p>', values: { 产品名称: '名称' } },
  }
  assert.equal(parseTemplateJSON(JSON.stringify([entry]))[0].TemplateConfig.Values.产品名称, '名称')
  for (const bad of [
    { ...entry, body: '<p>其他内容</p>' },
    { ...entry, format: 'HTML' },
    { ...entry, editConfig: { ...entry.editConfig, token: 'not-allowed' } },
    { ...entry, editConfig: { ...entry.editConfig, values: { 产品名称: '名称', 用户名: 'override' } } },
    { ...entry, editConfig: { ...entry.editConfig, subject: '{{产品名称}}\nBcc: nope' } },
  ])
    assert.throws(() => parseTemplateJSON(JSON.stringify([bad])), /第 1 条模板/)
  const source = {
    Kind: 'template',
    Format: 'EmailHTML',
    Label: '名称',
    Subject: '名称',
    Body: '<p>不一致</p>',
    TemplateConfig: { Subject: '{{产品名称}}', Body: '<p>{{产品名称}}</p>', Values: { 产品名称: '名称' } },
  }
  assert.throws(() => serializeTemplates([source]), /不一致/)
})

test('gradient style survives editable export and import independently of rendered HTML', () => {
  const style = {
    Mode: 'gradient',
    StartColor: '#4f46e5',
    EndColor: '#06b6d4',
    Direction: 'horizontal',
    FontSize: 26,
    Bold: true,
    Align: 'center',
  }
  const canonical = {
    Kind: 'template',
    Format: 'EmailHTML',
    Label: '渐变标题',
    Subject: '{{产品名称}} · 通知',
    Body: '<html><head><title>{{产品名称}}</title></head><body><h1>{{产品名称}}</h1><p>{{产品名称}}</p><p>{{用户名}} {{6位验证码}}</p></body></html>',
    ProductStyle: style,
  }
  const snapshot = emailTemplateSaveSnapshot(canonical, { 产品名称: '渐变标题\n第二行 👨‍👩‍👧‍👦' })
  assert.deepEqual(snapshot.TemplateConfig.ProductStyle, style)
  assert.equal(snapshot.Item.ProductStyle, undefined)
  const exported = serializeTemplates([{ ...snapshot.Item, TemplateConfig: snapshot.TemplateConfig }])
  const wire = JSON.parse(exported).templates[0]
  assert.deepEqual(wire.editConfig.productStyle, style)
  const imported = parseTemplateJSON(exported)[0]
  assert.deepEqual(imported.TemplateConfig.ProductStyle, style)
  assert.equal(imported.Body, snapshot.Item.Body)
  assert.equal(imported.Subject, snapshot.Item.Subject)
  const mismatch = JSON.parse(exported)
  mismatch.templates[0].editConfig.productStyle.StartColor = '#ff0000'
  assert.throws(() => parseTemplateJSON(JSON.stringify(mismatch)), /不一致/)
  for (const invalid of [
    { ...style, StartColor: 'red;display:none' },
    { ...style, FontSize: 999 },
    { ...style, Mode: 'script' },
  ]) {
    const bad = JSON.parse(exported)
    bad.templates[0].editConfig.productStyle = invalid
    assert.throws(() => parseTemplateJSON(JSON.stringify(bad)), /第 1 条模板/)
  }
})
