// Source provenance uses stable QQ group identifiers, never customer labels or
// the numeric portion of an email. Keep IDs lossless through every UI/payload.
export function validSourceQQGroupID(value) {
  return typeof value === 'string' && /^[1-9]\d{0,18}$/.test(value) && BigInt(value) <= 9223372036854775807n
}

export function sourceQQGroups(value) {
  if (!Array.isArray(value)) return []
  const seen = new Set()
  return value.flatMap((group) => {
    if (!group || !validSourceQQGroupID(group.id) || seen.has(group.id)) return []
    seen.add(group.id)
    return [
      {
        id: group.id,
        name: typeof group.name === 'string' ? group.name.trim() : '',
        ...(Number.isSafeInteger(group.count) && group.count >= 0 ? { count: group.count } : {}),
      },
    ]
  })
}

export function sourceQQGroupName(group) {
  return group?.name?.trim() || (validSourceQQGroupID(group?.id) ? 'QQ群 ' + group.id : '—')
}

export function sourceQQGroupLabel(group) {
  return `${sourceQQGroupName(group)} · 群号 ${group.id}${Number.isSafeInteger(group.count) ? ` · ${group.count} 位客户` : ''}`
}

export function customerSourceQQGroups(row) {
  const qq = row?.qqProfile?.qq
  return typeof qq === 'string' && /^[1-9]\d*$/.test(qq) ? sourceQQGroups(row.qqProfile.groups) : []
}

export function taskSourceQQGroup(form) {
  return form.TargetMode === 'sourceQQ' && validSourceQQGroupID(form.SourceQQGroupID)
    ? form.SourceQQGroupID
    : ''
}

export function frozenSourceQQGroup(rules) {
  return validSourceQQGroupID(rules?.sourceQQGroupID)
    ? {
        id: rules.sourceQQGroupID,
        name: typeof rules.sourceQQGroupName === 'string' ? rules.sourceQQGroupName : '',
      }
    : null
}
