import { normalizeProductStyle, renderProductText } from './productTextStyle.js'

const bytes = (value) => new TextEncoder().encode(value).length
const control = /[\u0000-\u001f\u007f-\u009f]/u
const formatControl = /\p{Cf}/u
const multilineControl = /[\u0000-\u0009\u000b-\u001f\u007f-\u009f]/u
const normalizedLines = (value) => value.replace(/\r\n?/g, '\n')
const subjectValue = (value) => value.replace(/\n+/g, ' ')
const token = /\{\{([A-Za-z0-9_\p{Script=Han}]{1,40})\}\}/gu

// Template configuration is distinct from composing a single message. Keep the
// original placeholders and revision; preview values are UI-only until applied.
export function emailTemplateEntry(item, { builtin = false, values = {}, copyPools = null } = {}) {
  if (item?.Format !== 'EmailHTML') return { Subject: item?.Subject, Body: item?.Body, Format: item?.Format }
  const pools = copyPools ?? item.CopyPools
  return {
    Kind: 'template',
    ...(!builtin && item.ID ? { ID: item.ID, Updated: item.Updated || '' } : {}),
    Label: item.Label || 'HTML邮件模板',
    Subject: item.Subject || '',
    Body: item.Body || '',
    Format: 'EmailHTML',
    TemplateValues: { ...values },
    ...(item.ProductStyle ? { ProductStyle: { ...item.ProductStyle } } : {}),
    ...(pools && Object.keys(pools).length ? { CopyPools: { ...pools } } : {}),
  }
}

const isURLField = (name) => name === '重置密码链接' || name.endsWith('链接')
const copyCategoryPattern = /^[A-Za-z0-9_\p{Script=Han}]{1,34}$/u

export function validCopyCategory(category = '') {
  if (typeof category !== 'string') return false
  const trimmed = category.trim()
  return trimmed === '' || copyCategoryPattern.test(trimmed)
}

export function isCopyLibraryField(name = '') {
  if (name === '内容库' || name === '营销文案') return true
  if (name.startsWith('内容库_')) {
    const suffix = name.slice(4)
    return suffix.length > 0 && copyCategoryPattern.test(suffix)
  }
  if (name.startsWith('营销文案_')) {
    const suffix = name.slice(5)
    return suffix.length > 0 && copyCategoryPattern.test(suffix)
  }
  return false
}

export function copyLibraryCategory(name = '') {
  if (name.startsWith('内容库_')) return name.slice(4)
  if (name.startsWith('营销文案_')) return name.slice(5)
  return ''
}

export function copyPoolTokenName(category = '') {
  const cat = typeof category === 'string' ? category.trim() : ''
  return cat ? `内容库_${cat}` : '内容库'
}

const randomVariationPools = {
  随机主题词: [
    '更新同步',
    '新分组上线',
    '分组上新说明',
    '内容更新',
    '最新分组动态',
    '服务更新通知',
    '近期内容上新',
    '分组目录更新',
  ],
  随机问候: [
    '您好，感谢一直以来的关注，我们为您整理了最新的分组更新。',
    '你好，向您同步一条最新动态，平台刚刚上线了新的分组内容。',
    '您好，本次为您带来最新的分组上线说明，欢迎按需查阅。',
    '你好，这边同步一下近期进展，全新分组现已正式开放。',
    '您好，近期我们对分组目录做了补充与整理，新分组已经上线。',
    '你好，我们刚完成新分组的整理上架，第一时间同步给您。',
    '您好，平台刚刚新增了一批整理好的分组内容，方便您随时查看。',
    '你好，这里向您更新一条新分组上线消息，希望能为您节省查找时间。',
  ],
  随机结语: [
    '如有任何建议或问题，欢迎直接回复本邮件与我们交流。',
    '若您对新分组有任何疑问或需求，回复此邮件即可联系我们。',
    '后续我们也会持续完善分组内容，欢迎随时提出您的想法。',
    '感谢您的阅读与支持，如需进一步了解，欢迎随时邮件沟通。',
    '使用过程中如遇到任何问题，欢迎随时回复邮件，我们会尽快协助。',
    '希望这次更新能为您带来便利，有任何建议都欢迎直接回复反馈。',
    '如果您还关注其他类型的分组，也可以直接回复告诉我们。',
    '再次感谢关注，祝您工作顺利、一切顺心。',
  ],
}

export function isRandomVariationField(name) {
  return Object.hasOwn(randomVariationPools, name)
}

