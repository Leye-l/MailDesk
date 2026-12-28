export const qqRosterStates = {
  queued: '等待拉取',
  running: '正在拉取',
  cancelling: '正在取消',
  cancelled: '已取消',
  failed: '拉取未完成',
  completed: '快照已就绪',
}

// Non-secret page state survives workspace navigation only in this app process.
// Never put the OneBot token or endpoint credentials here or in browser storage.
export const qqRosterViewMemory = { value: null }

export function qqRestoredState(data) {
  if (data?.connected === false) return null
  if (
    data?.connected !== true ||
    !data.connectionID ||
    !data.identity?.userID ||
    !Array.isArray(data.groups)
  ) {
    throw Error('本机 QQ 连接状态未确认')
  }
  const connection = {
    connected: true,
    connectionID: data.connectionID,
    identity: { userID: data.identity.userID, nickname: data.identity.nickname || '' },
    groups: data.groups,
  }
  const job = data.job || null
  if (
    job &&
    (!job.jobID || job.connectionID !== data.connectionID || !Object.hasOwn(qqRosterStates, job.state))
  ) {
    throw Error('本机 QQ 读取状态已变化')
  }
  return { connection, groups: data.groups, job }
}

export function qqRosterActive(state) {
  return ['queued', 'running', 'cancelling'].includes(state)
}

export function qqMinimumLevel(enabled, value) {
  if (!enabled) return 0
  if ((typeof value !== 'number' && typeof value !== 'string') || !/^\d+$/.test(String(value).trim())) {
    throw Error('最低QQ账号等级应为 1 到 999 的整数')
  }
  const level = Number(value)
  if (!Number.isInteger(level) || level < 1 || level > 999) throw Error('最低QQ账号等级应为 1 到 999 的整数')
  return level
}

export const qqLevelWorkerLimits = Object.freeze({ min: 1, max: 32, default: 2 })

export function qqLevelWorkers(value) {
  if ((typeof value !== 'number' && typeof value !== 'string') || !/^[0-9]+$/.test(String(value)))
    throw Error('等级查询并发数应为 1 到 32 的整数')
  const workers = Number(value)
  if (!Number.isInteger(workers) || workers < qqLevelWorkerLimits.min || workers > qqLevelWorkerLimits.max)
    throw Error('等级查询并发数应为 1 到 32 的整数')
  return workers
}

export function qqLevelStateLabel(state) {
  return (
    {
      pending: '等级待核对 · 不代表通过',
      passed: '符合本次等级门槛',
      below: '低于本次门槛',
      unknown: '等级未知 · 已排除',
      unfiltered: '本次未启用等级过滤',
    }[state] || '等级状态未记录'
  )
}

export function qqLevelSourceLabel(source) {
  return { fresh: '本次查询', cache: '使用缓存' }[source] || '无等级查询记录'
}

export function qqPreviewAvailable(job) {
  return (
    qqRosterActive(job?.state) &&
    qqFrozenLevel(job?.options) > 0 &&
    Number(job?.totalGroups) > 0 &&
    Number(job?.completedGroups) >= Number(job?.totalGroups)
  )
}

export function qqPreviewRevision(job) {
  return JSON.stringify([
    job?.connectionID,
    job?.jobID,
    job?.completedGroups,
    job?.levelTotal,
    job?.levelChecked,
    job?.cacheHits,
    job?.freshChecks,
    job?.pendingLevel,
    job?.excludedLowLevel,
    job?.unknownLevel,
  ])
}

export function qqRefilterReason(options, minimum, canRefilterLevels) {
  const original = qqFrozenLevel(options)
  if (original === null) return '此快照未保存完整等级核对信息，请重新提取后筛选。'
  const evaluated = typeof canRefilterLevels === 'boolean' ? canRefilterLevels : original > 0
  if (!evaluated && minimum > 0) return '此快照未查询 QQ 账号等级，请重新提取后启用等级过滤。'
  return ''
}

