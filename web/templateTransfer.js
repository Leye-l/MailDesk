import { emailTemplateConfig, emailTemplateSaveSnapshot } from './emailTemplate.js'

const bytes = (value) => new TextEncoder().encode(value).length
const controls = /[\u0000-\u001f\u007f-\u009f]/
export const templateSchema = 'maildesk.templates.v1'
export const importTemplateLimit = 100

// This file deliberately has no account fields, network calls or DOM dependencies.
// Import/export carries template content only, with optional editable source.
function editableConfig(value, item) {
  if (
    item.Format !== 'EmailHTML' ||
    !value ||
    typeof value !== 'object' ||
    Array.isArray(value) ||
    Object.keys(value).some((key) => !['subject', 'body', 'values', 'productStyle', 'copyPools'].includes(key))
  )
    throw Error('可编辑配置仅用于完整HTML，且只接受 subject、body、values、productStyle、copyPools')
  const config = emailTemplateConfig({
    config: {
      Subject: value.subject,
      Body: value.body,
      Values: value.values,
      ...(value.productStyle != null ? { ProductStyle: value.productStyle } : {}),
      ...(value.copyPools != null ? { CopyPools: value.copyPools } : {}),
    },
  })
  if (
    bytes(config.Subject) > 512 ||
    controls.test(config.Subject) ||
    !config.Body.trim() ||
    bytes(config.Body) > 65536 ||
    config.Body.includes('\u0000')
  )
    throw Error('可编辑配置的主题或正文超过限制')
  const snapshot = emailTemplateSaveSnapshot(
    {
      ...item,
      Subject: config.Subject,
      Body: config.Body,
      ...(config.ProductStyle ? { ProductStyle: config.ProductStyle } : {}),
    },
    config.Values,
    config.CopyPools || {},
  )
  if (snapshot.Item.Subject !== item.Subject || snapshot.Item.Body !== item.Body)
    throw Error('可编辑配置与邮件成品不一致，请重新导出')
  return snapshot.TemplateConfig
}

export function parseTemplateJSON(input) {
  if (typeof input !== 'string' || !input.trim()) throw Error('请选择 JSON 文件或粘贴模板 JSON')
  if (bytes(input) > 2 * 1024 * 1024) throw Error('模板文件不能超过 2 MiB')
  let source
  const text = input.replace(/^\ufeff/, '')
  try {
    source = JSON.parse(text)
  } catch (error) {
    const position = /position (\d+)/.exec(error.message)
    const line = position ? text.slice(0, Number(position[1])).split('\n').length : null
    throw Error(line ? `JSON 第 ${line} 行格式不正确，请检查逗号和引号` : 'JSON 格式不正确，请检查逗号和引号')
  }
  const rows = Array.isArray(source) ? source : source?.templates
  if (!Array.isArray(source) && source?.schema !== templateSchema)
    throw Error('请使用 MailDesk 模板导出文件，或包含 name、subject、body、format 的数组')
  if (!Array.isArray(rows) || rows.length === 0) throw Error('文件中没有模板')
  if (rows.length > importTemplateLimit) throw Error(`一次最多导入 ${importTemplateLimit} 个模板`)
  return rows.map((row, index) => {
    const fail = (message) => {
      throw Error(`第 ${index + 1} 条模板：${message}`)
    }
    if (!row || typeof row !== 'object' || Array.isArray(row)) fail('应为模板对象')
    if (Object.keys(row).some((key) => !['name', 'subject', 'body', 'format', 'editConfig'].includes(key)))
      fail('只接受 name、subject、body、format，不接受账号、授权或其他字段')
    if (
      typeof row.name !== 'string' ||
      typeof row.body !== 'string' ||
      (row.subject !== undefined && typeof row.subject !== 'string')
    )
      fail('名称、主题和正文必须为文本')
    const name = row.name.trim(),
      subject = row.subject || '',
      body = row.body
    const format = row.format === undefined ? 'Text' : row.format
    if (!name || [...name].length > 24 || bytes(name) > 80 || controls.test(name) || name.includes('----'))
      fail('名称应为 1–24 字，且不含控制字符或四连字符')
    if (bytes(subject) > 512 || controls.test(subject)) fail('主题应为单行且不超过 512 字节')
    if (!body.trim() || bytes(body) > 65536 || body.includes('\u0000'))
      fail('正文不能为空，且不能超过 64 KiB')
    if (!['Text', 'HTML', 'EmailHTML'].includes(format)) fail('format 只能为 Text、HTML 或 EmailHTML')
    const item = {
      Kind: 'template',
      Label: name,
      Subject: subject,
      Body: body,
      Format: format,
      Sender: '',
      Recipient: '',
    }
    if (row.editConfig !== undefined) {
      try {
        item.TemplateConfig = editableConfig(row.editConfig, item)
      } catch (error) {
        fail(error.message)
      }
    }
    return item
  })
}

export function serializeTemplates(items) {
  return JSON.stringify(
    {
      schema: templateSchema,
      exportedAt: new Date().toISOString(),
      templates: items.map((item) => ({
        name: item.Label,
        subject: item.Subject,
        body: item.Body,
        format: item.Format || 'Text',
        ...(item.TemplateConfig
          ? {
              editConfig: (() => {
                const config = item.TemplateConfig
                const wire = {
                  subject: config.Subject,
                  body: config.Body,
                  values: config.Values,
                  ...(config.ProductStyle ? { productStyle: config.ProductStyle } : {}),
                  ...(config.CopyPools && Object.keys(config.CopyPools).length
                    ? { copyPools: config.CopyPools }
                    : {}),
                }
                editableConfig(wire, item)
                return wire
              })(),
            }
          : {}),
      })),
    },
    null,
    2,
  )
}
