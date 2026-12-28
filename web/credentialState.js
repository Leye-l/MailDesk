export function renewableLogin(info) {
  if (!info || info.mode === 'smtp' || info.mode === 'access') return false
  return info.renewable ?? info.refreshable ?? false
}

export function loginNeedsAction(info) {
  if (!info || info.state === 'none') return false
  return (
    info.state === 'reauth' ||
    info.renewState === 'reauth' ||
    ((info.state === 'expired' || info.renewState === 'expired') && !renewableLogin(info))
  )
}

export function loginStateLabel(info) {
  if (!info || info.state === 'none') return '未连接授权'
  if (info.state === 'reauth' || info.renewState === 'reauth') return '需要重新授权'
  if (info.mode === 'smtp') return 'SMTP 授权码已连接'
  if (info.transient || info.renewState === 'transient') return '暂时未续期 · 稍后重试'
  if (info.state === 'expired' || info.renewState === 'expired') {
    return renewableLogin(info) ? '访问令牌到期 · 可续期' : '访问令牌到期 · 需重新授权'
  }
  return renewableLogin(info) ? '可续期授权' : '仅 Access Token · 不可续期'
}

export function renewalLabel(info) {
  if (!info || info.state === 'none') return '连接后显示续期计划'
  if (info.mode === 'smtp') return '授权码没有 OAuth 续期；撤销或失效后需更新'
  if (!renewableLogin(info)) return '没有可用刷新授权，到期后需重新授权'
  if (loginNeedsAction(info)) return '续期已停止，请重新授权'
  return info.autoRenew ? '程序运行时自动续期' : '可续期，尚未启用后台续期'
}

export function retentionLabel(info) {
  if (!info || info.state === 'none') return '尚未保存授权'
  return info.persisted ? '已在本机加密保存 · 重启可恢复' : '仅本次运行 · 退出后需重新连接'
}

export function accountTokenLabel(info) {
  if (!info || info.state === 'none') return '未连接授权'
  if (loginNeedsAction(info)) return loginStateLabel(info)
  const storage = info.persisted ? '本机已保存' : '仅本次'
  if (info.mode === 'smtp') return `SMTP · ${storage}`
  if (info.transient || info.renewState === 'transient') return `${storage} · 续期暂未完成`
  if (info.state === 'expired') return `${storage} · ${loginStateLabel(info)}`
  return `${storage} · ${renewableLogin(info) ? (info.autoRenew ? '自动续期' : '可续期') : '仅访问令牌'}`
}

// Connection state and restart retention are separate dimensions. A check
// timestamp is historical evidence, not another copy of the connection badge.
export function accountConnectionLabel(info) {
  if (!info || info.state === 'none') return '未连接授权'
  if (loginNeedsAction(info)) return loginStateLabel(info)
  if (info.mode === 'smtp') return info.persisted ? 'SMTP · 已保存' : 'SMTP · 本次'
  if (info.transient || info.renewState === 'transient') return '续期暂未完成'
  if (info.state === 'expired' || info.renewState === 'expired') return '访问令牌到期 · 可续期'
  return renewableLogin(info) ? (info.autoRenew ? '自动续期' : '可续期授权') : '仅访问令牌 · 不可续期'
}

export function accountStorageLabel(info) {
  if (!info || info.state === 'none') return '未保留登录'
  return info.persisted ? '本机加密保存' : '仅本次运行'
}

export function accountPageSummary(items = [], sessions = {}, checks = {}) {
  const result = { visible: items.length, stored: 0, renewable: 0, attention: 0, checked: 0 }
  for (const row of items) {
    const info = sessions?.[row.ID]
    const connected = !!info && info.state !== 'none'
    if (connected && info.persisted) result.stored++
    if (connected && renewableLogin(info) && !loginNeedsAction(info)) result.renewable++
    if (!connected || loginNeedsAction(info)) result.attention++
    if (checks?.[row.ID]) result.checked++
  }
  return result
}

export function accountSelection(items = [], selectedIDs = []) {
  const selected = new Set(selectedIDs)
  const rows = items.filter((row) => selected.has(row.ID))
  return {
    rows,
    count: rows.length,
    all: items.length > 0 && rows.length === items.length,
    partial: rows.length > 0 && rows.length < items.length,
  }
}

export function formatAccountCount(value) {
  const number = Number(value)
  return new Intl.NumberFormat('zh-CN').format(Number.isFinite(number) ? Math.max(0, Math.floor(number)) : 0)
}
