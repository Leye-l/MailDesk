// Only fixed, validated presentation values may enter a generated email.
// Inline per-cluster colors work without background-clip or transparent text.
export const defaultProductStyle = Object.freeze({
  Mode: 'gradient',
  StartColor: '#4f46e5',
  EndColor: '#a855f7',
  Direction: 'horizontal',
  FontSize: 24,
  Bold: true,
  Align: 'center',
})

export const productStylePresets = Object.freeze([
  { name: '蓝紫渐变', start: '#4f46e5', end: '#a855f7' },
  { name: '青蓝渐变', start: '#0891b2', end: '#2563eb' },
  { name: '橙红渐变', start: '#ea580c', end: '#db2777' },
])

export function normalizeProductStyle(style) {
  if (style == null) return null
  const names = ['Mode', 'StartColor', 'EndColor', 'Direction', 'FontSize', 'Bold', 'Align']
  if (
    typeof style !== 'object' ||
    Array.isArray(style) ||
    Object.keys(style).some((key) => !names.includes(key)) ||
    names.some((key) => !Object.hasOwn(style, key))
  )
    throw Error('产品名称样式配置不完整，请重新选择文字样式')
  if (!['solid', 'gradient'].includes(style.Mode)) throw Error('请选择原样、纯色或渐变样式')
  if (typeof style.StartColor !== 'string' || !/^#[0-9a-f]{6}$/i.test(style.StartColor))
    throw Error('起始颜色须为 # 加 6 位十六进制颜色，例如 #4f46e5')
  if (typeof style.EndColor !== 'string' || !/^#[0-9a-f]{6}$/i.test(style.EndColor))
    throw Error('结束颜色须为 # 加 6 位十六进制颜色，例如 #a855f7')
  if (!['horizontal', 'vertical', 'diagonal'].includes(style.Direction)) throw Error('请选择有效的渐变方向')
  if (!Number.isInteger(style.FontSize) || style.FontSize < 12 || style.FontSize > 48)
    throw Error('标题字号须为 12–48 的整数')
  if (typeof style.Bold !== 'boolean') throw Error('标题加粗选项无效')
  if (!['left', 'center', 'right'].includes(style.Align)) throw Error('请选择有效的标题对齐方式')
  return { ...style, StartColor: style.StartColor.toLowerCase(), EndColor: style.EndColor.toLowerCase() }
}

export function productStyleIssue(style) {
  try {
    normalizeProductStyle(style)
    return ''
  } catch (error) {
    return error.message
  }
}

// Keep combining marks, emoji modifiers/ZWJ sequences and flag pairs together.
// The backend uses this exact limited algorithm, not platform ICU segmentation.
export function productTextClusters(value) {
  const result = []
  let join = false,
    regional = 0
  for (const char of value) {
    const code = char.codePointAt(0)
    const ri = code >= 0x1f1e6 && code <= 0x1f1ff
    const extend =
      /\p{M}/u.test(char) ||
      (code >= 0xfe00 && code <= 0xfe0f) ||
      (code >= 0xe0100 && code <= 0xe01ef) ||
      (code >= 0x1f3fb && code <= 0x1f3ff)
    if (result.length && (extend || code === 0x200d || join || (ri && regional % 2 === 1)))
      result[result.length - 1] += char
    else result.push(char)
    join = code === 0x200d
    regional = ri ? regional + 1 : 0
  }
  return result
}

function interpolate(start, end, position) {
  return (
    '#' +
    [1, 3, 5]
      .map((offset) => {
        const a = parseInt(start.slice(offset, offset + 2), 16),
          b = parseInt(end.slice(offset, offset + 2), 16)
        return Math.floor(a + (b - a) * position + 0.5)
          .toString(16)
          .padStart(2, '0')
      })
      .join('')
  )
}

export function renderProductText(value, rawStyle, escape, unresolved = false) {
  const style = normalizeProductStyle(rawStyle)
  const wrapper = `display:block;color:${style.StartColor};font-size:${style.FontSize}px;font-weight:${style.Bold ? 700 : 400};text-align:${style.Align};line-height:1.5`
  let content
  if (style.Mode === 'solid' || unresolved) content = escape(value).replace(/\n/g, '<br>')
  else {
    const lines = value.split('\n')
    content = lines
      .map((line, lineIndex) => {
        const clusters = productTextClusters(line)
        return clusters
          .map((cluster, index) => {
            const h = clusters.length > 1 ? index / (clusters.length - 1) : 0
            const v = lines.length > 1 ? lineIndex / (lines.length - 1) : 0
            const position =
              style.Direction === 'vertical'
                ? v
                : style.Direction === 'diagonal' && lines.length > 1
                  ? (h + v) / 2
                  : h
            return `<span style="color:${interpolate(style.StartColor, style.EndColor, position)}">${escape(cluster)}</span>`
          })
          .join('')
      })
      .join('<br>')
  }
  return `<span style="${wrapper}">${content}</span>`
}
