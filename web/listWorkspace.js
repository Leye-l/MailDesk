// Selection always describes visible records, never an implied cross-page set.
export function retainVisibleSelection(selected, rows, key = 'id') {
  const visible = new Set(rows.map((row) => row[key]))
  return [...new Set(selected)].filter((id) => visible.has(id))
}

export function pageSelection(selected, rows, key = 'id') {
  const count = retainVisibleSelection(selected, rows, key).length
  return { count, all: rows.length > 0 && count === rows.length, partial: count > 0 && count < rows.length }
}

export function customerListScope({
  query = '',
  group = '',
  provider = '',
  deliveryStatus = '',
  sourceQQGroupID = '',
  page = 1,
}) {
  return JSON.stringify([query.trim(), group, provider, deliveryStatus, sourceQQGroupID, page])
}

export const taskStatusFilters = [
  { value: '', label: '全部状态' },
  { value: 'draft', label: '待启动' },
  { value: 'running', label: '运行中' },
  { value: 'pausing', label: '正在暂停' },
  { value: 'paused', label: '已暂停' },
  { value: 'interrupted', label: '已中断' },
  { value: 'cancelling', label: '正在取消' },
  { value: 'cancelled', label: '已取消' },
  { value: 'completed', label: '已完成' },
]