export function pickRandomVariation(name, random = globalThis.crypto) {
  const pool = randomVariationPools[name]
  if (!pool?.length) return ''
  if (!random?.getRandomValues) return pool[0]
  const sample = new Uint32Array(1)
  random.getRandomValues(sample)
  return pool[sample[0] % pool.length]
}

export function emailTemplateFields(item) {
  if (item?.Format !== 'EmailHTML') return []
  const source = `${item.Subject || ''}\n${item.Body || ''}`
  const names = [...new Set([...source.matchAll(token)].map((match) => match[1]))]
  if (source.includes('{{{') || source.includes('}}}') || /\{\{|\}\}/.test(source.replace(token, '')))
    throw Error('模板参数名称格式不正确，不允许空白或嵌套占位符')
  return names.map((name) => ({
    name,
    type: name === '6位验证码' ? 'code6' : isURLField(name) ? 'url' : 'text',
    multiline:
      isCopyLibraryField(name) ||
      (name !== '6位验证码' && !isURLField(name) && name !== '用户名' && !isRandomVariationField(name)),
    maxLength:
      name === '6位验证码'
        ? 6
        : isURLField(name)
          ? 2048
          : name === '产品名称'
            ? 500
            : name === '用户名' || isRandomVariationField(name)
              ? 200
              : 2000,
    maxBytes:
      name === '6位验证码'
        ? 6
        : isURLField(name)
          ? 2048
          : name === '产品名称'
            ? 2000
            : name === '用户名' || isRandomVariationField(name)
              ? 800
              : 8000,
  }))
}

