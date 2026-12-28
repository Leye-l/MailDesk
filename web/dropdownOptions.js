import { sourceQQGroups, sourceQQGroupName, validSourceQQGroupID } from './sourceQQGroups.js'

// Presentation-only option builders preserve the exact business identifier.
// In particular, QQ group names are never substituted for group IDs and
// template IDs stay numeric when a custom menu replaces a native select.
export function namedMenuOptions(values, emptyLabel = '') {
  const seen = new Set()
  const options = []
  if (emptyLabel) options.push({ value: '', label: emptyLabel })
  for (const value of Array.isArray(values) ? values : []) {
    if (typeof value !== 'string' || !value || seen.has(value)) continue
    seen.add(value)
    options.push({ value, label: value })
  }
  return options
}

export function sourceGroupMenuOptions(groups, selectedID = '', includeAll = false) {
  const sources = sourceQQGroups(groups)
  const options = sources.map((source) => ({
    value: source.id,
    label: sourceQQGroupName(source),
    description: '群号 ' + source.id,
    ...(Number.isSafeInteger(source.count) ? { meta: source.count + ' 位客户' } : {}),
  }))
  if (validSourceQQGroupID(selectedID) && !sources.some((source) => source.id === selectedID))
    options.unshift({
      value: selectedID,
      label: '所选群 ' + selectedID,
      description: '暂无成员，请重新选择来源群',
      meta: '暂无成员',
      disabled: true,
    })
  if (includeAll) options.unshift({ value: '', label: '全部来源群' })
  return options
}

export function templateMenuOptions(templates) {
  return (Array.isArray(templates) ? templates : []).flatMap((template) => {
    if (!template || !Number.isSafeInteger(template.ID) || template.ID < 1) return []
    return [
      {
        value: template.ID,
        label: typeof template.Label === 'string' && template.Label.trim() ? template.Label : '未命名模板',
        description:
          typeof template.Subject === 'string' && template.Subject
            ? '主题：' + template.Subject
            : '未设置主题',
      },
    ]
  })
}
