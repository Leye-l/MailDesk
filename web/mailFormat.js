import DOMPurify from 'dompurify'
export function isWebLink(input) {
  if (!input || input.length > 2048 || !/^https:\/\//i.test(input) || /[\s\\]/.test(input)) return false
  try {
    const u = new URL(input)
    return u.protocol === 'https:' && u.hostname !== '' && !u.username && !u.password && u.href.length <= 2048
  } catch {
    return false
  }
}
const purifier = DOMPurify(window)
purifier.addHook('afterSanitizeAttributes', (node) => {
  if (node.tagName === 'A') {
    if (!isWebLink(node.getAttribute('href'))) {
      node.removeAttribute('href')
      return
    }
    node.setAttribute('rel', 'noopener noreferrer')
    node.setAttribute('target', '_blank')
  }
})
export function clean(html) {
  return purifier.sanitize(html || '', {
    ALLOWED_TAGS: [
      'p',
      'br',
      'strong',
      'em',
      's',
      'u',
      'a',
      'h2',
      'h3',
      'code',
      'li',
      'ul',
      'ol',
      'blockquote',
      'hr',
    ],
    ALLOWED_ATTR: ['href'],
    ALLOW_DATA_ATTR: false,
    ALLOW_ARIA_ATTR: false,
  })
}
// Clipboard HTML often uses div for each line. Normalize in an inert template
// before the usual allowlist strips those boundaries. Never attach raw nodes.
export function clipboardHTML(html) {
  const t = document.createElement('template')
  t.innerHTML = html
  const names = { DIV: 'p', B: 'strong', I: 'em', STRIKE: 's' }
  for (const node of t.content.querySelectorAll('div,b,i,strike')) {
    // Wrapper divs around existing blocks are unwrapped by clean().
    if (
      node.tagName === 'DIV' &&
      [...node.children].some((child) => child.matches('div,p,h2,h3,ul,ol,blockquote,hr'))
    )
      continue
    const replacement = t.content.ownerDocument.createElement(names[node.tagName])
    while (node.firstChild) replacement.append(node.firstChild)
    node.replaceWith(replacement)
  }
  return clean(t.innerHTML)
}
export function htmlOf(i) {
  if (i.Format === 'EmailHTML') return i.Body || ''
  if (i.Format === 'HTML') return clean(i.Body)
  return (i.Body || '')
    .split(/\r\n?|\n/)
    .map((line) => {
      const p = document.createElement('p')
      p.textContent = line
      return p.outerHTML
    })
    .join('')
}
export function textOf(i) {
  if (i.Format !== 'HTML' && i.Format !== 'EmailHTML') return i.Body || ''
  const t = document.createElement('template')
  t.innerHTML = i.Format === 'EmailHTML' ? i.Body || '' : clean(i.Body)
  for (const node of t.content.querySelectorAll('style,script,head,title,meta,link')) node.remove()
  for (const line of t.content.querySelectorAll('p,br,h2,h3,hr')) line.after(document.createTextNode('\n'))
  return (t.content.textContent || '').replace(/\n$/, '')
}
export const allowedFiles = '.txt,.csv,.pdf,.png,.jpg,.jpeg,.docx,.xlsx,.pptx'
export const tooLarge = '附件合计最多 2 MiB'
export function sizeOf(file) {
  const s = file.Content
  return Math.floor((s.length * 3) / 4) - (s.endsWith('==') ? 2 : s.endsWith('=') ? 1 : 0)
}
export async function readAttachments(previous, list) {
  const output = [...previous]
  if (previous.length + list.length > 5) throw Error('最多添加 5 个附件')
  let bytes = previous.reduce((a, f) => a + sizeOf(f), 0)
  for (const f of list) {
    if (!allowedFiles.split(',').includes('.' + f.name.split('.').pop().toLowerCase()))
      throw Error('支持 PDF、Office 文档、TXT、CSV、JPG 和 PNG 文件')
    if (!f.size) throw Error('请移除空文件：' + f.name)
    if (output.some((i) => i.Name.toLowerCase() === f.name.toLowerCase())) throw Error('附件重名：' + f.name)
    bytes += f.size
    if (bytes > 2097152) throw Error(tooLarge)
    const data = await new Promise((ok, fail) => {
      const reader = new FileReader()
      reader.onload = () => ok(reader.result.slice(reader.result.indexOf(',') + 1))
      reader.onabort = reader.onerror = () => fail(Error('无法读取附件，请重新选择'))
      reader.readAsDataURL(f)
    })
    output.push({ Name: f.name, Content: data })
  }
  return output
}
