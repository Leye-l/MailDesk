import { validSourceQQGroupID } from './sourceQQGroups.js'

export const taskStateNames = {
  draft: '待启动',
  running: '运行中',
  pausing: '正在暂停',
  paused: '已暂停',
  cancelling: '正在取消',
  cancelled: '已取消',
  completed: '已完成',
  interrupted: '已中断',
}

export const taskDeliveryNames = {
  pending: '待发送',
  sending: '提交中',
  accepted: '已接受',
  rejected: '未接受',
  unauthorized: '未获授权',
  throttled: '服务限流',
  unknown: '待核对',
}

export const taskLevelOrders = [
  { value: 'level_desc', label: '等级从高到低' },
  { value: 'level_asc', label: '等级从低到高' },
]

export const taskSentPolicies = [
  { value: 'unsent', label: '不重复发送（仅未提交客户）' },
  { value: 'include', label: '包含已发送客户（允许重发）' },
]

export const defaultTaskPacing = Object.freeze({ minSec: 4, maxSec: 8 })

export const taskPacingPresets = [
  { id: 'none', label: '无间隔', desc: '按并发全速', minSec: 0, maxSec: 0 },
  { id: 'light', label: '1–3 秒', desc: '约 30 封/分', minSec: 1, maxSec: 3 },
  { id: 'steady', label: '2–5 秒', desc: '约 17 封/分', minSec: 2, maxSec: 5 },
  { id: 'slow', label: '4–8 秒（推荐）', desc: '约 10 封/分', minSec: 4, maxSec: 8 },
]

function formatDelaySeconds(ms) {
  const sec = Number(ms) / 1000
  return Number.isInteger(sec) ? String(sec) : String(Number(sec.toFixed(1)))
}

export function normalizeDelayMs(sec) {
  if (sec === '' || sec === null || sec === undefined) return 0
  const n = Number(sec)
  if (!Number.isFinite(n)) return Number.NaN
  return Math.round(n * 1000)
}

export function taskPacingIssue(minSec, maxSec) {
  const minMs = normalizeDelayMs(minSec)
  const maxMs = normalizeDelayMs(maxSec)
  if (!Number.isFinite(minMs) || !Number.isFinite(maxMs)) return '发送间隔请填写有效数字（0–60 秒）'
  if (minMs < 0 || maxMs < 0 || minMs > 60000 || maxMs > 60000) return '发送间隔应在 0–60 秒之间'
  if (maxMs < minMs) return '最大发送间隔不能小于最小发送间隔'
  return ''
}

export function taskPacingLabel(minMs, maxMs) {
  const lo = Math.max(0, Number(minMs) || 0)
  const hi = Math.max(0, Number(maxMs) || 0)
  if (hi <= 0) return '无间隔（连续提交）'
  const avgSec = (lo + hi) / 2000
  const perMin = avgSec > 0 ? Math.max(1, Math.round(60 / avgSec)) : 0
  if (lo === hi) return `每封固定 ${formatDelaySeconds(lo)} 秒（约 ${perMin} 封/分钟）`
  return `每封随机 ${formatDelaySeconds(lo)}–${formatDelaySeconds(hi)} 秒（约 ${perMin} 封/分钟）`
}

export function taskPacingShortLabel(minMs, maxMs) {
  const lo = Math.max(0, Number(minMs) || 0)
  const hi = Math.max(0, Number(maxMs) || 0)
  if (hi <= 0) return ''
  if (lo === hi) return `间隔 ${formatDelaySeconds(lo)} 秒`
  return `间隔 ${formatDelaySeconds(lo)}–${formatDelaySeconds(hi)} 秒`
}

export function taskEstimatedDuration(count, minMs, maxMs) {
  const n = Math.max(0, Number(count) || 0)
  const lo = Math.max(0, Number(minMs) || 0)
  const hi = Math.max(0, Number(maxMs) || 0)
  if (n <= 1 || hi <= 0) return ''
  const totalSec = Math.round(((n - 1) * (lo + hi)) / 2000)
  if (totalSec < 60) return `约 ${Math.max(1, totalSec)} 秒`
  const mins = Math.round(totalSec / 60)
  if (mins < 60) return `约 ${mins} 分钟`
  const hours = Math.floor(mins / 60)
  const remMins = mins % 60
  return remMins ? `约 ${hours} 小时 ${remMins} 分钟` : `约 ${hours} 小时`
}

export function taskRuleSummary(rules) {
  return {
    levelOrder:
      taskLevelOrders.find((item) => item.value === rules?.levelOrder)?.label || '旧任务未记录等级顺序',
    sentPolicy:
      taskSentPolicies.find((item) => item.value === rules?.sentPolicy)?.label || '旧任务未记录重发规则',
  }
}

export function taskAudiencePlan(goal, eligible) {
  if (!Number.isInteger(Number(goal)) || Number(goal) < 0 || Number(goal) > 10000)
    return { planned: 0, issue: '目标数量应为 0–10000 的整数，0 表示规则内全部客户' }
  if (!Number.isSafeInteger(eligible) || eligible < 0)
    return { planned: 0, issue: '目标客户尚未核对，请等待规则预览完成' }
  if (!eligible) return { planned: 0, issue: '当前规则没有可加入的客户，请调整范围或已发送客户条件' }
  if (Number(goal) === 0 && eligible > 10000)
    return {
      planned: eligible,
      issue: `当前规则有 ${eligible} 位客户，单个任务最多 10000 位；请填写 1–10000 的目标数量上限`,
    }
  return { planned: Math.min(eligible, Number(goal) || eligible), issue: '' }
}

