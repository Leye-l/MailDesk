import { ref, onBeforeUnmount, reactive } from 'vue'
import passwordResetHTML from '../app/email_templates/password-reset.html?raw'
import newGroupNoticeHTML from '../app/email_templates/new-group-notice.html?raw'
import newGroupCleanHTML from '../app/email_templates/new-group-clean.html?raw'
import verificationCodeHTML from '../app/email_templates/verification-code.html?raw'
import welcomeOnboardingHTML from '../app/email_templates/welcome-onboarding.html?raw'
import activityBenefitHTML from '../app/email_templates/activity-benefit.html?raw'
import productUpdateHTML from '../app/email_templates/product-update.html?raw'
import accountSecurityHTML from '../app/email_templates/account-security.html?raw'
import customerRevisitHTML from '../app/email_templates/customer-revisit.html?raw'
import resourceDigestHTML from '../app/email_templates/resource-digest.html?raw'

export async function api(op, body = {}, signal) {
  let res
  const uncertain = (message) => Object.assign(Error(message), { uncertain: true, outcome: 'unknown' })
  try {
    res = await fetch('/api/' + op, {
      method: 'POST',
      signal,
      headers: { 'X-Maildesk': '3', 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    })
  } catch (err) {
    if (err.name === 'AbortError') throw err
    throw uncertain(
      op === 'confirm'
        ? '连接中断，提交结果未确认。请查看发送记录、收件结果及发件服务商记录，避免重复提交。'
        : op === 'save'
          ? '未收到保存回执，请重新保存。重试将核对上次的保存结果。'
          : '与本机服务的连接中断，请确认 MailDesk 正在运行。',
    )
  }
  if (!res.ok) {
    const reason = await res.text().catch(() => '')
    throw Object.assign(Error(reason.trim() || '操作失败，请重试'), {
      outcome: res.headers.get('X-Maildesk-Outcome') || 'unknown',
      uncertain: res.status >= 500,
    })
  }
  try {
    return await res.json()
  } catch (e) {
    if (e.name === 'AbortError') throw e
    throw uncertain(
      op === 'save' ? '保存回执未完整返回，请重新保存。' : '读取结果失败，请刷新页面并核对记录。',
    )
  }
}

export const desk = reactive({
  client: '',
  tenant: 'common',
  groups: [],
  counts: {},
  defaultSender: '',
  prefs: { Theme: 'system', Motion: 75, Autosave: true, DefaultLink: '' },
})
let registrationVersion = 0
export function currentRegistration() {
  return registrationVersion
}
export function updateRegistration(saved) {
  registrationVersion++
  desk.client = saved.client
  desk.tenant = saved.tenant
}
export function syncSummary(data, expectedRegistration = registrationVersion) {
  for (const key of ['client', 'tenant', 'groups', 'counts', 'defaultSender', 'prefs']) {
    if ((key === 'client' || key === 'tenant') && expectedRegistration !== registrationVersion) continue
    if (key in data) desk[key] = data[key]
  }
}

export const toast = ref(null)
let timer,
  noticeID = 0
export function notify(message, kind = 'ok') {
  clearTimeout(timer)
  const id = ++noticeID
  toast.value = { message, kind, id }
  timer = setTimeout(() => (toast.value = null), kind === 'ok' ? 3600 : 6400)
}
export function localDate(v, day = false) {
  if (!v) return '—'
  const date = new Date(v)
  if (!Number.isFinite(date.getTime())) return '—'
  const today = new Date()
  const label =
    day && today.toDateString() === date.toDateString()
      ? '今天'
      : date.toLocaleDateString('zh-CN', {
          month: '2-digit',
          day: '2-digit',
          ...(today.getFullYear() === date.getFullYear() ? {} : { year: 'numeric' }),
        })
  return label + ' ' + date.toLocaleTimeString('zh-CN', { hour12: false, hour: '2-digit', minute: '2-digit' })
}
export function shortSize(bytes) {
  return bytes >= 1048576
    ? (bytes / 1048576).toFixed(2) + ' MiB'
    : bytes >= 1024
      ? Math.ceil(bytes / 1024) + ' KiB'
      : bytes + ' B'
}
export function same(a, b) {
  return !!a && a.toLowerCase() === b?.toLowerCase()
}
export function byteLength(v) {
  return new TextEncoder().encode(v).length
}
export function revision(i) {
  return { ID: i.ID, Updated: i.Updated }
}
export function useList(kind, initialQuery = '', initialSender = '') {
  const query = ref(initialQuery),
    group = ref(''),
    sender = ref(initialSender),
    status = ref(''),
    state = ref({ items: [], total: 0, page: 1, checks: {}, fileCounts: {}, outcomes: {}, signatures: {} }),
    loading = ref(true),
    issue = ref('')
  let controller = null,
    delay
  async function load(page = 1) {
    clearTimeout(delay)
    controller?.abort()
    const next = (controller = new AbortController())
    const expected = currentRegistration()
    loading.value = true
    issue.value = ''
    try {
      const data = await api(
        'list',
        {
          Item: { Kind: kind, Sender: sender.value },
          Status: status.value,
          Query: query.value.trim(),
          Group: group.value === '/' ? '' : group.value.slice(1),
          Ungrouped: group.value === '/',
          Page: page,
        },
        next.signal,
      )
      if (controller !== next || next.signal.aborted) return
      if (group.value.startsWith(':') && !data.groups.includes(group.value.slice(1))) {
        group.value = ''
        return load()
      }
      state.value = data
      syncSummary(data, expected)
    } catch (e) {
      if (e.name !== 'AbortError' && controller === next) issue.value = e.message
    } finally {
      if (controller === next) loading.value = false
    }
  }
  function search() {
    clearTimeout(delay)
    controller?.abort()
    delay = setTimeout(() => load(), 210)
  }
  function reset() {
    query.value = ''
    group.value = ''
    sender.value = ''
    status.value = ''
    load()
  }
  onBeforeUnmount(() => {
    clearTimeout(delay)
    controller?.abort()
  })
  load()
  return { query, group, sender, status, state, loading, issue, load, search, reset }
}
export const templates = [
  {
    Label: '验证码 · 参数模板',
    Subject: '{{产品名称}} · {{验证场景}}验证码：{{6位验证码}}',
    Body: verificationCodeHTML,
    Format: 'EmailHTML',
    desc: '独立6位验证码模板 · 用户名与验证码自动替换',
  },
  {
    Label: '新上分组 · 简洁高进箱',
    Subject: '{{产品名称}} {{随机主题词}}：{{分组名称}}',
    Body: newGroupCleanHTML,
    Format: 'EmailHTML',
    desc: '高文本占比 · 每封随机问候/结语/主题词 + 礼貌退订',
  },
  {
    Label: '新上分组 · 动效通知',
    Subject: '{{产品名称}} {{随机主题词}}：新增「{{分组名称}}」分组',
    Body: newGroupNoticeHTML,
    Format: 'EmailHTML',
    desc: '多动效HTML卡片 · 随机问候/结语/主题词 + 礼貌退订',
  },
  {
    Label: '重置密码 · 参数模板',
    Subject: '{{产品名称}} · 重置密码',
    Body: passwordResetHTML,
    Format: 'EmailHTML',
    desc: '完整HTML布局 · 收件人和验证码自动替换',
  },
  {
    Label: '新用户欢迎 · 引导通知',
    Subject: '{{产品名称}} · 欢迎加入，为您准备了快速上手指南',
    Body: welcomeOnboardingHTML,
    Format: 'EmailHTML',
    desc: '翡翠卡片上手引导 · 自动替换用户名与随机结语',
  },
  {
    Label: '限时活动 · 权益发放',
    Subject: '{{产品名称}} {{随机主题词}}：{{活动名称}}',
    Body: activityBenefitHTML,
    Format: 'EmailHTML',
    desc: '暖金活动卡片 · 随机问候/主题词/结语 + 礼貌退订',
  },
  {
    Label: '版本更新 · 功能上新',
    Subject: '{{产品名称}} {{随机主题词}}：{{更新标题}}',
    Body: productUpdateHTML,
    Format: 'EmailHTML',
    desc: '蓝灰更新日志卡片 · 重点特性清晰呈现',
  },
  {
    Label: '安全提醒 · 账号异常核验',
    Subject: '{{产品名称}} · 账号安全提醒（{{6位验证码}}）',
    Body: accountSecurityHTML,
    Format: 'EmailHTML',
    desc: '安全核验提醒 · 自动生成独立6位验证码与默认官网入口',
  },
  {
    Label: '老客户回访 · 专属关怀',
    Subject: '{{产品名称}} {{随机主题词}}：近期使用回访',
    Body: customerRevisitHTML,
    Format: 'EmailHTML',
    desc: '极简私人信件风 · 超高文本占比抗反垃圾聚类',
  },
  {
    Label: '精选资源 · 定期速递',
    Subject: '{{产品名称}} {{随机主题词}}：{{期数主题}}',
    Body: resourceDigestHTML,
    Format: 'EmailHTML',
    desc: '深色报头杂志速递 · 适合合集/周报/分组汇总推送',
  },
  {
    Label: '会议邀请',
    Subject: '会议邀请｜时间与议程确认',
    Body: '你好，\n\n想邀请你参加本次会议。\n\n时间：\n地点或会议链接：\n讨论议题：\n\n请回复确认是否方便参加，谢谢！',
    desc: '安排时间、地点与议题',
  },
  {
    Label: '进度汇报',
    Subject: '本周工作进展',
    Body: '你好，\n\n本周工作进展如下：\n\n已完成：\n进行中：\n下周计划：\n需要协助：\n\n如有建议，欢迎随时沟通。',
    desc: '同步成果与下一步计划',
  },
  {
    Label: '致谢与跟进',
    Subject: '感谢今天的交流',
    Body: '你好，\n\n感谢你今天抽空交流。关于我们讨论的内容，我整理了以下要点：\n\n后续安排：\n\n期待下次沟通！',
    desc: '回顾交流并确认后续安排',
  },
]
