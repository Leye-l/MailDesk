const text = (value) => (typeof value === 'string' ? value.trim() : '')

// QQ provenance is explicit server data, never inferred from a customer's email.
// Keep identifiers as strings so large QQ / group IDs do not lose precision.
export function customerQQProfile(row) {
  const profile = row?.qqProfile
  if (!profile || typeof profile.qq !== 'string' || !/^[1-9]\d*$/.test(profile.qq)) return null
  const groups = Array.isArray(profile.groups)
    ? profile.groups
        .filter((group) => group && typeof group.id === 'string' && /^[1-9]\d*$/.test(group.id))
        .map((group) => ({
          id: group.id,
          name: text(group.name),
          role: { owner: '群主', admin: '管理员', member: '成员' }[group.role] || '',
        }))
    : []
  return {
    qq: profile.qq,
    nickname: text(profile.nickname),
    card: text(profile.card),
    qqLevel: Number.isInteger(profile.qqLevel) && profile.qqLevel >= 0 ? profile.qqLevel : null,
    levelCheckedAt: text(profile.levelCheckedAt),
    levelSource: { fresh: '实际查询', cache: '使用缓存' }[profile.levelSource] || '来源未记录',
    groups,
    firstSeen: text(profile.firstSeen),
    lastSeen: text(profile.lastSeen),
    candidateEmail: text(row.email).toLowerCase() === `${profile.qq}@qq.com`,
  }
}

export function customerDisplayName(row) {
  const profile = customerQQProfile(row)
  return text(row?.name) || profile?.nickname || profile?.card || '未填写姓名'
}

// Attempts is the actual submission count, not the accepted count. Unknown
// counters must stay unknown instead of being normalized to a fictitious zero.
export function customerAttemptCount(row) {
  const count = row?.delivery?.attempts
  return Number.isSafeInteger(count) && count >= 0 ? String(count) : '—'
}

// Delete accepts only the optimistic-concurrency identity. Never serialize a
// display row: qqView and any future presentation-only fields are not API data.
export function customerDeleteRows(rows) {
  return rows.map(({ id, updated }) => ({ id, updated }))
}

export function qqCustomerGroup(value) {
  const group = text(value) || 'QQ群成员'
  if ([...group].length > 24) throw Error('客户分组最多 24 个字符')
  if (new TextEncoder().encode(group).length > 80) throw Error('客户分组的 UTF-8 长度最多 80 字节')
  return group
}

export function qqCustomerSaveReceipt(value) {
  if (!value || typeof value.batchID !== 'string' || !value.batchID || !text(value.savedAt)) return null
  if (!['added', 'updated', 'total'].every((key) => Number.isInteger(value[key]) && value[key] >= 0))
    return null
  if (value.added + value.updated !== value.total) return null
  return {
    batchID: value.batchID,
    added: value.added,
    updated: value.updated,
    total: value.total,
    savedAt: value.savedAt,
  }
}