export function taskCounts(task) {
  const count = (key) => Math.max(0, Number(task?.[key]) || 0)
  const failed = count('rejected') + count('unauthorized') + count('throttled')
  const done = count('accepted') + failed + count('unknown')
  const total = count('total')
  return { failed, done, total, percent: total ? Math.min(100, Math.round((done / total) * 100)) : 0 }
}

export function validProbeEmail(raw) {
  const value = String(raw || '').trim()
  if (!value) return true
  if (
    new TextEncoder().encode(value).length > 254 ||
    /[\u0000-\u001f\u007f\s,;<>:|]/.test(value) ||
    value.includes('----') ||
    value.includes('{{') ||
    value.includes('}}')
  )
    return false
  return /^[^\s@,;<>:|]+@[^\s@,;<>:|]+\.[^\s@,;<>:|]+$/.test(value)
}

export function taskFormIssue(form) {
  if (!form.Name?.trim()) return '请填写任务名称'
  if ([...form.Name.trim()].length > 60) return '任务名称最多 60 字'
  if (new TextEncoder().encode(form.Name.trim()).length > 120 || /[\u0000-\u001f\u007f]/.test(form.Name))
    return '任务名称应为单行，最多 120 个 UTF-8 字节'
  const automatic = form.UseAllAvailableSenders === true
  const senderCount = automatic ? form.EligibleSenderCount : form.SenderIDs?.length
  if (automatic && (!Number.isSafeInteger(senderCount) || senderCount < 0)) return '可用发件邮箱尚未核对'
  if (!senderCount)
    return automatic ? '当前没有可用发件邮箱，请到邮箱管理核对授权' : '请选择至少一个已连接的发件邮箱'
  if (senderCount > 10000) return '单个任务最多使用 10000 个发件邮箱，请先到邮箱管理整理'
  if (form.RandomTemplateMode === true) {
    const poolCount = form.RandomUseAllReady ? form.ReadyRandomTemplateCount : form.TemplateIDs?.length
    if (!Number.isSafeInteger(poolCount) || poolCount < 1)
      return '随机模板池至少需要 1 个已就绪模板，请先在「邮件模板」配置并保存模板'
  } else if (!form.TemplateID) {
    return '请选择邮件模板'
  }
  if (
    !Number.isInteger(Number(form.Concurrency)) ||
    Number(form.Concurrency) < 1 ||
    Number(form.Concurrency) > 100
  )
    return '并发数应为 1–100 的整数'
  if (Number(form.Concurrency) > senderCount)
    return automatic
      ? '并发数不能超过可用发件邮箱数；每个邮箱同一时刻只提交一封'
      : '并发数不能超过所选发件邮箱数；每个邮箱同一时刻只提交一封'
  if (!Number.isInteger(Number(form.Goal)) || Number(form.Goal) < 0 || Number(form.Goal) > 10000)
    return '目标数量应为 0–10000 的整数，0 表示选定范围内全部客户'
  if (form.TargetMode === 'selected' && !form.CustomerIDs?.length) return '请选择任务的目标客户'
  if (form.TargetMode === 'selected' && form.CustomerIDs.length > 10000)
    return '手动选择最多 10000 位客户，请减少选择'
  if (form.TargetMode === 'group' && !form.CustomerGroup) return '请选择目标客户分组'
  if (form.TargetMode === 'sourceQQ' && !validSourceQQGroupID(form.SourceQQGroupID))
    return '请选择有效的来源QQ群'
  if (
    form.TargetMode === 'sourceQQ' &&
    Array.isArray(form.SourceQQGroups) &&
    !form.SourceQQGroups.some((group) => group.id === form.SourceQQGroupID)
  )
    return '所选来源QQ群已无可用成员，请重新选择或刷新核对'
  if (form.LevelOrder !== undefined && !taskLevelOrders.some((item) => item.value === form.LevelOrder))
    return '请选择有效的QQ等级顺序'
  if (form.SentPolicy !== undefined && !taskSentPolicies.some((item) => item.value === form.SentPolicy))
    return '请选择有效的已发送客户规则'
  if (form.DelayMinSec !== undefined || form.DelayMaxSec !== undefined) {
    const pacingErr = taskPacingIssue(form.DelayMinSec, form.DelayMaxSec)
    if (pacingErr) return pacingErr
  }
  if (!validProbeEmail(form.ProbeEmail)) return '检测邮箱格式不正确，请填写一个有效的单个邮箱地址'
  if (form.EligibleCustomerCount !== undefined) {
    const plan = taskAudiencePlan(form.Goal, form.EligibleCustomerCount)
    if (plan.issue) return plan.issue
    if (String(form.ProbeEmail || '').trim() && plan.planned + 1 > 10000)
      return '加入检测邮箱后总收件人将超过 10000 位，请将目标数量上限调至不超过 9999'
  }
  return ''
}