export function qqLevelLabel(value) {
  return typeof value === 'number' && Number.isInteger(value) && value >= 0
    ? `QQ账号等级 ${value}`
    : 'QQ账号等级未核对'
}

export function qqProgress(checked, total) {
  const done = Number(checked),
    count = Number(total)
  return Number.isFinite(done) && Number.isFinite(count) && count > 0
    ? Math.min(100, Math.max(0, (done * 100) / count))
    : 0
}

export function qqFrozenLevel(options) {
  if (
    !options ||
    !Number.isInteger(options.minimumQQLevel) ||
    options.minimumQQLevel < 0 ||
    options.minimumQQLevel > 999
  )
    return null
  return options.minimumQQLevel
}

export function qqJobGroupSelection(job, groups) {
  const ids = job?.groupIDs || job?.options?.groupIDs || []
  const available = new Set(groups.map((group) => String(group.groupID)))
  return [...new Set(ids.map(String))].filter((id) => available.has(id))
}

export function qqPreserveDraft(previousConnectionID, previousJobID, restored) {
  return (
    !!previousConnectionID &&
    !!previousJobID &&
    restored?.connection?.connectionID === previousConnectionID &&
    restored?.job?.jobID === previousJobID
  )
}

export function qqGroupSelection(selected, groups) {
  const wanted = new Set(selected)
  const ids = groups.map((group) => String(group.groupID ?? group.id))
  const count = ids.filter((id) => wanted.has(id)).length
  return { count, all: ids.length > 0 && count === ids.length, partial: count > 0 && count < ids.length }
}

export function filterQQGroups(groups, query, fetchFilter = 'all') {
  const needle = (query || '').trim().toLocaleLowerCase()
  const matched = groups.filter((group) => {
    if (fetchFilter === 'unfetched' && group.fetched) return false
    if (fetchFilter === 'fetched' && !group.fetched) return false
    return `${group.groupID ?? group.id} ${group.name}`.toLocaleLowerCase().includes(needle)
  })
  // Always surface unfetched (new) groups ahead of already-fetched groups.
  const unfetched = []
  const fetched = []
  for (const group of matched) {
    if (group.fetched) fetched.push(group)
    else unfetched.push(group)
  }
  return [...unfetched, ...fetched]
}

export function qqGroupFetchCounts(groups) {
  let unfetched = 0
  let fetched = 0
  for (const group of groups || []) {
    if (group?.fetched) fetched++
    else unfetched++
  }
  return { total: unfetched + fetched, unfetched, fetched }
}

export function qqUnfetchedGroupIDs(groups) {
  return (groups || [])
    .filter((group) => group && !group.fetched)
    .map((group) => String(group.groupID ?? group.id))
}

export function qqPreviewFingerprint(snapshotKey, group, accepted) {
  return JSON.stringify([snapshotKey || '', group.trim(), accepted === true])
}

export function qqCustomerPreviewValid(preview, expectedScope, currentScope, accepted) {
  return (
    !!preview &&
    accepted === true &&
    expectedScope === currentScope &&
    Array.isArray(preview.invalid) &&
    preview.invalid.length === 0 &&
    !!preview.previewKey
  )
}

export function qqDownload(result) {
  const types = ['text/csv', 'text/plain', 'application/json']
  if (
    !result ||
    typeof result.content !== 'string' ||
    typeof result.filename !== 'string' ||
    !types.some((type) => result.mime?.split(';')[0] === type)
  )
    throw Error('导出文件回执无效，请重试')
  const filename = result.filename.replace(/[\\/:*?"<>|\u0000-\u001f]/g, '_').slice(0, 160)
  if (!filename) throw Error('导出文件名无效')
  return { filename, mime: result.mime, content: result.content }
}

export function qqCount(value) {
  const count = Number(value)
  return new Intl.NumberFormat('zh-CN').format(Number.isFinite(count) ? Math.max(0, Math.floor(count)) : 0)
}
