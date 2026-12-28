export const customerDeliveryFilters = [
  { value: '', label: '全部发送记录' },
  { value: 'none', label: '无提交记录' },
  { value: 'accepted', label: '有已接受记录' },
  { value: 'attempted', label: '有提交记录' },
  { value: 'unknown', label: '有待核对记录' },
  { value: 'failed', label: '有未接受记录' },
  { value: 'sending', label: '正在提交' },
  { value: 'queued', label: '任务中待发送' },
]

export const customerDeliveryStates = {
  accepted: '已接受',
  rejected: '未接受',
  unauthorized: '未获授权',
  throttled: '服务限流',
  unknown: '待核对',
  sending: '提交中',
  pending: '待发送',
  queued: '待发送',
  reported: '人工已核对',
}

export function deliveryStats(row) {
  const source = row?.delivery || {}
  const count = (key) => Math.max(0, Number(source[key]) || 0)
  return {
    ...source,
    attempts: count('attempts'),
    accepted: count('accepted'),
    failed: count('failed'),
    unknown: count('unknown'),
    sending: count('sending'),
    queued: count('queued'),
  }
}

export function deliveryBadge(row) {
  const stats = deliveryStats(row)
  if (stats.accepted) return { text: `已接受 ${stats.accepted} 次`, tone: 'accepted' }
  if (stats.sending) return { text: '正在提交', tone: 'sending' }
  if (stats.attempts)
    return { text: `已提交 ${stats.attempts} 次`, tone: stats.unknown ? 'unknown' : 'failed' }
  if (stats.queued) return { text: '任务待发送', tone: 'queued' }
  return { text: '无发送记录', tone: 'none' }
}

export function deliveryBreakdown(row) {
  const stats = deliveryStats(row)
  const parts = []
  if (stats.attempts) parts.push(`共提交 ${stats.attempts} 次`)
  if (stats.failed) parts.push(`未接受 ${stats.failed}`)
  if (stats.unknown) parts.push(`待核对 ${stats.unknown}`)
  if (stats.sending) parts.push(`提交中 ${stats.sending}`)
  if (stats.queued) parts.push(`待发送 ${stats.queued}`)
  return parts.join(' · ') || '当前本机没有提交记录'
}