export function escapeEmailHTML(value) {
  return value.replace(
    /[&<>"']/g,
    (char) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&#34;', "'": '&#39;' })[char],
  )
}

export function validEmailURL(value) {
  if (typeof value !== 'string') return false
  if (!/^https:\/\//i.test(value) || bytes(value) > 2048 || /[\s\\]/u.test(value) || control.test(value))
    return false
  try {
    const url = new URL(value)
    const decoded = decodeURIComponent(value)
    return (
      url.protocol === 'https:' &&
      !!url.hostname &&
      !url.username &&
      !url.password &&
      !control.test(decoded) &&
      !formatControl.test(decoded) &&
      !decoded.includes('\\')
    )
  } catch {
    return false
  }
}

export function applyDefaultTemplateLink(item, values = {}, defaultLink = '') {
  const base = values && typeof values === 'object' && !Array.isArray(values) ? { ...values } : {}
  const link = typeof defaultLink === 'string' ? defaultLink.trim() : ''
  if (item?.Format !== 'EmailHTML' || !link || !validEmailURL(link)) return base
  let fields
  try {
    fields = emailTemplateFields(item)
  } catch {
    return base
  }
  for (const field of fields) {
    if (field.type === 'url' && !String(base[field.name] || '').trim()) base[field.name] = link
  }
  return base
}

// Pure helpers are shared by live hints, previews and frozen save snapshots.
export function emailTemplateFieldIssue(field, raw) {
  if (typeof raw !== 'string' || !raw.trim()) return `请填写${field.name}`
  const value = field.multiline ? normalizedLines(raw) : raw
  if (
    (field.multiline ? multilineControl : control).test(value) ||
    value.includes('{{') ||
    value.includes('}}')
  )
    return `${field.name}不允许控制字符或嵌套占位符`
  if (field.type === 'code6' && !/^[0-9]{6}$/.test(value)) return '6位验证码必须为6位数字'
  if (field.type === 'url' && !validEmailURL(value))
    return `${field.name}必须为完整HTTPS地址，且不含账号、空白或控制字符`
  if ([...value].length > field.maxLength || bytes(value) > field.maxBytes)
    return `${field.name}超过长度限制（最多${field.maxLength}字 / ${field.maxBytes}字节）`
  return ''
}

export function normalizeEmailTemplateValues(item, values = {}) {
  const fields = new Map(emailTemplateFields(item).map((field) => [field.name, field]))
  return Object.fromEntries(
    Object.entries(values).map(([name, value]) => [
      name,
      typeof value === 'string' && fields.get(name)?.multiline ? normalizedLines(value) : value,
    ]),
  )
}

// Editing HTML must not erase unrelated parameter input on every keystroke.
// An unfinished placeholder is a normal intermediate typing state.
export function retainEmailTemplateValues(item, values = {}) {
  try {
    const names = new Set(
      emailTemplateFields(item)
        .filter((field) => !isAutomaticEmailField(field.name))
        .map((field) => field.name),
    )
    return Object.fromEntries(Object.entries(values).filter(([name]) => names.has(name)))
  } catch {
    return { ...values }
  }
}

export function retainEmailCopyPools(item, copyPools = {}) {
  if (!copyPools || typeof copyPools !== 'object' || Array.isArray(copyPools)) return {}
  try {
    const names = new Set(
      emailTemplateFields(item)
        .filter((field) => !isAutomaticEmailField(field.name) && field.type === 'text')
        .map((field) => field.name),
    )
    return Object.fromEntries(
      Object.entries(copyPools).filter(([name, cat]) => names.has(name) && validCopyCategory(cat)),
    )
  } catch {
    return { ...copyPools }
  }
}

export function normalizeCopyPools(item, copyPools = {}) {
  if (!copyPools) return {}
  if (typeof copyPools !== 'object' || Array.isArray(copyPools))
    throw Error('内容库绑定配置格式不正确')
  const entries = Object.entries(copyPools)
  if (!entries.length) return {}
  const staticText = new Set(
    emailTemplateFields(item)
      .filter((field) => !isAutomaticEmailField(field.name) && field.type === 'text')
      .map((field) => field.name),
  )
  const clean = {}
  for (const [name, rawCat] of entries) {
    if (!staticText.has(name)) throw Error('内容库绑定仅适用于模板中的静态文本字段')
    if (typeof rawCat !== 'string' || !validCopyCategory(rawCat))
      throw Error('内容库分类名称仅支持 1–34 位中英文、数字或下划线')
    clean[name] = rawCat.trim()
  }
  return clean
}

export function applyCopyPoolsToItem(item, copyPools = {}) {
  if (!item || item.Format !== 'EmailHTML' || !copyPools || !Object.keys(copyPools).length) return item
  const replace = (text = '') =>
    text.replace(token, (original, name) =>
      Object.hasOwn(copyPools, name) ? `{{${copyPoolTokenName(copyPools[name])}}}` : original,
    )
  return {
    ...item,
    Subject: replace(item.Subject || ''),
    Body: replace(item.Body || ''),
  }
}

// Preserve original source bytes and distinguish text from tags. Replacing the
// whole body with <br> would corrupt title text or an HTML attribute.
function replaceEmailBody(
  source = '',
  values,
  automatic = false,
  rawStyle = null,
  preserveVariables = false,
) {
  const style = normalizeProductStyle(rawStyle)
  let result = '',
    cursor = 0,
    title = false,
    head = false,
    inStyle = false,
    body = false,
    styled = false
  const markup = /<!--[\s\S]*?-->|<![^>]*>|<\/?[A-Za-z][^>"']*(?:(?:"[^"]*"|'[^']*')[^>"']*)*>/g
  const hasBody = [...source.matchAll(markup)].some((match) => /^<body(?=[\s>])/i.test(match[0]))
  const replace = (part, kind) =>
    part.replace(token, (original, name) => {
      if (automatic && isAutomaticEmailField(name)) return original
      if (style && !styled && name === '产品名称' && kind === 'text' && !head && (!hasBody || body)) {
        styled = true
        return renderProductText(
          preserveVariables ? original : values[name],
          style,
          escapeEmailHTML,
          preserveVariables,
        )
      }
      if (preserveVariables) return original
      const value = values[name]
      return escapeEmailHTML(kind === 'text' ? value : subjectValue(value)).replace(/\n/g, '<br>')
    })
  for (const match of source.matchAll(markup)) {
    const chunk = source.slice(cursor, match.index)
    if (inStyle) {
      if (/\{\{|\}\}/.test(chunk)) throw Error('HTML模板样式表不支持包含模板变量')
      result += chunk
    } else {
      result += replace(chunk, title ? 'title' : 'text')
    }
    const raw = match[0],
      tag = /^<\/?([A-Za-z][A-Za-z0-9]*)/.exec(raw)?.[1].toLowerCase()
    if ((raw.startsWith('<!--') || raw.startsWith('<!')) && /\{\{|\}\}/.test(raw))
      throw Error('模板变量不可放在注释或声明中')
    if (['script', 'textarea', 'xmp', 'iframe', 'noembed', 'noframes', 'plaintext'].includes(tag))
      throw Error('HTML模板含不支持的标签，请使用正文文字和表格布局')
    if (tag === 'style') {
      if (!head || (!/^<\/style>$/i.test(raw) && !/^<style>$/i.test(raw)))
        throw Error('HTML模板样式表仅可位于 head 内且不含属性')
      inStyle = !/^<\//.test(raw)
      result += raw
      cursor = match.index + raw.length
      continue
    }
    if (/\{\{|\}\}/.test(raw)) {
      // Only a complete link URL placeholder in a quoted anchor href is a supported attribute.
      const withoutURL =
        tag === 'a'
          ? raw.replace(/(\shref\s*=\s*)(["'])\{\{[A-Za-z0-9_\p{Script=Han}]{0,38}链接\}\}\2/giu, '$1$2$2')
          : raw
      if (/\{\{|\}\}/.test(withoutURL)) throw Error('模板变量仅可放在正文文本或完整链接 href 中')
    }
    result += replace(raw, 'tag')
    if (tag === 'title') title = !/^<\//.test(raw)
    if (tag === 'head') head = !/^<\//.test(raw)
    if (tag === 'body') body = !/^<\//.test(raw)
    cursor = match.index + raw.length
  }
  const tail = source.slice(cursor)
  if (inStyle && /\{\{|\}\}/.test(tail)) throw Error('HTML模板样式表不支持包含模板变量')
  result += inStyle ? tail : replace(tail, title ? 'title' : 'text')
  if (style && !styled) throw Error('模板正文缺少可设置样式的产品名称参数')
  return result
}

function withoutProductStyle(item) {
  const { ProductStyle: _style, ...plain } = item
  return plain
}

export function renderEmailTemplate(item, values = {}) {
  const fields = emailTemplateFields(item)
  if (!values || typeof values !== 'object' || Array.isArray(values)) throw Error('模板参数应为文本对象')
  const allowed = new Set(fields.map((field) => field.name))
  if (Object.keys(values).some((name) => !allowed.has(name))) throw Error('模板包含多余参数，请重新填写')
  values = normalizeEmailTemplateValues(item, values)
  for (const field of fields) {
    const issue = emailTemplateFieldIssue(field, values[field.name])
    if (issue) throw Error(issue)
  }
  if (control.test(item.Subject || '')) throw Error('邮件主题应为单行，不允许换行或控制字符')
  const Subject = (item.Subject || '').replace(token, (_, name) => subjectValue(values[name])),
    Body = replaceEmailBody(item.Body, values, false, item.ProductStyle)
  if (bytes(Subject) > 512 || control.test(Subject))
    throw Error('替换后的主题应为单行且不超过512字节；请缩短主题或移除主题中的参数')
  if (bytes(Body) > 65536) throw Error('替换后的正文不能超过64 KiB')
  return { ...withoutProductStyle(item), Subject, Body, Format: item.Format }
}

export function emailTemplateState(item, values) {
  try {
    const fields = emailTemplateFields(item)
    return { fields, rendered: renderEmailTemplate(item, values), issue: '' }
  } catch (error) {
    return {
      fields: (() => {
        try {
          return emailTemplateFields(item)
        } catch {
          return []
        }
      })(),
      rendered: null,
      issue: error.message,
    }
  }
}

export function isAutomaticEmailField(name) {
  return name === '用户名' || name === '6位验证码' || isRandomVariationField(name) || isCopyLibraryField(name)
}

const exampleRecipient = 'reader@example.org'
const exampleCode = '123456'
const defaultCopyExample = '【内容库随机文案示例】发送任务时，系统将为每封邮件从营销文案库自动随机抽取一条文案。'

function sampleCopyForField(fieldName, copySamples = {}) {
  if (copySamples && typeof copySamples === 'object') {
    const cat = copyLibraryCategory(fieldName)
    if (typeof copySamples[fieldName] === 'string' && copySamples[fieldName].trim())
      return copySamples[fieldName]
    if (typeof copySamples[cat] === 'string' && copySamples[cat].trim()) return copySamples[cat]
    if (cat === '' && typeof copySamples[''] === 'string' && copySamples[''].trim()) return copySamples['']
  }
  return defaultCopyExample
}

function automaticExamples(fields, copySamples = {}) {
  return Object.fromEntries(
    fields
      .filter((field) => isAutomaticEmailField(field.name))
      .map((field) => [
        field.name,
        field.name === '用户名'
          ? exampleRecipient
          : field.name === '6位验证码'
            ? exampleCode
            : isCopyLibraryField(field.name)
              ? sampleCopyForField(field.name, copySamples)
              : randomVariationPools[field.name][0],
      ]),
  )
}

// A reusable template may bind static fields, but must never consume the two
// per-recipient tokens into a shared username/code for an entire task.
export function renderEmailStaticTemplate(item, values = {}) {
  const fields = emailTemplateFields(item)
  const staticFields = fields.filter((field) => !isAutomaticEmailField(field.name))
  if (!values || typeof values !== 'object' || Array.isArray(values)) throw Error('模板参数应为文本对象')
  const allowed = new Set(staticFields.map((field) => field.name))
  if (Object.keys(values).some((name) => !allowed.has(name)))
    throw Error('自动参数不可手动覆盖，或包含多余参数')
  // Reuse the same strict type/length/URL checks, using visible examples only
  // for validation; the returned template below retains automatic tokens.
  renderEmailTemplate(item, { ...values, ...automaticExamples(fields) })
  values = normalizeEmailTemplateValues(item, values)
  const Subject = (item.Subject || '').replace(token, (original, name) =>
    isAutomaticEmailField(name) ? original : subjectValue(values[name]),
  )
  return {
    ...withoutProductStyle(item),
    Subject,
    Body: replaceEmailBody(item.Body, values, true, item.ProductStyle),
  }
}

// Saving an untouched reusable template preserves its placeholders. Once any
// static value is entered, require a complete valid set and freeze those values
// into the saved source; recipient-specific fields must remain automatic.
export function emailTemplateForSave(item, values = {}, copyPools = undefined) {
  if (item?.Kind !== 'template' || item.Format !== 'EmailHTML') return withoutProductStyle(item)
  const rawPools = copyPools === undefined ? item.CopyPools || {} : copyPools
  const pools = normalizeCopyPools(item, rawPools)
  const fields = emailTemplateFields(item)
  const allowed = new Set(
    fields.filter((field) => !isAutomaticEmailField(field.name)).map((field) => field.name),
  )
  if (!values || typeof values !== 'object' || Array.isArray(values)) throw Error('模板参数应为文本对象')
  if (Object.keys(values).some((name) => !allowed.has(name)))
    throw Error('自动参数不可手动覆盖，或包含多余参数')
  if (Object.values(values).some((value) => typeof value !== 'string')) throw Error('模板参数必须为文本')
  const filteredValues = {}
  for (const [name, value] of Object.entries(values)) {
    if (Object.hasOwn(pools, name)) {
      if (value.trim()) throw Error('已绑定内容库的字段不能同时填写手动文本')
      continue
    }
    filteredValues[name] = value
  }
  const effective = applyCopyPoolsToItem(item, pools)
  if (!Object.values(filteredValues).some((value) => value.trim())) {
    const ProductStyle = normalizeProductStyle(effective.ProductStyle)
    const saved = ProductStyle
      ? { ...withoutProductStyle(effective), Body: replaceEmailBody(effective.Body, {}, true, ProductStyle, true) }
      : withoutProductStyle(effective)
    if (ProductStyle && bytes(saved.Body) > 65536) throw Error('替换后的正文不能超过64 KiB')
    return saved
  }
  return renderEmailStaticTemplate(effective, filteredValues)
}

export function emailTemplateSaveSnapshot(item, values = {}, copyPools = undefined) {
  if (item?.Kind !== 'template' || item.Format !== 'EmailHTML') return { Item: withoutProductStyle(item) }
  const rawPools = copyPools === undefined ? item.CopyPools || {} : copyPools
  const pools = normalizeCopyPools(item, rawPools)
  const normalizedValues = normalizeEmailTemplateValues(item, values)
  const cleanValues = Object.fromEntries(
    Object.entries(normalizedValues).filter(([name]) => !Object.hasOwn(pools, name)),
  )
  const ProductStyle = normalizeProductStyle(item.ProductStyle)
  const { CopyPools: _ignored, ...cleanItem } = item
  return {
    Item: emailTemplateForSave(cleanItem, cleanValues, pools),
    TemplateConfig: {
      Subject: item.Subject,
      Body: item.Body,
      Values: cleanValues,
      ...(ProductStyle ? { ProductStyle } : {}),
      ...(Object.keys(pools).length ? { CopyPools: pools } : {}),
    },
  }
}

export function emailTemplateConfig(response) {
  const config = response?.config
  if (
    !config ||
    typeof config.Subject !== 'string' ||
    typeof config.Body !== 'string' ||
    !config.Values ||
    typeof config.Values !== 'object' ||
    Array.isArray(config.Values) ||
    Object.values(config.Values).some((value) => typeof value !== 'string')
  )
    throw Error('模板配置回执不完整，请刷新模板列表后重新打开')
  const probe = {
    Kind: 'template',
    Format: 'EmailHTML',
    Subject: config.Subject,
    Body: config.Body,
    ProductStyle: config.ProductStyle,
  }
  const pools = normalizeCopyPools(probe, config.CopyPools || {})
  // Validate source and saved static values before allowing edits; never guess
  // replacements from the visible text of an already-rendered template.
  emailTemplateForSave(probe, config.Values, pools)
  return {
    Subject: config.Subject,
    Body: config.Body,
    Values: normalizeEmailTemplateValues(
      { Format: 'EmailHTML', Subject: config.Subject, Body: config.Body },
      config.Values,
    ),
    recovered: response.recovered === true,
    ...(config.ProductStyle ? { ProductStyle: normalizeProductStyle(config.ProductStyle) } : {}),
    ...(Object.keys(pools).length ? { CopyPools: pools } : {}),
  }
}

export function emailAutomaticTemplateState(item, values = {}, copyPools = {}, copySamples = {}) {
  let fields = []
  let originalStaticFields = []
  let pools = {}
  try {
    const rawFields = emailTemplateFields(item)
    originalStaticFields = rawFields.filter((field) => !isAutomaticEmailField(field.name))
    pools = normalizeCopyPools(item, copyPools || {})
    const effective = applyCopyPoolsToItem(item, pools)
    fields = emailTemplateFields(effective)
    const cleanValues = Object.fromEntries(
      Object.entries(values || {}).filter(([name]) => !Object.hasOwn(pools, name)),
    )
    const staticRendered = renderEmailStaticTemplate(effective, cleanValues)
    return {
      fields,
      staticFields: originalStaticFields,
      unboundStaticFields: fields.filter((field) => !isAutomaticEmailField(field.name)),
      automaticFields: fields.filter((field) => isAutomaticEmailField(field.name)),
      copyPools: pools,
      staticRendered,
      rendered: renderEmailTemplate(effective, { ...cleanValues, ...automaticExamples(fields, copySamples) }),
      issue: '',
    }
  } catch (error) {
    let automaticFields = fields.filter((field) => isAutomaticEmailField(field.name))
    if (!fields.length && originalStaticFields.length) {
      fields = emailTemplateFields(item)
      automaticFields = fields.filter((field) => isAutomaticEmailField(field.name))
    }
    return {
      fields,
      staticFields: originalStaticFields,
      unboundStaticFields: fields.filter((field) => !isAutomaticEmailField(field.name)),
      automaticFields,
      copyPools: pools,
      staticRendered: null,
      rendered: null,
      issue: error.message,
    }
  }
}

// Best-effort live preview while editing: substitutes every filled safe static
// field immediately alongside automatic examples (including copy-library samples),
// keeping unfilled or invalid fields as readable {{name}} placeholders.
export function renderEmailLivePreview(item, values = {}, copyPools = {}, copySamples = {}) {
  if (item?.Format !== 'EmailHTML') return null
  let pools = {}
  try {
    pools = normalizeCopyPools(item, copyPools || {})
  } catch {
    pools = {}
  }
  const effective = applyCopyPoolsToItem(item, pools)
  let fields
  try {
    fields = emailTemplateFields(effective)
  } catch {
    return null
  }
  const safeValues =
    values && typeof values === 'object' && !Array.isArray(values)
      ? normalizeEmailTemplateValues(effective, values)
      : {}
  const merged = { ...automaticExamples(fields, copySamples) }
  for (const field of fields) {
    if (isAutomaticEmailField(field.name)) continue
    const raw = safeValues[field.name]
    if (typeof raw !== 'string' || !raw.trim()) {
      merged[field.name] = `{{${field.name}}}`
      continue
    }
    const value = field.multiline ? normalizedLines(raw) : raw
    const hasBadControl = (field.multiline ? multilineControl : control).test(value)
    const hasNested = value.includes('{{') || value.includes('}}')
    if (hasBadControl || hasNested) {
      merged[field.name] = `{{${field.name}}}`
      continue
    }
    if (field.type === 'url' && !validEmailURL(value.trim())) {
      merged[field.name] = `{{${field.name}}}`
      continue
    }
    if (field.type === 'code6' && !/^[0-9]{6}$/.test(value)) {
      merged[field.name] = `{{${field.name}}}`
      continue
    }
    merged[field.name] = field.type === 'url' ? value.trim() : value
  }
  let safeStyle = null
  try {
    safeStyle = normalizeProductStyle(effective.ProductStyle)
  } catch {
    safeStyle = null
  }
  try {
    const Subject = (effective.Subject || '').replace(token, (original, name) =>
      Object.hasOwn(merged, name) ? subjectValue(merged[name]) : original,
    )
    let Body
    try {
      Body = replaceEmailBody(effective.Body, merged, false, safeStyle)
    } catch {
      if (!safeStyle) return null
      Body = replaceEmailBody(effective.Body, merged, false, null)
    }
    return { Subject, Body }
  } catch {
    return null
  }
}

export function emailTaskParameters(item, values = {}) {
  const state = emailAutomaticTemplateState(item, values)
  if (state.issue) throw Error(state.issue)
  return {
    ...(state.staticFields.length ? { TemplateValues: { ...values } } : {}),
    ...(state.automaticFields.length ? { AutoRecipientParameters: true } : {}),
  }
}

// Task creation selects a saved, configured template. Parameter configuration
// belongs to template management, never another form inside the task dialog.
export function taskTemplateReadiness(item) {
  if (item?.Format !== 'EmailHTML') return { issue: '', parameters: {} }
  try {
    const fields = emailTemplateFields(item)
    const missing = fields.filter((field) => !isAutomaticEmailField(field.name))
    if (missing.length)
      return {
        issue: `该模板尚未配置完成，请先在模板管理保存：${missing.map((field) => field.name).join('、')}`,
        parameters: {},
      }
    return { issue: '', parameters: fields.length ? { AutoRecipientParameters: true } : {} }
  } catch (error) {
    return { issue: `该模板格式需要修正，请先在模板管理保存：${error.message}`, parameters: {} }
  }
}

export function generateEmailCode(random = globalThis.crypto) {
  if (!random?.getRandomValues) throw Error('当前环境不能生成随机验证码，请重新打开本机应用')
  const sample = new Uint32Array(1)
  // Rejection sampling avoids biased modulo while preserving leading zeros.
  do {
    random.getRandomValues(sample)
  } while (sample[0] >= 4294000000)
  return String(sample[0] % 1000000).padStart(6, '0')
}

export function renderEmailRecipientTemplate(
  item,
  values,
  recipient,
  code,
  copyPools = {},
  pickedCopies = {},
) {
  const pools = normalizeCopyPools(item, copyPools || {})
  const effective = applyCopyPoolsToItem(item, pools)
  const cleanValues = Object.fromEntries(
    Object.entries(values || {}).filter(([name]) => !Object.hasOwn(pools, name)),
  )
  const fields = emailTemplateFields(effective)
  renderEmailStaticTemplate(effective, cleanValues)
  if (
    fields.some((field) => field.name === '用户名') &&
    (!recipient || bytes(recipient) > 254 || !/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(recipient))
  )
    throw Error('请先填写当前收件人邮箱，再应用自动参数')
  const automatic = Object.fromEntries(
    fields
      .filter((field) => isAutomaticEmailField(field.name))
      .map((field) => {
        if (field.name === '用户名') return [field.name, recipient]
        if (field.name === '6位验证码') return [field.name, code]
        if (isCopyLibraryField(field.name)) {
          const cat = copyLibraryCategory(field.name)
          const picked = pickedCopies?.[field.name] || pickedCopies?.[cat] || pickedCopies?.[''] || ''
          if (!String(picked).trim())
            throw Error(
              cat
                ? `营销文案库分类「${cat}」暂无文案，请先在「内容库」添加文案`
                : '营销文案库为空，请先在「内容库」添加营销文案',
            )
          return [field.name, picked]
        }
        return [field.name, pickRandomVariation(field.name)]
      }),
  )
  return renderEmailTemplate(effective, { ...cleanValues, ...automatic })
}

export const emailPreviewCSP =
  "default-src 'none'; script-src 'none'; style-src 'unsafe-inline'; img-src data:; font-src 'none'; connect-src 'none'; media-src 'none'; frame-src 'none'; object-src 'none'; base-uri 'none'; form-action 'none'"
